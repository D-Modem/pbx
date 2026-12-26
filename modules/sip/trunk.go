package sip

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/sipprov"
)

// TrunkConfig is the configuration of one SIP trunk. Any provider that
// speaks SIP can be a trunk: with digest authentication, with
// registration, or with IP authentication only.
type TrunkConfig struct {
	Provider   string     `json:"provider"`    // a preset of service/sipprov, for example "telnyx"; it gives the fields that are not set
	Account    string     `json:"account"`     // for a provider: the {account} field of its host
	Region     string     `json:"region"`      // for a provider: the {region} field of its host; default its first region
	GIN        bool       `json:"gin"`         // register all numbers with one REGISTER (RFC 6140, SIPconnect 2.0)
	Host       string     `json:"host"`        // host or host:port of the provider, for example "sip.example.net"
	Transport  string     `json:"transport"`   // "udp", "tcp", "tls", or "auto" to select it with DNS; default "udp"
	Proxy      string     `json:"proxy"`       // host:port to send requests to, if not Host (an outbound proxy)
	User       string     `json:"user"`        // the account: the user part of the registration
	AuthUser   string     `json:"auth_user"`   // the user name for digest authentication; default User
	Password   string     `json:"password"`    // the password for digest authentication; empty for IP authentication
	FromUser   string     `json:"from_user"`   // the caller ID to send; empty sends the caller's number
	FromDomain string     `json:"from_domain"` // the host of the From address; default the host of Host
	Register   bool       `json:"register"`    // register with the provider, so that it sends incoming calls
	Expires    int        `json:"expires"`     // the registration time in seconds; default 600
	Codecs     []string   `json:"codecs"`      // codecs in order of preference; default the codecs of channel.sip
	Match      []string   `json:"match"`       // IP addresses or prefixes of incoming calls; default the addresses and ports of Host and Proxy
	Allow      []string   `json:"allow"`       // number prefixes that can go out; default guard.DefaultAllow
	Deny       []string   `json:"deny"`        // number prefixes that cannot; default guard.DefaultDeny
	Context    string     `json:"context"`     // the dialplan context of incoming calls; default "incoming"
	SRTP       string     `json:"srtp"`        // "off", "optional" or "required"; default the setting of channel.sip
	Network    string     `json:"network"`     // the network (a "listen" entry) to use, usually the internet network; default the first
	DSCP       DSCPConfig `json:"dscp"`        // the DSCP marking of the SIP and RTP packets of the trunk, over that of channel.sip

	// ContactHost is the DNS name of D-PBX for the Contact and From of
	// the trunk, in place of its IP address. Microsoft Teams and Zoom
	// need it: the name must agree with the TLS certificate.
	ContactHost    string            `json:"contact_host"`
	Fallback       []string          `json:"fallback"`        // more hosts after Host, in order, for failover
	Headers        map[string]string `json:"headers"`         // headers to add to the INVITE and OPTIONS requests of the trunk
	Keepalive      int               `json:"keepalive"`       // send OPTIONS each so many seconds and show the state; 0: no keepalive
	CallCompletion bool              `json:"call_completion"` // accept the call completion offers of the provider (RFC 6910)

	MaxCalls     int   `json:"max_calls"`      // calls at the same time; 0: no limit
	MaxCallsHour int   `json:"max_calls_hour"` // new calls in 60 minutes; 0: no limit
	MaxSpendDay  int64 `json:"max_spend_day"`  // see guard.TrunkLimits
}

// trunk is a configured trunk with its guards.
type trunk struct {
	name   string
	given  TrunkConfig    // the configuration as given, to compare in Reconfigure
	cfg    TrunkConfig    // with the defaults
	host   string         // the host part of URIs
	port   int            // 0 for the default
	match  []netip.Prefix // from TrunkConfig.Match: any port
	prefer []sdp.Codec    // nil: the codecs of the channel
	policy guard.Policy
	limits *guard.Trunk
	hops   *hops                      // the servers to send requests to
	reg    atomic.Pointer[regState]   // the last REGISTER; nil before the first
	alive  atomic.Pointer[aliveState] // the last keepalive OPTIONS; nil before the first
}

// regState is the result of the last REGISTER of a trunk.
type regState struct {
	ok    bool
	err   string // why it failed
	fails int    // the failures in a row
	since time.Time
}

// TrunkStatus is the registration state of a trunk, for the health
// checks.
type TrunkStatus struct {
	Name       string
	Host       string    // the host of the provider, for the DNS check
	Register   bool      // the trunk registers with the provider
	Registered bool      // the last REGISTER succeeded
	Error      string    // why the last REGISTER failed
	Fails      int       // the failures in a row
	Since      time.Time // when the state started; zero before the first REGISTER
	Standby    bool      // a standby node of a cluster: the trunk does not register here

	Keepalive bool          // the trunk sends OPTIONS as a keepalive
	Up        bool          // the last keepalive OPTIONS got a response
	UpError   string        // why the last keepalive failed
	UpSince   time.Time     // when the keepalive state started; zero before the first OPTIONS
	RTT       time.Duration // the time to the last response
}

// TrunkStatus returns the registration state of each trunk, sorted by
// name.
func (c *Channel) TrunkStatus() []TrunkStatus {
	c.loopsMu.Lock()
	standby := c.standby
	c.loopsMu.Unlock()
	var out []TrunkStatus
	for name, t := range *c.trunks.Load() {
		s := TrunkStatus{Name: name, Host: t.host, Register: t.cfg.Register, Standby: standby}
		if r := t.reg.Load(); r != nil {
			s.Registered, s.Error, s.Fails, s.Since = r.ok, r.err, r.fails, r.since
		}
		s.Keepalive = t.cfg.Keepalive > 0
		if a := t.alive.Load(); a != nil {
			s.Up, s.UpError, s.UpSince, s.RTT = a.up, a.err, a.since, a.rtt
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b TrunkStatus) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// setReg keeps the result of a REGISTER.
func (t *trunk) setReg(err error) {
	old := t.reg.Load()
	n := &regState{ok: err == nil, since: time.Now()}
	if err != nil {
		n.err = err.Error()
		n.fails = 1
		if old != nil {
			n.fails = old.fails + 1
		}
	}
	if old != nil && old.ok == n.ok {
		n.since = old.since
	}
	t.reg.Store(n)
}

// lookupTimeout is the time that newTrunk waits for DNS.
const lookupTimeout = 5 * time.Second

// newTrunk checks a trunk configuration and finds the servers of the
// provider with DNS.
//
//   - name: the name of the trunk in targets ("sip:number@name").
//   - tc: its configuration.
//   - l: the DNS lookups.
func newTrunk(name string, tc TrunkConfig, l locator) (*trunk, error) {
	given := tc
	if tc.Provider != "" {
		var err error
		if tc, err = withPreset(tc); err != nil {
			return nil, fmt.Errorf("trunk %s: %w", name, err)
		}
	}
	if tc.Host == "" {
		return nil, fmt.Errorf("trunk %s: no host", name)
	}
	if err := tc.DSCP.check("trunk " + name + " dscp"); err != nil {
		return nil, err
	}
	t := &trunk{name: name, given: given, cfg: tc, host: tc.Host}
	var err error
	if t.host, t.port, err = splitHostPort(tc.Host); err != nil {
		return nil, fmt.Errorf("trunk %s: host: %w", name, err)
	}
	auto := false
	switch strings.ToLower(tc.Transport) {
	case "", "udp":
		t.cfg.Transport = "udp"
	case "tcp", "tls":
		t.cfg.Transport = strings.ToLower(tc.Transport)
	case "auto":
		t.cfg.Transport, auto = "udp", true
	default:
		return nil, fmt.Errorf("trunk %s: transport %q is not udp, tcp, tls or auto", name, tc.Transport)
	}
	if t.hops, err = newHops(t, l, auto); err != nil {
		return nil, fmt.Errorf("trunk %s: %w", name, err)
	}
	if auto {
		t.cfg.Transport = t.hops.transport
	}
	if t.cfg.AuthUser == "" {
		t.cfg.AuthUser = tc.User
	}
	if t.cfg.FromDomain == "" {
		t.cfg.FromDomain = cmp.Or(tc.ContactHost, t.host)
	}
	if t.cfg.Expires == 0 {
		t.cfg.Expires = 600
	}
	if err := checkSRTPMode(tc.SRTP); err != nil {
		return nil, fmt.Errorf("trunk %s: %w", name, err)
	}
	if len(tc.Codecs) > 0 {
		if t.prefer, err = parseCodecs(tc.Codecs); err != nil {
			return nil, fmt.Errorf("trunk %s: %w", name, err)
		}
	}
	if t.match, err = parsePrefixes(tc.Match); err != nil {
		return nil, fmt.Errorf("trunk %s: match: %w", name, err)
	}
	t.policy = guard.Policy{Allow: tc.Allow, Deny: tc.Deny}
	t.limits = guard.NewTrunk(guard.TrunkLimits{
		MaxCalls: tc.MaxCalls, MaxCallsHour: tc.MaxCallsHour, MaxSpendDay: tc.MaxSpendDay,
	}, nil)
	return t, nil
}

// withPreset fills the fields of a trunk that are not set from the
// preset of its provider. Register comes from the preset only if the
// trunk has no password: IP authentication cannot register.
func withPreset(tc TrunkConfig) (TrunkConfig, error) {
	p, ok := sipprov.Find(tc.Provider)
	if !ok {
		return tc, fmt.Errorf("no provider %q", tc.Provider)
	}
	if tc.Host == "" {
		h, err := p.HostFor(tc.Account, tc.Region)
		if err != nil {
			return tc, err
		}
		tc.Host = h
	}
	tc.Proxy = cmp.Or(tc.Proxy, p.Proxy)
	tc.Transport = cmp.Or(tc.Transport, p.Transport)
	tc.SRTP = cmp.Or(tc.SRTP, p.SRTP)
	if len(tc.Codecs) == 0 {
		tc.Codecs = p.Codecs
	}
	if len(tc.Fallback) == 0 && tc.Host == p.Host {
		// The failover hosts belong to the host of the preset only.
		tc.Fallback = p.Fallback
	}
	if len(tc.Match) == 0 {
		tc.Match = p.Match
	}
	tc.Keepalive = cmp.Or(tc.Keepalive, p.Keepalive)
	if len(p.Headers) > 0 {
		// The headers of the trunk replace the headers of the preset.
		h := maps.Clone(p.Headers)
		maps.Copy(h, tc.Headers)
		tc.Headers = h
	}
	if p.FQDN && tc.ContactHost == "" {
		return tc, fmt.Errorf("%s needs contact_host: the DNS name of D-PBX in its TLS certificate", p.Name)
	}
	if p.Register && tc.Password != "" {
		tc.Register = true
	}
	return tc, nil
}

// splitHostPort splits "host" or "host:port". The port is 0 if there
// is none.
func splitHostPort(s string) (string, int, error) {
	h, p, err := net.SplitHostPort(s)
	if err != nil {
		return s, 0, nil // no port
	}
	port, err := strconv.ParseUint(p, 10, 16) // 0 to 65535: fits a uint16
	if err != nil {
		return "", 0, fmt.Errorf("port %q: %w", p, err)
	}
	return h, int(port), nil
}

// matches tells if an incoming request from ap comes from the trunk.
func (t *trunk) matches(ap netip.AddrPort) bool {
	for _, p := range t.match {
		if p.Contains(ap.Addr()) {
			return true
		}
	}
	return len(t.cfg.Match) == 0 && t.hops.from(ap)
}

// route sends a request to the current server of the trunk: a server
// of the proxy, if the trunk has one, or else of the provider host. The
// request URI keeps the host of the provider. It returns the server.
func (t *trunk) route(req *sip.Request) netip.AddrPort {
	ap := t.hops.current()
	switch {
	case ap.IsValid():
		req.SetDestination(ap.String())
	case t.cfg.Proxy != "":
		req.SetDestination(t.cfg.Proxy) // DNS failed: sipgo looks up the name
	}
	return ap
}

// tlsServerName returns the name to check in the TLS certificate of a
// server, for a request that goes to an IP address from DNS. It is the
// host of the next hop of the trunk (RFC 5922): the proxy, or else the
// provider host. It is empty if the request is not to a trunk.
func (c *Channel) tlsServerName(req *sip.Request) string {
	host := req.Recipient.Host
	p := c.trunks.Load()
	if p == nil {
		return ""
	}
	dest, _ := netip.ParseAddrPort(req.Destination())
	for _, t := range *p {
		if t.host == host {
			name := t.hops.nameOf(dest)
			if _, err := netip.ParseAddr(name); err != nil {
				return name
			}
			return ""
		}
	}
	return ""
}

// uri returns the URI of a user or number at the provider, with the
// transport of the trunk.
func (t *trunk) uri(user string) sip.Uri {
	u := sip.Uri{Scheme: "sip", User: user, Host: t.host, Port: t.port}
	if t.cfg.Transport != "udp" {
		u.UriParams = sip.NewParams()
		u.UriParams.Add("transport", t.cfg.Transport)
	}
	return u
}

// fromUri returns the From address for a caller ID user.
func (t *trunk) fromUri(user string) sip.Uri {
	return sip.Uri{Scheme: "sip", User: user, Host: t.cfg.FromDomain}
}

// contact returns the Contact address of D-PBX for a request of the
// trunk: the contact_host of the trunk or the address of the endpoint,
// and the port of the socket of the transport.
//
//   - ep: the endpoint of the trunk.
//   - user: the user part of the address.
func (t *trunk) contact(ep *endpoint, user string) sip.Uri {
	u := sip.Uri{Scheme: "sip", User: user, Host: cmp.Or(t.cfg.ContactHost, ep.contactHost()),
		Port: int(ep.localAddr().Port()), UriParams: sip.NewParams()}
	if t.cfg.Transport == "tls" && ep.tlsPort != 0 {
		u.Port = ep.tlsPort // the far end connects to the TLS socket
	}
	if t.cfg.Transport != "udp" {
		u.UriParams.Add("transport", t.cfg.Transport)
	}
	return u
}

// contactHeader returns the Contact of the dialogs of the trunk, or nil
// if the Contact of the endpoint is correct: the trunk has no
// contact_host, and it does not use the TLS socket.
//
//   - ep: the endpoint of the trunk.
func (t *trunk) contactHeader(ep *endpoint) *sip.ContactHeader {
	if t.cfg.ContactHost == "" && (t.cfg.Transport != "tls" || ep.tlsPort == 0) {
		return nil
	}
	return &sip.ContactHeader{Address: t.contact(ep, "dpbx")}
}

// addHeaders adds the headers of the trunk configuration to a request.
// They are in the order of their names, so that the requests are the
// same each time.
func (t *trunk) addHeaders(req *sip.Request) {
	for _, name := range slices.Sorted(maps.Keys(t.cfg.Headers)) {
		req.AppendHeader(sip.NewHeader(name, t.cfg.Headers[name]))
	}
}

// digest returns the credentials of the trunk.
func (t *trunk) digest() sipgo.DigestAuth {
	return sipgo.DigestAuth{Username: t.cfg.AuthUser, Password: t.cfg.Password}
}

// errUnregister is the cause that stops a registration loop when its
// trunk is removed: the loop removes its registration.
var errUnregister = errors.New("sip: the trunk was removed")

// sameBinding tells if two trunks register the same account at the
// same provider, so that the registration of one replaces the other.
func (t *trunk) sameBinding(o *trunk) bool {
	a, b := t.cfg, o.cfg
	return a.Register && b.Register && a.Host == b.Host && a.Proxy == b.Proxy &&
		a.Transport == b.Transport && a.User == b.User && a.FromDomain == b.FromDomain
}

// registerLoop registers with the provider and renews the registration
// at half of its time, until ctx ends. After a failure it tries again
// after 30 seconds, then after longer times up to 5 minutes. If the
// cause of the end of ctx is errUnregister, it removes the
// registration.
func (c *Channel) registerLoop(ctx context.Context, t *trunk) {
	retry := 30 * time.Second
	for {
		changed := c.publicChanged() // before the REGISTER, so that no change is lost
		expires, err := c.registerOnce(ctx, t, t.cfg.Expires)
		if ctx.Err() == nil {
			t.setReg(err)
		}
		wait := time.Duration(expires) * time.Second / 2
		if err != nil {
			c.log.Warn("sip: trunk registration failed", "trunk", t.name, "err", err)
			wait, retry = retry, min(2*retry, 5*time.Minute)
		} else {
			retry = 30 * time.Second
		}
		select {
		case <-ctx.Done():
			// A REGISTER can be accepted while ctx ends, so unregister
			// also if no REGISTER seemed to succeed.
			if errors.Is(context.Cause(ctx), errUnregister) {
				c.unregister(context.WithoutCancel(ctx), t)
			}
			return
		case <-time.After(wait):
		case <-changed: // register again with the new Contact
		}
	}
}

// unregister removes the registration of a trunk (Expires: 0).
func (c *Channel) unregister(ctx context.Context, t *trunk) {
	if _, err := c.registerOnce(ctx, t, 0); err != nil {
		c.log.Warn("sip: trunk unregistration failed", "trunk", t.name, "err", err)
		return
	}
	c.log.Info("sip: trunk unregistered", "trunk", t.name)
}

// registerOnce sends one REGISTER with digest authentication and
// returns the time that the provider gave. If a server of the trunk
// does not answer, it sends the REGISTER to the next server, one time
// for each server.
//
//   - expires: the time to ask for, in seconds. 0 removes the
//     registration.
func (c *Channel) registerOnce(ctx context.Context, t *trunk, expires int) (int, error) {
	for tries := 1; ; tries++ {
		got, dest, err := c.registerHop(ctx, t, expires)
		he, ok := errors.AsType[*hopError](err)
		if !ok {
			return got, err
		}
		if tries >= t.hops.count() || ctx.Err() != nil || !t.hops.failed(dest) {
			return got, he.err
		}
		c.log.Warn("sip: trunk server failed; next server", "trunk", t.name, "err", he.err)
	}
}

// registerHop sends one REGISTER to the current server of the trunk. It
// returns the time that the provider gave and the server. A server
// that does not answer, or answers 503, gives a hopError.
func (c *Channel) registerHop(ctx context.Context, t *trunk, expires int) (int, netip.AddrPort, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req := sip.NewRequest(sip.REGISTER, t.uri(""))
	aor := sip.Uri{Scheme: "sip", User: t.cfg.User, Host: t.cfg.FromDomain}
	req.AppendHeader(&sip.ToHeader{Address: aor})
	from := &sip.FromHeader{Address: aor}
	from.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(from)
	ep := c.endpointNamed(t.cfg.Network)
	contact := t.contact(ep, t.cfg.User)
	if t.cfg.GIN {
		// RFC 6140: a contact with no user and the "bnc" parameter
		// registers all the numbers of the account. Incoming calls
		// then have the called number in the request URI.
		contact.User = ""
		contact.UriParams.Add("bnc", "")
		req.AppendHeader(sip.NewHeader("Require", "gin"))
		req.AppendHeader(sip.NewHeader("Proxy-Require", "gin"))
		req.AppendHeader(sip.NewHeader("Supported", "path"))
	}
	req.AppendHeader(&sip.ContactHeader{Address: contact})
	req.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	dest := t.route(req)

	res, err := ep.client.Do(ctx, req)
	if err == nil && res != nil && (res.StatusCode == 401 || res.StatusCode == 407) {
		res, err = ep.client.DoDigestAuth(ctx, req, res, t.digest())
	}
	if err != nil {
		if unreachable(err) {
			err = &hopError{err}
		}
		return 0, dest, err
	}
	if res == nil {
		// sipgo gives no response and no error when the transaction
		// ends without one, for example when the transport closes.
		return 0, dest, &hopError{errors.New("no response")}
	}
	if !res.IsSuccess() {
		err := fmt.Errorf("%d %s", res.StatusCode, res.Reason)
		if res.StatusCode == 503 {
			err = &hopError{err}
		}
		return 0, dest, err
	}
	if expires == 0 {
		return 0, dest, nil
	}
	if h := res.GetHeader("Expires"); h != nil {
		if v, err := strconv.Atoi(h.Value()); err == nil && v > 0 {
			expires = v
		}
	}
	c.log.Info("sip: trunk registered", "trunk", t.name, "expires", expires)
	return expires, dest, nil
}
