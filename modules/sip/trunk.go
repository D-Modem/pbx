package sip

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/service/guard"
)

// TrunkConfig is the configuration of one SIP trunk. Any provider that
// speaks SIP can be a trunk: with digest authentication, with
// registration, or with IP authentication only.
type TrunkConfig struct {
	Host       string   `json:"host"`        // host or host:port of the provider, for example "sip.example.net"
	Transport  string   `json:"transport"`   // "udp", "tcp" or "tls"; default "udp"
	Proxy      string   `json:"proxy"`       // host:port to send requests to, if not Host (an outbound proxy)
	User       string   `json:"user"`        // the account: the user part of the registration
	AuthUser   string   `json:"auth_user"`   // the user name for digest authentication; default User
	Password   string   `json:"password"`    // the password for digest authentication; empty for IP authentication
	FromUser   string   `json:"from_user"`   // the caller ID to send; empty sends the caller's number
	FromDomain string   `json:"from_domain"` // the host of the From address; default the host of Host
	Register   bool     `json:"register"`    // register with the provider, so that it sends incoming calls
	Expires    int      `json:"expires"`     // the registration time in seconds; default 600
	Codecs     []string `json:"codecs"`      // codecs in order of preference; default the codecs of channel.sip
	Match      []string `json:"match"`       // IP addresses or prefixes of incoming calls; default the addresses and ports of Host and Proxy
	Allow      []string `json:"allow"`       // number prefixes that can go out; default guard.DefaultAllow
	Deny       []string `json:"deny"`        // number prefixes that cannot; default guard.DefaultDeny
	Context    string   `json:"context"`     // the dialplan context of incoming calls; default "incoming"
	SRTP       string   `json:"srtp"`        // "off", "optional" or "required"; default the setting of channel.sip
	Network    string   `json:"network"`     // the network (a "listen" entry) to use, usually the internet network; default the first

	MaxCalls     int   `json:"max_calls"`      // calls at the same time; 0: no limit
	MaxCallsHour int   `json:"max_calls_hour"` // new calls in 60 minutes; 0: no limit
	MaxSpendDay  int64 `json:"max_spend_day"`  // see guard.TrunkLimits
}

// trunk is a configured trunk with its guards.
type trunk struct {
	name   string
	given  TrunkConfig      // the configuration as given, to compare in Reconfigure
	cfg    TrunkConfig      // with the defaults
	host   string           // the host part of URIs
	port   int              // 0 for the default
	match  []netip.Prefix   // from TrunkConfig.Match: any port
	from   []netip.AddrPort // the default match: the addresses and ports of Host and Proxy
	prefer []sdp.Codec      // nil: the codecs of the channel
	policy guard.Policy
	limits *guard.Trunk
}

// lookupTimeout is the time that newTrunk waits for DNS.
const lookupTimeout = 5 * time.Second

// resolveHost finds the IP addresses of a trunk host with DNS. Tests
// replace it.
var resolveHost = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// newTrunk checks a trunk configuration.
//
//   - name: the name of the trunk in targets ("sip:number@name").
//   - tc: its configuration.
//   - resolve: finds the IP addresses of a host name, for the default
//     Match.
func newTrunk(name string, tc TrunkConfig, resolve func(ctx context.Context, host string) ([]netip.Addr, error)) (*trunk, error) {
	if tc.Host == "" {
		return nil, fmt.Errorf("trunk %s: no host", name)
	}
	t := &trunk{name: name, given: tc, cfg: tc, host: tc.Host}
	var err error
	if t.host, t.port, err = splitHostPort(tc.Host); err != nil {
		return nil, fmt.Errorf("trunk %s: host: %w", name, err)
	}
	switch strings.ToLower(tc.Transport) {
	case "", "udp":
		t.cfg.Transport = "udp"
	case "tcp", "tls":
		t.cfg.Transport = strings.ToLower(tc.Transport)
	default:
		return nil, fmt.Errorf("trunk %s: transport %q is not udp, tcp or tls", name, tc.Transport)
	}
	if t.cfg.AuthUser == "" {
		t.cfg.AuthUser = tc.User
	}
	if t.cfg.FromDomain == "" {
		t.cfg.FromDomain = t.host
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
	if len(tc.Match) == 0 {
		t.from = t.defaultMatch(resolve)
	}
	t.policy = guard.Policy{Allow: tc.Allow, Deny: tc.Deny}
	t.limits = guard.NewTrunk(guard.TrunkLimits{
		MaxCalls: tc.MaxCalls, MaxCallsHour: tc.MaxCallsHour, MaxSpendDay: tc.MaxSpendDay,
	}, nil)
	return t, nil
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

// defaultPort returns the SIP port of the transport of the trunk.
func (t *trunk) defaultPort() int {
	if t.cfg.Transport == "tls" {
		return 5061
	}
	return 5060
}

// defaultMatch returns the addresses and ports of the provider host
// and of the proxy. The port is part of the match, so that phones on
// the same IP address as the provider are not taken for it. A host
// that DNS cannot resolve gives no addresses: the calls from it then
// need a Match.
func (t *trunk) defaultMatch(resolve func(ctx context.Context, host string) ([]netip.Addr, error)) []netip.AddrPort {
	hosts := []string{t.cfg.Host}
	if t.cfg.Proxy != "" {
		hosts = append(hosts, t.cfg.Proxy)
	}
	var out []netip.AddrPort
	for _, hp := range hosts {
		h, port, _ := splitHostPort(hp)
		if port == 0 {
			port = t.defaultPort()
		}
		addrs := []netip.Addr{}
		if a, err := netip.ParseAddr(h); err == nil {
			addrs = append(addrs, a)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
			addrs, err = resolve(ctx, h)
			cancel()
			if err != nil {
				slog.Warn("sip: trunk host not resolved; incoming calls from it need match", "host", h, "err", err)
			}
		}
		for _, a := range addrs {
			out = append(out, netip.AddrPortFrom(a.Unmap(), uint16(port)))
		}
	}
	return out
}

// matches tells if an incoming request from ap comes from the trunk.
func (t *trunk) matches(ap netip.AddrPort) bool {
	for _, p := range t.match {
		if p.Contains(ap.Addr()) {
			return true
		}
	}
	for _, f := range t.from {
		if f == ap {
			return true
		}
	}
	return false
}

// route sends a request to the proxy of the trunk, if it has one. The
// request URI keeps the host of the provider.
func (t *trunk) route(req *sip.Request) {
	if t.cfg.Proxy != "" {
		req.SetDestination(t.cfg.Proxy)
	}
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
		expires, err := c.registerOnce(ctx, t, t.cfg.Expires)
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
// returns the time that the provider gave.
//
//   - expires: the time to ask for, in seconds. 0 removes the
//     registration.
func (c *Channel) registerOnce(ctx context.Context, t *trunk, expires int) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req := sip.NewRequest(sip.REGISTER, t.uri(""))
	aor := sip.Uri{Scheme: "sip", User: t.cfg.User, Host: t.cfg.FromDomain}
	req.AppendHeader(&sip.ToHeader{Address: aor})
	from := &sip.FromHeader{Address: aor}
	from.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(from)
	ep := c.endpointNamed(t.cfg.Network)
	local := ep.localAddr()
	contact := sip.Uri{Scheme: "sip", User: t.cfg.User, Host: ep.client.Hostname(), Port: int(local.Port())}
	if t.cfg.Transport != "udp" {
		contact.UriParams = sip.NewParams()
		contact.UriParams.Add("transport", t.cfg.Transport)
	}
	req.AppendHeader(&sip.ContactHeader{Address: contact})
	req.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	t.route(req)

	res, err := ep.client.Do(ctx, req)
	if err == nil && res != nil && (res.StatusCode == 401 || res.StatusCode == 407) {
		res, err = ep.client.DoDigestAuth(ctx, req, res, t.digest())
	}
	if err != nil {
		return 0, err
	}
	if res == nil {
		// sipgo gives no response and no error when the transaction
		// ends without one, for example when the transport closes.
		return 0, errors.New("no response")
	}
	if !res.IsSuccess() {
		return 0, fmt.Errorf("%d %s", res.StatusCode, res.Reason)
	}
	if expires == 0 {
		return 0, nil
	}
	if h := res.GetHeader("Expires"); h != nil {
		if v, err := strconv.Atoi(h.Value()); err == nil && v > 0 {
			expires = v
		}
	}
	c.log.Info("sip: trunk registered", "trunk", t.name, "expires", expires)
	return expires, nil
}
