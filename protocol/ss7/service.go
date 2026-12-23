package ss7

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/D-Modem/pbx/protocol/dahdi"
	"github.com/D-Modem/pbx/protocol/ss7/m2pa"
	"github.com/D-Modem/pbx/protocol/ss7/m3ua"
	"github.com/D-Modem/pbx/protocol/ss7/mtp2"
	"github.com/D-Modem/pbx/protocol/ss7/mtp3"
	"github.com/D-Modem/pbx/protocol/ss7/sctp"
)

// Config is the "ss7" object of the configuration file.
type Config struct {
	// PointCode is the local point code, for example "2-100-3".
	PointCode string `json:"pointCode"`
	// Format is the point code format: "itu" (the default) or "ansi".
	Format string `json:"format,omitempty"`
	// National sets the network indicator to national (2); the default
	// is international (0).
	National bool `json:"national,omitempty"`
	// STP transfers the messages for other point codes between links.
	STP bool `json:"stp,omitempty"`
	// Listen is the local address of the kernel SCTP server, for
	// example "0.0.0.0:2905"; empty for none. Links with the role
	// "server" and the transport "sctp" use it.
	Listen string `json:"listen,omitempty"`
	// Links are the M3UA associations.
	Links []LinkConfig `json:"links"`
}

// LinkConfig is one M3UA association.
type LinkConfig struct {
	Name string `json:"name"`
	// Remote is the address of the far end, "host:port". For a server
	// link, only its address must match.
	Remote string `json:"remote"`
	// Local is the local address of a client or a UDP link; empty lets
	// the system choose (not for a UDP server).
	Local string `json:"local,omitempty"`
	// Transport is "sctp" (the default; Linux only), "udp" (SCTP over
	// UDP, RFC 6951) or "dahdi" (MTP2 on a timeslot of an E1 or T1
	// card).
	Transport string `json:"transport,omitempty"`
	// Protocol is "m3ua" (the default) or "m2pa" (RFC 4165). The
	// "dahdi" transport uses "mtp2".
	Protocol string `json:"protocol,omitempty"`
	// Channel is the DAHDI channel of the signalling timeslot, for the
	// "dahdi" transport.
	Channel int `json:"channel,omitempty"`
	// Role is "asp" (the default: D-PBX connects, and with M3UA starts
	// ASPUP and ASPAC) or "server" (the far end does).
	Role string `json:"role,omitempty"`
	// RoutingContext is the routing context; 0 for none.
	RoutingContext uint32 `json:"routingContext,omitempty"`
	// TrafficMode is "override", "loadshare" or "broadcast"; empty
	// sends none.
	TrafficMode string `json:"trafficMode,omitempty"`
	// Heartbeat is the BEAT interval in seconds; 0 for none.
	Heartbeat int `json:"heartbeat,omitempty"`
	// Routes are the destination point codes that the link reaches.
	// None puts the link on the default route.
	Routes []string `json:"routes,omitempty"`
}

// link is a resolved LinkConfig.
type link struct {
	LinkConfig
	cfg    m3ua.Config
	m2pa   bool   // the link is M2PA, not M3UA
	mtp2   bool   // the link is MTP2 on a DAHDI timeslot
	ppid   uint32 // the SCTP payload protocol identifier
	remote netip.AddrPort
	local  netip.AddrPort
	dpcs   []uint32
}

// Service runs the M3UA associations and the MTP3 router.
type Service struct {
	Router *mtp3.Router
	Format mtp3.Format

	log   *slog.Logger
	links []*link
	lis   *sctp.Listener

	mu    sync.Mutex
	state map[string]m3ua.State
	conns map[string]assoc

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// assoc is a running link: an M3UA association or an M2PA link.
type assoc interface {
	mtp3.Link
	Done() <-chan struct{}
	Close() error
}

// retry is the wait before a new attempt of a client link.
const retry = 5 * time.Second

// Start checks the configuration and starts the links. A client link
// connects again after each failure, until Close.
func Start(cfg Config, log *slog.Logger) (*Service, error) {
	if log == nil {
		log = slog.Default()
	}
	f, err := mtp3.ParseFormat(cfg.Format)
	if err != nil {
		return nil, err
	}
	pc, err := f.ParsePC(cfg.PointCode)
	if err != nil {
		return nil, fmt.Errorf("ss7: pointCode: %w", err)
	}
	var ni uint8
	if cfg.National {
		ni = 2
	}
	s := &Service{Router: mtp3.NewRouter(pc, ni, log), Format: f, log: log,
		state: make(map[string]m3ua.State), conns: make(map[string]assoc)}
	s.Router.SetSTP(cfg.STP)
	seen := map[string]bool{}
	for _, lc := range cfg.Links {
		l, err := resolve(lc, f, log)
		if err != nil {
			return nil, err
		}
		if seen[l.Name] {
			return nil, fmt.Errorf("ss7: link %q is twice", l.Name)
		}
		seen[l.Name] = true
		s.links = append(s.links, l)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	if cfg.Listen != "" {
		addr, err := netip.ParseAddrPort(cfg.Listen)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("ss7: listen: %w", err)
		}
		if s.lis, err = sctp.ListenSCTP(addr, m3ua.PPID); err != nil {
			cancel()
			return nil, err
		}
		s.wg.Go(func() { s.acceptSCTP(ctx) })
	}
	for _, l := range s.links {
		switch {
		case l.mtp2:
			s.wg.Go(func() { s.runSlot(ctx, l) })
		case l.Transport == "udp":
			s.wg.Go(func() { s.runUDP(ctx, l) })
		case l.cfg.Role == m3ua.RoleASP:
			s.wg.Go(func() { s.runClient(ctx, l) })
		case l.m2pa:
			// An M2PA server link listens on its own local address.
			lis, err := sctp.ListenSCTP(l.local, l.ppid)
			if err != nil {
				cancel()
				s.wg.Wait()
				return nil, fmt.Errorf("ss7: link %q: %w", l.Name, err)
			}
			s.wg.Go(func() { s.acceptLink(ctx, l, lis) })
		}
	}
	return s, nil
}

// resolve checks a link configuration.
func resolve(lc LinkConfig, f mtp3.Format, log *slog.Logger) (*link, error) {
	l := &link{LinkConfig: lc}
	bad := func(format string, args ...any) (*link, error) {
		return nil, fmt.Errorf("ss7: link %q: "+format, append([]any{lc.Name}, args...)...)
	}
	if lc.Name == "" {
		return bad("no name")
	}
	var err error
	if lc.Transport == "dahdi" {
		if lc.Channel < 1 {
			return bad("a dahdi link needs the channel of its timeslot")
		}
		if lc.Protocol != "" && lc.Protocol != "mtp2" {
			return bad("a dahdi link uses mtp2, not %q", lc.Protocol)
		}
		l.mtp2 = true
		l.dpcs, err = routes(lc, f)
		if err != nil {
			return bad("%v", err)
		}
		l.cfg.Log = log.With("link", lc.Name)
		return l, nil
	}
	if l.remote, err = netip.ParseAddrPort(lc.Remote); err != nil {
		return bad("remote: %v", err)
	}
	if lc.Local != "" {
		if l.local, err = netip.ParseAddrPort(lc.Local); err != nil {
			return bad("local: %v", err)
		}
	}
	switch lc.Transport {
	case "", "sctp":
		l.Transport = "sctp"
	case "udp":
		if !l.local.IsValid() || l.local.Port() == 0 {
			return bad("a udp link needs a local address with a port")
		}
	default:
		return bad("transport %q is not sctp or udp", lc.Transport)
	}
	switch lc.Protocol {
	case "", "m3ua":
		l.ppid = m3ua.PPID
	case "m2pa":
		l.m2pa, l.ppid = true, m2pa.PPID
		if lc.Role == "server" && l.Transport == "sctp" && (!l.local.IsValid() || l.local.Port() == 0) {
			return bad("an m2pa server link needs a local address with a port")
		}
	default:
		return bad("protocol %q is not m3ua or m2pa", lc.Protocol)
	}
	l.cfg = m3ua.Config{RoutingContext: lc.RoutingContext, Heartbeat: time.Duration(lc.Heartbeat) * time.Second,
		Log: log.With("link", lc.Name)}
	switch lc.Role {
	case "", "asp":
	case "server":
		l.cfg.Role = m3ua.RoleServer
	default:
		return bad("role %q is not asp or server", lc.Role)
	}
	switch lc.TrafficMode {
	case "":
	case "override":
		l.cfg.TrafficMode = m3ua.TrafficOverride
	case "loadshare":
		l.cfg.TrafficMode = m3ua.TrafficLoadshare
	case "broadcast":
		l.cfg.TrafficMode = m3ua.TrafficBroadcast
	default:
		return bad("trafficMode %q is not known", lc.TrafficMode)
	}
	if l.dpcs, err = routes(lc, f); err != nil {
		return bad("%v", err)
	}
	return l, nil
}

// routes reads the destination point codes of a link.
func routes(lc LinkConfig, f mtp3.Format) ([]uint32, error) {
	var out []uint32
	for _, r := range lc.Routes {
		pc, err := f.ParsePC(r)
		if err != nil {
			return nil, err
		}
		out = append(out, pc)
	}
	return out, nil
}

// runClient connects a kernel SCTP client link again after each end.
func (s *Service) runClient(ctx context.Context, l *link) {
	for ctx.Err() == nil {
		conn, err := sctp.DialSCTP(l.local, l.remote, l.ppid)
		if err == nil {
			s.run(ctx, l, conn)
		} else {
			s.log.Warn("ss7: connect", "link", l.Name, "err", err)
		}
		sleep(ctx, retry)
	}
}

// runUDP runs an SCTP over UDP link, as a client or a server, again
// after each end.
func (s *Service) runUDP(ctx context.Context, l *link) {
	for ctx.Err() == nil {
		uc, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(l.local))
		if err != nil {
			s.log.Warn("ss7: udp", "link", l.Name, "err", err)
			sleep(ctx, retry)
			continue
		}
		pc := sctp.PeerConn(uc, net.UDPAddrFromAddrPort(l.remote))
		stop := context.AfterFunc(ctx, func() { uc.Close() })
		var conn sctp.Conn
		if l.cfg.Role == m3ua.RoleServer {
			conn, err = sctp.AcceptUDP(pc, l.ppid)
		} else {
			conn, err = sctp.DialUDP(pc, l.ppid)
		}
		if err == nil {
			s.run(ctx, l, conn)
		} else {
			s.log.Warn("ss7: sctp over udp", "link", l.Name, "err", err)
		}
		stop()
		uc.Close()
		sleep(ctx, retry)
	}
}

// acceptSCTP accepts the kernel SCTP associations of server links.
func (s *Service) acceptSCTP(ctx context.Context) {
	stop := context.AfterFunc(ctx, func() { s.lis.Close() })
	defer stop()
	for {
		conn, from, err := s.lis.Accept()
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("ss7: accept", "err", err)
			}
			return
		}
		l := s.serverLink(from)
		if l == nil {
			s.log.Warn("ss7: association from an unknown address refused", "from", from)
			conn.Close()
			continue
		}
		s.wg.Go(func() { s.run(ctx, l, conn) })
	}
}

// acceptLink accepts the kernel SCTP associations of an M2PA server
// link, one at a time.
func (s *Service) acceptLink(ctx context.Context, l *link, lis *sctp.Listener) {
	stop := context.AfterFunc(ctx, func() { lis.Close() })
	defer stop()
	for {
		conn, from, err := lis.Accept()
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("ss7: accept", "link", l.Name, "err", err)
			}
			return
		}
		if from.Addr().Unmap() != l.remote.Addr() {
			s.log.Warn("ss7: association from an unknown address refused", "link", l.Name, "from", from)
			conn.Close()
			continue
		}
		s.run(ctx, l, conn)
	}
}

// serverLink returns the server link whose remote address is from.
func (s *Service) serverLink(from netip.AddrPort) *link {
	for _, l := range s.links {
		if l.cfg.Role == m3ua.RoleServer && !l.m2pa && l.Transport == "sctp" && l.remote.Addr() == from.Addr().Unmap() {
			return l
		}
	}
	return nil
}

// run runs one association of a link until it ends.
func (s *Service) run(ctx context.Context, l *link, conn sctp.Conn) {
	h := m3ua.Handler{
		Data:        func(_ uint32, d m3ua.ProtocolData) { s.Router.Deliver(l.Name, d) },
		Destination: func(pc uint32, ok bool) { s.Router.SetAvailable(l.Name, pc, ok) },
		State:       func(st m3ua.State) { s.setState(l.Name, st) },
	}
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	var a assoc
	var err error
	if l.m2pa {
		var ml *m2pa.Link
		ml, err = m2pa.Start(sctx, conn, m2pa.Config{Format: s.Format, Log: l.cfg.Log},
			func(d m3ua.ProtocolData) { s.Router.Deliver(l.Name, d) })
		if err == nil {
			a = ml
			h.State(m3ua.StateActive)
			defer h.State(m3ua.StateDown)
		}
	} else {
		a, err = m3ua.Start(sctx, conn, l.cfg, h)
	}
	cancel()
	if err != nil {
		s.log.Warn("ss7: start", "link", l.Name, "err", err)
		conn.Close()
		return
	}
	s.attach(ctx, l, a)
}

// openSlot opens the DAHDI channel of a timeslot; the tests change it.
var openSlot = func(n int, log *slog.Logger) (mtp2.Transport, error) { return dahdi.OpenD(n, log) }

// slotProving is the MTP2 proving period; 0 for the default. The tests
// change it.
var slotProving time.Duration

// runSlot runs an MTP2 link on a DAHDI timeslot, again after each end.
func (s *Service) runSlot(ctx context.Context, l *link) {
	for ctx.Err() == nil {
		t, err := openSlot(l.Channel, l.cfg.Log)
		if err != nil {
			s.log.Warn("ss7: timeslot", "link", l.Name, "err", err)
			sleep(ctx, retry)
			continue
		}
		ml, err := mtp2.Start(ctx, t, mtp2.Config{Format: s.Format, Proving: slotProving, Log: l.cfg.Log},
			func(d m3ua.ProtocolData) { s.Router.Deliver(l.Name, d) })
		if err != nil {
			s.log.Warn("ss7: alignment", "link", l.Name, "err", err)
			t.Close()
			sleep(ctx, time.Second)
			continue
		}
		s.setState(l.Name, m3ua.StateActive)
		s.attach(ctx, l, ml)
		s.setState(l.Name, m3ua.StateDown)
	}
}

// setState records the state of a link.
func (s *Service) setState(name string, st m3ua.State) {
	s.mu.Lock()
	s.state[name] = st
	s.mu.Unlock()
	s.log.Info("ss7: link", "link", name, "state", st.String())
}

// attach adds a running link to the router until it ends.
func (s *Service) attach(ctx context.Context, l *link, a assoc) {
	s.mu.Lock()
	if old := s.conns[l.Name]; old != nil {
		old.Close() // a new association replaces the old one
	}
	s.conns[l.Name] = a
	s.mu.Unlock()
	s.Router.AddLink(l.Name, a, l.dpcs...)
	select {
	case <-a.Done():
	case <-ctx.Done():
		a.Close()
	}
	s.mu.Lock()
	if s.conns[l.Name] == a {
		delete(s.conns, l.Name)
		s.Router.RemoveLink(l.Name)
	}
	s.mu.Unlock()
}

// States returns the ASP state of each link.
func (s *Service) States() map[string]m3ua.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]m3ua.State, len(s.links))
	for _, l := range s.links {
		out[l.Name] = s.state[l.Name]
	}
	return out
}

// Close stops the links.
func (s *Service) Close() error {
	s.cancel()
	s.wg.Wait()
	return nil
}

// sleep waits for d or the end of ctx.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}
