// Package sip is the channel.sip module: the SIP channel driver of
// D-PBX. It is a registrar for phones and ATAs, and it receives calls
// from them and from trunks. It uses the sipgo stack.
//
// It receives calls and gives them to the router of the core
// (module.Receiver). It makes calls to registered users and to SIP
// trunks (Dial).
package sip

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/system/network"
)

// info is the registry entry of the module.
var info = module.Info{ID: "channel.sip", New: func() module.Module { return new(Channel) }}

func init() { module.Register(info) }

// Config is the configuration of channel.sip.
type Config struct {
	Addr    string            `json:"addr"`    // the UDP address to listen on; default "0.0.0.0:5060"
	Host    string            `json:"host"`    // the IP address for Contact and SDP, or "auto" for the public address; default: the address that the client sends to
	Realm   string            `json:"realm"`   // the digest realm; default "dpbx"
	Users   map[string]string `json:"users"`   // SIP user name to password
	Trusted []string          `json:"trusted"` // IP prefixes that can call with no authentication, for example a trunk
	// Listen are SIP sockets on named networks (VLANs), in place of
	// Addr: one socket for each network. Empty: one socket on Addr.
	Listen []ListenConfig `json:"listen"`
	// WebSocket are SIP over WebSocket sockets for browsers (WebRTC).
	// See docs/webrtc.md.
	WebSocket []WebSocketConfig `json:"websocket"`

	// Anonymous is the dialplan context of a call that does not log
	// in: no credentials, from an address that is not a trunk or
	// trusted, with a From user that is not in Users. Empty: such a
	// call gets a challenge, and fails if it does not log in.
	Anonymous      string `json:"anonymous"`
	TrustedContext string `json:"trusted_context"` // the context of calls from Trusted addresses; default "incoming"
	// Premises are the IP prefixes of the site, for emergency calls.
	// A call from them that is not from a trunk is on the site
	// (guard.OriginPremises); all other calls are outside. Empty: the
	// core decides (a user that logged in is on the site).
	Premises []string `json:"premises"`
	// Courtesy is the context of a call that does not log in from a
	// Premises address, for example a lobby phone. Such a call goes
	// to Anonymous if Courtesy is empty.
	Courtesy string   `json:"courtesy"`
	Codecs   []string `json:"codecs"` // codecs in order of preference; default PCMU, PCMA
	// ComfortNoise negotiates comfort noise (RFC 3389) on voice calls;
	// default true. Data-mode calls never negotiate it.
	ComfortNoise *bool `json:"comfort_noise"`
	// SRTP is the SRTP setting of phones and of trunks with no setting
	// of their own: "off", "optional" (the default) or "required".
	// See docs/srtp.md.
	SRTP string `json:"srtp"`
	// ICE answers an offer with ICE as an ICE-lite agent; default
	// true. See docs/sip.md.
	ICE *bool `json:"ice"`
	// T38 relays T.38 fax between two legs that change to T.38 (T.38
	// pass-through); default true. See docs/fax.md.
	T38 *bool `json:"t38"`
	// Video relays video between two legs that both have video (video
	// pass-through); default true. See docs/video.md.
	Video *bool `json:"video"`
	// RTT relays real-time text (T.140, RFC 4103) between two legs
	// that both have text; default true. See docs/rtt.md.
	RTT    *bool `json:"rtt"`
	RTPMin int   `json:"rtp_min"` // the lowest RTP port; default 10000
	RTPMax int   `json:"rtp_max"` // the highest RTP port; default 20000

	Trunks map[string]TrunkConfig `json:"trunks"` // SIP trunks by name, for "sip:number@name"
	// Tenants are the tenants by name. A tenant has its own SIP
	// domain, users and context; "sip:201@acme" calls user 201 of
	// tenant acme. Empty: one company.
	Tenants map[string]TenantConfig `json:"tenants"`
	// TextTrunk sends a MESSAGE to a number that is not a local user
	// out as an SMS: "gsm" sends it with the first USB modem that the
	// user can use, "gsm@sim1" with modem sim1. "sms" and "sms@main"
	// send it with the API of a trunk provider (docs/sms.md). Empty:
	// such a MESSAGE gets 404. See docs/gsm.md.
	TextTrunk string `json:"text_trunk"`
	// SIPREC sends the audio of the recorded calls to a recording
	// server (RFC 7866); nil for none. app.dial records a call with
	// the "siprec" option or its "siprec" setting.
	SIPREC *SIPRECConfig `json:"siprec"`
	TLSCA  string        `json:"tls_ca"` // a PEM file of more CA certificates for TLS trunks; the system ones are always used
	// TLS is a SIP over TLS socket for the trunks that connect to
	// D-PBX with TLS; nil for none. Its certificate is also the client
	// certificate of the TLS trunks (mutual TLS).
	TLS *TLSConfig `json:"tls"`
	// SharedLines are the users that are a line on more than one
	// phone (shared call appearances), by user. See docs/shared-lines.md.
	SharedLines map[string]SharedLine `json:"shared_lines"`
	// MessageStore is a JSON file for the text messages to users whose
	// phone is not registered. D-PBX sends them when the phone
	// registers again. Empty: such a message gets 480.
	MessageStore string `json:"message_store"`
	MessageDays  int    `json:"message_days"` // the days that a held message waits; default 90
	// ChatRooms are the group chats: a room name to its members. A
	// MESSAGE to a room goes to each other member. See docs/presence.md.
	ChatRooms map[string][]string `json:"chat_rooms"`

	RatePerMinute int `json:"rate_per_minute"` // requests from one IP address; default 120
	Burst         int `json:"burst"`           // default 30
	BanFailures   int `json:"ban_failures"`    // failed authentications before a ban; default 5
	BanWindow     int `json:"ban_window"`      // seconds in which the failures count; default 600
	BanTime       int `json:"ban_time"`        // seconds of a ban; default 3600

	// DSCP is the DSCP marking of the SIP and RTP packets (qos.go).
	// Trunks and lines can change it.
	DSCP DSCPConfig `json:"dscp"`
	// LineDSCP is the DSCP marking of a line, by user, over DSCP.
	LineDSCP map[string]DSCPConfig `json:"line_dscp"`
}

// setDefaults puts the default values in the fields that are zero.
func (c *Config) setDefaults() {
	def := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	if c.Addr == "" {
		c.Addr = "0.0.0.0:5060"
	}
	if c.Realm == "" {
		c.Realm = "dpbx"
	}
	if len(c.Codecs) == 0 {
		c.Codecs = []string{"PCMU", "PCMA"}
	}
	def(&c.RTPMin, 10000)
	def(&c.RTPMax, 20000)
	def(&c.RatePerMinute, 120)
	def(&c.Burst, 30)
	def(&c.BanFailures, 5)
	def(&c.BanWindow, 600)
	def(&c.BanTime, 3600)
	def(&c.MessageDays, defaultMessageDays)
}

// codecsByName are the codecs that the configuration can name.
var codecsByName = map[string]sdp.Codec{
	"PCMU": sdp.PCMU, "PCMA": sdp.PCMA, "CLEARMODE": sdp.Clearmode,
	"G722": sdp.G722, "OPUS": sdp.Opus, "GSM": sdp.GSM,
}

// Channel is the SIP channel driver.
type Channel struct {
	cfg      Config
	mediaTap atomic.Pointer[MediaTap] // gets the RTP packets for a capture; nil for none (capture.go)
	log      *slog.Logger
	host     netip.Addr // from Config.Host; not valid if empty
	trusted  []netip.Prefix
	onSite   []netip.Prefix // from Config.Premises
	prefer   []sdp.Codec
	eps      []*endpoint // the SIP sockets; eps[0] is the default

	pubMu      sync.Mutex
	pubChanged chan struct{}      // closed when the public address changes
	stopPublic func()             // ends the subscription to the public address; nil if none
	certs      module.Certificate // the ACME certificate of the host; nil if the host has none
	clientCert certFunc           // the certificate of the TLS socket, for mutual TLS to the trunks; nil for none

	auth    *auth
	reg     *registrar
	users   atomic.Pointer[map[string]string] // SIP user name to password; "user@tenant" for a tenant
	tenants tenants                           // from cfg.Tenants; set at Provision
	trunks  atomic.Pointer[map[string]*trunk]
	loopsMu sync.Mutex                                   // for loops
	loops   map[*trunk]context.CancelCauseFunc           // the running registration loops
	standby bool                                         // a standby node of a cluster: no trunk registrations; under loopsMu
	onReg   atomic.Pointer[func(user string, b Binding)] // gets each REGISTER, for a cluster
	bg      sync.WaitGroup                               // the work after a REGISTER, for Close
	bgMu    sync.Mutex                                   // guards bgDone against a new task while Close waits
	bgDone  bool                                         // Close started: no new tasks
	idle    atomic.Bool                                  // a branch node that does not serve its site (branch.go)
	passes  sync.Map                                     // user name to the *meetPass of the meeting page (meet.go)
	streams sync.Map                                     // dialog ID to the *stream of an answered call or leg
	ccSubs  sync.Map                                     // Call-ID to the *ccAgent of a call completion subscription
	limiter *guard.Limiter
	ban     *guard.Banlist

	ctx      context.Context // the context of Receive, the parent of all calls
	router   module.Router
	counts   atomic.Pointer[counter]     // the voicemail counts, for the message waiting lamp; nil for none
	mwi      mwiSubs                     // the message-summary and dialog subscriptions
	presence presence                    // the calls of each local user, for the busy lamps
	sca      sharedLines                 // the appearances of the shared lines
	status   statuses                    // the published presence of each user
	held     heldTexts                   // the messages that wait for a phone
	features module.Features             // the host, for the DND of presence; nil for none
	sites    module.Admission            // the host, for the bandwidth of the sites; nil for none
	texts    module.Texter               // the host, for TextTrunk; nil if it cannot send texts
	inboxes  module.Inboxes              // the host, for the inboxes of apps; nil for none
	desks    module.HotDesks             // the users at shared phones; nil for none
	chatHook atomic.Pointer[chatHookBox] // the chat bridge (SetChatHook); nil for none
}

// ModuleInfo returns the registry entry of the module.
func (*Channel) ModuleInfo() module.Info { return info }

// Provision reads the configuration and opens the UDP socket.
//
//   - host: the host of the instance. A nil host gives the defaults.
func (c *Channel) Provision(host module.Host) error {
	c.log = slog.Default()
	if host != nil {
		c.log = host.Logger()
		if cn, ok := host.(counter); ok {
			c.counts.Store(&cn)
		}
		c.texts, _ = host.(module.Texter)
		c.inboxes, _ = host.(module.Inboxes)
		c.desks, _ = host.(module.HotDesks)
		c.features, _ = host.(module.Features)
		c.sites, _ = host.(module.Admission)
		if err := host.Decode(&c.cfg); err != nil {
			return err
		}
	}
	c.cfg.setDefaults()
	if err := c.parseConfig(); err != nil {
		return err
	}

	var nets network.Set
	if n, ok := host.(module.Networks); ok {
		nets = n.Networks()
	}
	specs, err := c.specs(nets)
	if err != nil {
		return err
	}
	if cs, ok := host.(module.Certificate); ok {
		c.certs = cs
	}
	if err := c.tlsSocket(specs); err != nil {
		return err
	}
	ws, err := c.webSocketSpecs(nets)
	if err != nil {
		return err
	}
	specs = append(specs, ws...)
	tlsConf, err := c.tlsConfig()
	if err != nil {
		return err
	}
	for _, sp := range specs {
		ep, err := c.newEndpoint(sp, tlsConf)
		if err != nil {
			c.Close()
			return err
		}
		c.eps = append(c.eps, ep)
	}
	c.pubChanged = make(chan struct{})
	if pub, ok := host.(module.PublicIP); ok && c.followsPublic() {
		c.setPublic(pub.PublicIP())
		c.stopPublic = pub.OnPublicIP(c.setPublic)
	}
	if c.tenants, err = parseTenants(c.cfg.Tenants, c.cfg.Trunks); err != nil {
		c.Close()
		return err
	}
	if err := c.Reconfigure(c.cfg.Users, c.cfg.Trunks); err != nil {
		c.Close()
		return err
	}

	c.auth = newAuth(c.cfg.Realm, func(u string) (string, bool) { p, ok := (*c.users.Load())[u]; return p, ok })
	c.auth.pass = c.usePass
	c.reg = newRegistrar(c.isShared)
	c.limiter = guard.NewLimiter(c.cfg.RatePerMinute, c.cfg.Burst, nil)
	c.ban = guard.NewBanlist(c.cfg.BanFailures, time.Duration(c.cfg.BanWindow)*time.Second,
		time.Duration(c.cfg.BanTime)*time.Second, nil)
	return nil
}

// comfortNoise tells if voice calls negotiate comfort noise.
func (c *Channel) comfortNoise() bool { return c.cfg.ComfortNoise == nil || *c.cfg.ComfortNoise }

// parseConfig checks the configuration and fills the parsed fields.
func (c *Channel) parseConfig() error {
	var err error
	if c.cfg.Host != "" && c.cfg.Host != hostAuto {
		if c.host, err = netip.ParseAddr(c.cfg.Host); err != nil {
			return fmt.Errorf("host: %w", err)
		}
	}
	if c.onSite, err = parsePrefixes(c.cfg.Premises); err != nil {
		return fmt.Errorf("premises: %w", err)
	}
	if c.trusted, err = parsePrefixes(c.cfg.Trusted); err != nil {
		return fmt.Errorf("trusted: %w", err)
	}
	if err := c.cfg.checkDSCP(); err != nil {
		return err
	}
	if c.prefer, err = parseCodecs(c.cfg.Codecs); err != nil {
		return err
	}
	if err := checkSRTPMode(c.cfg.SRTP); err != nil {
		return err
	}
	if err := c.cfg.checkSharedLines(); err != nil {
		return err
	}
	for room, members := range c.cfg.ChatRooms {
		if len(members) == 0 {
			return fmt.Errorf("chat room %s: no members", room)
		}
	}
	if err := c.held.open(c.cfg.MessageStore, c.cfg.MessageDays); err != nil {
		return fmt.Errorf("message_store: %w", err)
	}
	if c.cfg.RTPMin < 1024 || c.cfg.RTPMax > 65535 || c.cfg.RTPMin > c.cfg.RTPMax {
		return fmt.Errorf("rtp ports: %d-%d is not a valid range", c.cfg.RTPMin, c.cfg.RTPMax)
	}
	return nil
}

// tlsConfig returns the TLS configuration of the trunks: the system
// CA certificates and the certificates of Config.TLSCA.
func (c *Channel) tlsConfig() (*tls.Config, error) {
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if get := c.clientCert; get != nil {
		conf.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return get(nil) }
	}
	if c.cfg.TLSCA == "" {
		return conf, nil
	}
	pem, err := os.ReadFile(c.cfg.TLSCA)
	if err != nil {
		return nil, fmt.Errorf("tls_ca: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("tls_ca: %s has no PEM certificates", c.cfg.TLSCA)
	}
	conf.RootCAs = pool
	return conf, nil
}

// parsePrefixes parses IP prefixes ("192.0.2.0/24") and single
// addresses ("192.0.2.1").
func parsePrefixes(list []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range list {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, err2 := netip.ParseAddr(s)
			if err2 != nil {
				return nil, err
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// parseCodecs parses codec names, in order of preference.
func parseCodecs(names []string) ([]sdp.Codec, error) {
	out := make([]sdp.Codec, 0, len(names))
	for _, name := range names {
		codec, ok := codecsByName[strings.ToUpper(name)]
		if !ok {
			return nil, fmt.Errorf("codecs: %q is not known", name)
		}
		out = append(out, codec)
	}
	return out, nil
}

// Reconfigure replaces the users and the trunks while calls run. A
// trunk with the same name and configuration stays the same, with its
// limit counters and its registration. A call on a removed or changed
// trunk continues to its end. If a trunk configuration is not valid,
// nothing changes.
//
//   - users: the SIP user name to password.
//   - trunks: the trunks by name.
func (c *Channel) Reconfigure(users map[string]string, trunks map[string]TrunkConfig) error {
	c.loopsMu.Lock()
	defer c.loopsMu.Unlock()
	old := map[string]*trunk{}
	if p := c.trunks.Load(); p != nil {
		old = *p
	}
	next := make(map[string]*trunk, len(trunks))
	for name, tc := range trunks {
		if t, ok := old[name]; ok && reflect.DeepEqual(t.given, tc) {
			next[name] = t
			continue
		}
		if !c.hasEndpoint(tc.Network) {
			return fmt.Errorf("trunk %s: network %q has no \"listen\" entry", name, tc.Network)
		}
		t, err := newTrunk(name, tc, dnsLocator)
		if err != nil {
			return err
		}
		next[name] = t
	}
	for name := range trunks {
		if _, ok := c.tenants.byName[name]; ok {
			return fmt.Errorf("trunk %s: a tenant has the same name", name)
		}
	}
	u := maps.Clone(users)
	if u == nil {
		u = map[string]string{}
	}
	c.tenants.users(u)
	c.users.Store(&u)
	c.trunks.Store(&next)
	// Stop the loops of the trunks that went away or changed. A loop
	// unregisters if no new loop registers the same binding.
	for t, stop := range c.loops {
		if n := next[t.name]; n != t {
			cause := errUnregister
			if n != nil && n.sameBinding(t) {
				cause = context.Canceled
			}
			stop(cause)
			delete(c.loops, t)
		}
	}
	if c.ctx != nil {
		c.startLoops()
	}
	return nil
}

// startLoops starts a registration loop for each trunk with register,
// and a keepalive loop for each trunk with keepalive, that has none. The caller holds c.loopsMu, and c.ctx is set.
func (c *Channel) startLoops() {
	if c.standby {
		return
	}
	if c.loops == nil {
		c.loops = make(map[*trunk]context.CancelCauseFunc)
	}
	for _, t := range *c.trunks.Load() {
		if _, ok := c.loops[t]; ok || (!t.cfg.Register && t.cfg.Keepalive == 0) {
			continue
		}
		ctx, cancel := context.WithCancelCause(c.ctx)
		c.loops[t] = cancel
		if t.cfg.Keepalive > 0 {
			go c.keepaliveLoop(ctx, t)
		}
		if t.cfg.Register {
			go c.registerLoop(ctx, t)
		}
	}
}

// trunk returns a trunk by name.
func (c *Channel) trunk(name string) (*trunk, bool) {
	t, ok := (*c.trunks.Load())[name]
	return t, ok
}

// LocalAddr returns the address of the SIP socket.
func (c *Channel) LocalAddr() netip.AddrPort { return c.eps[0].localAddr() }

// Receive serves SIP on the socket until ctx ends. It gives each call
// to r.
func (c *Channel) Receive(ctx context.Context, r module.Router) error {
	c.loopsMu.Lock()
	c.ctx, c.router = ctx, r
	c.startLoops()
	c.loopsMu.Unlock()
	go c.prune(ctx)
	errs := make(chan error, len(c.eps))
	for _, ep := range c.eps {
		go func() { errs <- ep.serve(ctx) }()
	}
	var err error
	for range c.eps {
		err = errors.Join(err, <-errs)
	}
	return err
}

// prune removes old guard and registrar entries once a minute.
func (c *Channel) prune(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.limiter.Prune()
			c.ban.Prune()
			c.reg.prune()
		}
	}
}

// Scheme returns "sip": the targets of Dial are "sip:user" and
// "sip:number@trunk".
func (*Channel) Scheme() string { return "sip" }

// Registered returns the binding of a user, if the user is registered.
func (c *Channel) Registered(user string) (Binding, bool) { return c.reg.get(user) }

// binding returns the binding that rings a user: the binding of the
// shared phone that the user is logged in at (hot-desking), or else
// the binding of the user.
func (c *Channel) binding(user string) (Binding, bool) {
	if c.desks != nil {
		if desk, ok := c.desks.UserDesk(user); ok {
			if b, ok := c.reg.get(desk); ok {
				return b, true
			}
		}
	}
	return c.reg.get(user)
}

// OnRegister sets the function that gets each binding that a REGISTER
// adds, replaces or removes. A removal has a zero Expires. The function
// runs on the goroutine of the request, so it must not block. A
// cluster node uses it to copy the registrations to its peers.
//
//   - fn: the function; nil for none.
func (c *Channel) OnRegister(fn func(user string, b Binding)) {
	if fn == nil {
		c.onReg.Store(nil)
		return
	}
	c.onReg.Store(&fn)
}

// Learn adds, replaces or removes (zero or past Expires) the binding
// of a user that a peer of a cluster received. It does not call the
// OnRegister function.
//
//   - user: the SIP user.
//   - b: the binding, with its Expires.
func (c *Channel) Learn(user string, b Binding) { c.reg.put(user, b) }

// SetStandby sets the role of this node in a cluster. A standby node
// does not register its trunks with the providers, because the active
// node registers them; it stops its registration loops without a
// removal. An active node starts them again.
//
//   - standby: true for the standby role.
func (c *Channel) SetStandby(standby bool) {
	c.loopsMu.Lock()
	defer c.loopsMu.Unlock()
	c.standby = standby
	if standby {
		for t, stop := range c.loops {
			stop(context.Canceled)
			delete(c.loops, t)
		}
		return
	}
	if c.ctx != nil {
		c.startLoops()
	}
}

// Registrations returns the current registrations, by SIP user.
func (c *Channel) Registrations() map[string]Binding { return c.reg.all() }

// Close closes the socket and the SIP stack.
func (c *Channel) Close() error {
	if c.stopPublic != nil {
		c.stopPublic()
	}
	var errs []error
	for _, ep := range c.eps {
		errs = append(errs, ep.close())
	}
	c.bgMu.Lock()
	c.bgDone = true // a REGISTER that comes now starts no task
	c.bgMu.Unlock()
	c.bg.Wait() // the held messages are saved before Close returns
	return errors.Join(errs...)
}

// goBg runs a task after a REGISTER in its own goroutine. Close waits
// for the tasks. After Close starts, goBg does not run the task, so
// that no task starts while Close waits.
func (c *Channel) goBg(f func()) {
	c.bgMu.Lock()
	defer c.bgMu.Unlock()
	if c.bgDone {
		return
	}
	c.bg.Go(f)
}

// hostAuto is the Host value that follows the public address.
const hostAuto = "auto"

// followsPublic tells if an endpoint follows the public address.
func (c *Channel) followsPublic() bool {
	for _, ep := range c.eps {
		if ep.auto {
			return true
		}
	}
	return false
}

// setPublic sets a new public address on the endpoints that follow it,
// and tells the registrations of the trunks to register again with the
// new Contact.
func (c *Channel) setPublic(a netip.Addr) {
	if !a.IsValid() {
		return
	}
	for _, ep := range c.eps {
		ep.setPublic(a)
	}
	c.pubMu.Lock()
	close(c.pubChanged)
	c.pubChanged = make(chan struct{})
	c.pubMu.Unlock()
	c.log.Info("sip: public address", "addr", a)
}

// publicChanged returns a channel that closes at the next change of the
// public address.
func (c *Channel) publicChanged() <-chan struct{} {
	c.pubMu.Lock()
	defer c.pubMu.Unlock()
	return c.pubChanged
}

// sourceIP returns the IP address of the sender of a request, as a
// string with no port.
func sourceIP(req *sip.Request) string {
	ap, err := netip.ParseAddrPort(req.Source())
	if err != nil {
		host, _, _ := net.SplitHostPort(req.Source())
		return host
	}
	return ap.Addr().Unmap().String()
}

// respond sends a response with no body and logs a send error.
func (c *Channel) respond(req *sip.Request, tx sip.ServerTransaction, code int, reason string, headers ...sip.Header) {
	res := sip.NewResponseFromRequest(req, code, reason, nil)
	for _, h := range headers {
		res.AppendHeader(h)
	}
	if err := tx.Respond(res); err != nil {
		c.log.Debug("sip: respond", "code", code, "err", err)
	}
}

// admit applies the rate limit and the ban list to a request. It
// returns false if the request must stop; then it already responded,
// or it drops a banned request with no response.
func (c *Channel) admit(req *sip.Request, tx sip.ServerTransaction, ip string) bool {
	if c.ban.Banned(ip) {
		return false
	}
	if !c.limiter.Allow(ip) {
		c.respond(req, tx, 503, "Service Unavailable", sip.NewHeader("Retry-After", "60"))
		return false
	}
	return true
}

// source tells where an incoming request comes from: a trunk, a
// trusted address (trunk nil, trusted true), or neither.
//
//   - src: the source address and port of the request.
func (c *Channel) source(src string) (t *trunk, trusted bool) {
	ap, err := netip.ParseAddrPort(src)
	if err != nil {
		return nil, false
	}
	a := ap.Addr().Unmap()
	ap = netip.AddrPortFrom(a, ap.Port())
	for _, t := range *c.trunks.Load() {
		if t.matches(ap) {
			return t, true
		}
	}
	for _, p := range c.trusted {
		if p.Contains(a) {
			return nil, true
		}
	}
	return nil, false
}

// anonymous returns the context of an INVITE that does not log in:
// Courtesy for a Premises address, if it is set, else Anonymous. It
// returns false if that context is not set, the request has
// credentials, or its From user is a local user. A local user always
// gets a challenge, so that a phone that can log in is never put in
// the jail.
//
//   - onSite: the source is a Premises address.
func (c *Channel) anonymous(req *sip.Request, onSite bool) (string, bool) {
	name := c.cfg.Anonymous
	if onSite && c.cfg.Courtesy != "" {
		name = c.cfg.Courtesy
	}
	if name == "" || req.GetHeader("Proxy-Authorization") != nil {
		return "", false
	}
	from := req.From()
	if from == nil {
		return name, true
	}
	_, known := (*c.users.Load())[qualify(from.Address.User, c.requestTenant(req))]
	return name, !known
}

// origin returns where the caller of an INVITE is (guard.Caller.Origin),
// or "" when Premises is empty.
//
//   - ip: the source address.
//   - trunk: the call comes from a trunk.
func (c *Channel) origin(ip string, trunk bool) string {
	if len(c.onSite) == 0 {
		return ""
	}
	if !trunk {
		if a, err := netip.ParseAddr(ip); err == nil && slices.ContainsFunc(c.onSite, func(p netip.Prefix) bool { return p.Contains(a) }) {
			return guard.OriginPremises
		}
	}
	return guard.OriginOutside
}

// authorize does digest authentication for a request. It returns the
// user name, or false after it sent a challenge or a rejection.
//
//   - proxy: true for INVITE (407 and Proxy-Authorization), false for
//     REGISTER (401 and Authorization).
func (c *Channel) authorize(req *sip.Request, tx sip.ServerTransaction, ip string, proxy bool) (string, bool) {
	hdr, code, reason, chalHdr := "Authorization", 401, "Unauthorized", "WWW-Authenticate"
	if proxy {
		hdr, code, reason, chalHdr = "Proxy-Authorization", 407, "Proxy Authentication Required", "Proxy-Authenticate"
	}
	h := req.GetHeader(hdr)
	if h == nil {
		c.respond(req, tx, code, reason, sip.NewHeader(chalHdr, c.auth.challenge(ip, false)))
		return "", false
	}
	user, res := c.auth.check(h.Value(), string(req.Method), ip, c.requestTenant(req))
	switch res {
	case authOK:
		c.ban.Success(ip)
		return user, true
	case authStale, authChallenge:
		c.respond(req, tx, code, reason, sip.NewHeader(chalHdr, c.auth.challenge(ip, res == authStale)))
	default:
		if c.ban.Fail(ip) {
			c.log.Warn("sip: banned after failed authentication", "ip", ip, "user", user)
		}
		c.respond(req, tx, 403, "Forbidden")
	}
	return "", false
}

// onRegister handles REGISTER: it authenticates the user and keeps the
// binding (RFC 3261 section 10).
func (c *Channel) onRegister(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	ip := sourceIP(req)
	if !c.admit(req, tx, ip) {
		return
	}
	if ep.noRegister {
		c.respond(req, tx, 403, "Forbidden") // no phones on this network
		return
	}
	if c.refuseIdle(req, tx) {
		return // the head office serves the phones
	}
	user, ok := c.authorize(req, tx, ip, false)
	if !ok {
		return
	}
	if to := req.To(); to == nil || qualify(to.Address.User, c.requestTenant(req)) != user {
		c.respond(req, tx, 403, "Forbidden")
		return
	}

	expires := 3600
	if h := req.GetHeader("Expires"); h != nil {
		if v, err := strconv.Atoi(strings.TrimSpace(h.Value())); err == nil {
			expires = v
		}
	}
	contact := req.Contact()
	if contact != nil {
		if v, ok := contact.Params.Get("expires"); ok {
			if n, err := strconv.Atoi(v); err == nil {
				expires = n
			}
		}
	}
	expires = min(expires, 7200)
	if contact == nil || contact.Address.Wildcard {
		expires = 0 // "Contact: *" or no contact removes the binding
	}
	b := Binding{Source: req.Source(), Network: ep.name}
	if contact != nil {
		b.Contact = contact.Address.String()
	}
	b = c.reg.set(user, b, time.Duration(expires)*time.Second)
	if fn := c.onReg.Load(); fn != nil {
		(*fn)(user, b)
	}
	c.goBg(func() { c.notifyEvent(user, evPresence) }) // online or offline

	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	if contact != nil && expires > 0 {
		res.AppendHeader(contact.Clone())
	}
	res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	if err := tx.Respond(res); err != nil {
		c.log.Debug("sip: respond to REGISTER", "err", err)
	}
	c.log.Info("sip: register", "user", user, "source", b.Source, "expires", expires)
	if expires > 0 {
		go c.notifyRegistered(user)
		c.goBg(func() { c.deliverHeld(user) })
	}
}

// onOptions answers OPTIONS, which ATAs and trunks send as a keepalive.
func (c *Channel) onOptions(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	if c.admit(req, tx, sourceIP(req)) {
		c.respond(req, tx, 200, "OK", sip.NewHeader("Allow", "INVITE, ACK, BYE, CANCEL, OPTIONS, REGISTER, UPDATE, REFER, SUBSCRIBE, PUBLISH, MESSAGE, INFO"))
	}
}

// onAck confirms a dialog.
func (c *Channel) onAck(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	if err := ep.dialogs.ReadAck(req, tx); err != nil {
		c.log.Debug("sip: ACK", "err", err)
	}
}

// onBye ends a dialog, incoming or outgoing. The call goroutine sees
// the end of the dialog context and stops.
func (c *Channel) onBye(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	if err := ep.dialogs.ReadBye(req, tx); err != nil {
		c.respond(req, tx, 481, "Call/Transaction Does Not Exist")
	}
}

// onInvite handles a new call. sipgo calls it in a new goroutine for
// each request, so it runs the call to the end.
func (c *Channel) onInvite(ep *endpoint, req *sip.Request, tx sip.ServerTransaction) {
	ip := sourceIP(req)
	if !c.admit(req, tx, ip) {
		return
	}
	if inDialog(req) {
		c.onReinvite(ep, req, tx) // the dialog ID is the authentication
		return
	}
	from, trusted := c.source(req.Source())
	if !trusted && c.refuseIdle(req, tx) {
		return // the head office serves the phones
	}
	var caller guard.Caller
	if trusted {
		caller.User = req.From().Address.User // the caller ID from the trunk; not authenticated
		caller.Context = c.cfg.TrustedContext
		if from != nil {
			caller.Trunk, caller.Context = from.name, from.cfg.Context
		}
		caller.Attest = attestation(req)
		caller.Diverted, caller.DivertReason = diversion(req)
	} else if name, ok := c.anonymous(req, c.origin(ip, false) == guard.OriginPremises); ok {
		caller = guard.Caller{User: req.From().Address.User, Context: name}
	} else {
		user, ok := c.authorize(req, tx, ip, true)
		if !ok {
			return
		}
		caller = guard.Caller{Authenticated: true, User: user}
		if t := tenantOfUser(user); t != "" {
			caller.Tenant, caller.Context = t, c.tenants.byName[t].Context
		}
	}
	caller.Name = req.From().DisplayName
	caller.Origin = c.origin(ip, caller.Trunk != "")
	// A phone that logged in can take the place of another dialog of
	// its user (RFC 3891), for example a held call of a shared line.
	var (
		replaces string
		app      scaRef
		undoSCA  func()
	)
	if caller.Authenticated && caller.Trunk == "" {
		replaces = replacesID(req)
		if c.isShared(caller.User) {
			var code int
			if app, undoSCA, replaces, code = c.sharedInvite(req, caller.User, replaces); code != 0 {
				c.respond(req, tx, code, refusal[code])
				return
			}
		}
	}
	body, boundary := messageBody(req)
	offer, err := sdp.Parse(body)
	if err != nil {
		c.respond(req, tx, 488, "Not Acceptable Here")
		return
	}
	caller.Addr, _ = netip.ParseAddr(ip)
	if caller.Trunk == "" {
		caller.Location = phoneLocation(req, boundary)
	}
	srtpMode := c.srtpMode(from)
	if err := checkOffer(srtpMode, offer); err != nil {
		c.log.Info("sip: INVITE refused", "id", req.CallID().Value(), "err", err)
		c.respond(req, tx, 488, "Not Acceptable Here")
		return
	}
	// A phone takes the bandwidth of its site; trunks are at the main
	// site. Over the limit, the call goes to the target of the site.
	dest := req.Recipient.User
	var (
		grant module.Grant
		site  string
	)
	if !trusted {
		user := ""
		if caller.Authenticated {
			user = caller.User
		}
		var err error
		if grant, site, err = c.admitLeg(user, req.Source(), offerFormats(offer)); err != nil {
			over := c.sites.OverLimit(site)
			c.log.Info("sip: over the bandwidth of the site", "id", req.CallID().Value(), "site", site, "target", over)
			if over == "" {
				code, reason := sipStatus(causeNoCircuit)
				c.respond(req, tx, code, reason)
				return
			}
			dest = over
		}
	}
	if grant.Release != nil {
		defer grant.Release() // also when the call cannot start
	}
	var contact *sip.ContactHeader
	if from != nil {
		contact = from.contactHeader(ep)
	}
	dlg, err := ep.dialogs.ReadInvite(req, tx, contact)
	if err != nil {
		c.respond(req, tx, 400, "Bad Request")
		return
	}
	defer dlg.Close()
	dlg.Respond(100, "Trying", nil)

	line := ""
	if caller.Authenticated && caller.Trunk == "" {
		line = caller.User
	}
	call := &call{ch: c, ep: ep, dlg: dlg, offer: offer, srtp: srtpMode, trusted: trusted, caller: caller, local: ep.mediaAddr(req), prefer: c.prefer,
		ref: newReferable(caller, caller.Authenticated && caller.Trunk == ""), sca: app, undoSCA: undoSCA, replaces: replaces, grant: grant, site: site,
		marks: c.marks(from, line)}
	defer call.endAppearance()
	defer call.releaseGrant() // a grant for a modem replaces the first grant
	if from != nil && from.prefer != nil {
		call.prefer = from.prefer
	}
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	stop := context.AfterFunc(dlg.Context(), cancel) // BYE or CANCEL ends the call
	defer stop()

	if caller.Authenticated && caller.Trunk == "" {
		// The lamp of the user shows that it is in a call.
		id := callID(req)
		c.setDialog(caller.User, id, dialogState{direction: dirInitiator, state: dlgConfirmed, peer: dest, parent: id})
		defer c.setDialog(caller.User, id, dialogState{direction: dirInitiator, state: dlgTerminated})
	}
	err = c.router.Route(ctx, call, dest)
	call.finish(err)
	if err != nil && !errors.Is(err, context.Canceled) {
		c.log.Info("sip: call ended", "id", call.ID(), "dest", dest, "err", err)
	}
}
