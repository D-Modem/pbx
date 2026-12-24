// Package portmap asks the internet router to forward ports to D-PBX,
// so that calls from outside reach it behind NAT. It speaks PCP
// (RFC 6887), NAT-PMP (RFC 6886) and UPnP IGD (WANIPConnection), and
// renews the mappings before they end.
package portmap

import (
	"bufio"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/service/publicip"
)

// Config is the "port_forward" object of the configuration file.
type Config struct {
	// Method is "auto" (the default: PCP, then NAT-PMP, then UPnP),
	// "pcp", "natpmp" or "upnp".
	Method string `json:"method"`
	// Ports are the ports to forward: "udp:5060", "tcp:5061" or a
	// range "udp:10000-10019". Default: the SIP port.
	Ports []string `json:"ports"`
	// Lifetime is the seconds that a mapping lasts; default 3600. The
	// Mapper renews each mapping at half of its lifetime.
	Lifetime int `json:"lifetime"`
	// Gateway is the IP address of the router; default: the default
	// gateway of the system.
	Gateway string `json:"gateway"`
}

// maxPorts is the largest number of ports to forward. Routers keep a
// short table of mappings.
const maxPorts = 64

// Mapping is one port to forward.
type Mapping struct {
	Proto    string // "udp" or "tcp"
	Internal uint16 // the port of D-PBX
	External uint16 // the port to ask for on the router; 0: the same as Internal
}

func (m Mapping) String() string { return fmt.Sprintf("%s:%d", m.Proto, m.Internal) }

// Granted is what the router gave for a mapping.
type Granted struct {
	External uint16        // the external port
	Lifetime time.Duration // 0: until removed
}

// method is one protocol to the router.
type method interface {
	name() string
	external(ctx context.Context) (netip.Addr, error)
	add(ctx context.Context, m Mapping, life time.Duration) (Granted, error)
	remove(ctx context.Context, m Mapping) error
}

// ParsePorts reads the Ports of a Config.
func ParsePorts(specs []string) ([]Mapping, error) {
	var out []Mapping
	for _, s := range specs {
		proto, rng, ok := strings.Cut(strings.ToLower(s), ":")
		if !ok || (proto != "udp" && proto != "tcp") {
			return nil, fmt.Errorf("port_forward: %q is not udp:port or tcp:port", s)
		}
		lo, hi, isRange := strings.Cut(rng, "-")
		first, err := strconv.ParseUint(lo, 10, 16)
		last := first
		if err == nil && isRange {
			last, err = strconv.ParseUint(hi, 10, 16)
		}
		if err != nil || first == 0 || last < first {
			return nil, fmt.Errorf("port_forward: %q: bad port", s)
		}
		for p := first; p <= last; p++ {
			out = append(out, Mapping{Proto: proto, Internal: uint16(p)})
			if len(out) > maxPorts {
				return nil, fmt.Errorf("port_forward: more than %d ports", maxPorts)
			}
		}
	}
	return out, nil
}

// Mapper keeps the mappings on the router.
type Mapper struct {
	cfg   Config
	ports []Mapping
	life  time.Duration
	log   *slog.Logger
	gw    netip.Addr // not valid: the default gateway

	mu      sync.Mutex
	method  method
	granted map[Mapping]Granted
	ext     netip.Addr
}

// New checks the configuration.
//
//   - defPorts: the ports when Config.Ports is empty.
func New(cfg Config, defPorts []string, log *slog.Logger) (*Mapper, error) {
	switch cfg.Method {
	case "", "auto", "pcp", "natpmp", "upnp":
	default:
		return nil, fmt.Errorf("port_forward: method %q is not auto, pcp, natpmp or upnp", cfg.Method)
	}
	specs := cfg.Ports
	if len(specs) == 0 {
		specs = defPorts
	}
	ports, err := ParsePorts(specs)
	if err != nil {
		return nil, err
	}
	if len(ports) == 0 {
		return nil, errors.New("port_forward: no ports")
	}
	if cfg.Lifetime < 0 {
		return nil, errors.New("port_forward: lifetime is negative")
	}
	m := &Mapper{cfg: cfg, ports: ports, log: log, granted: map[Mapping]Granted{},
		life: time.Duration(cmp.Or(cfg.Lifetime, 3600)) * time.Second}
	if cfg.Gateway != "" {
		if m.gw, err = netip.ParseAddr(cfg.Gateway); err != nil {
			return nil, fmt.Errorf("port_forward: gateway: %w", err)
		}
	}
	return m, nil
}

// routeFile is the routing table of Linux. Tests replace it.
var routeFile = "/proc/net/route"

// defaultGateway reads the IPv4 default gateway from the routing table.
func defaultGateway() (netip.Addr, error) {
	f, err := os.Open(routeFile)
	if err != nil {
		return netip.Addr{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// Iface Destination Gateway Flags ...; the numbers are in hex,
		// in the byte order of the machine (little-endian on x86 and ARM).
		fs := strings.Fields(sc.Text())
		if len(fs) < 3 || fs[1] != "00000000" {
			continue
		}
		b, err := hex.DecodeString(fs[2])
		if err != nil || len(b) != 4 {
			continue
		}
		var ip [4]byte
		binary.BigEndian.PutUint32(ip[:], binary.LittleEndian.Uint32(b))
		if a := netip.AddrFrom4(ip); !a.IsUnspecified() {
			return a, nil
		}
	}
	return netip.Addr{}, errors.New("portmap: no default gateway")
}

// gateway returns the address of the router.
func (m *Mapper) gateway() (netip.Addr, error) {
	if m.gw.IsValid() {
		return m.gw, nil
	}
	return defaultGateway()
}

// connect finds a method that the router answers, in the order of
// Config.Method.
func (m *Mapper) connect(ctx context.Context) (method, error) {
	order := []string{"pcp", "natpmp", "upnp"}
	if m.cfg.Method != "" && m.cfg.Method != "auto" {
		order = []string{m.cfg.Method}
	}
	var errs []error
	for _, name := range order {
		meth, err := m.open(ctx, name)
		if err == nil {
			// A test mapping of the first port tells if the router
			// takes requests.
			var g Granted
			if g, err = meth.add(ctx, m.ports[0], m.life); err == nil {
				m.store(m.ports[0], g)
				return meth, nil
			}
		}
		errs = append(errs, fmt.Errorf("%s: %w", name, err))
	}
	return nil, errors.Join(errs...)
}

// open makes the client of one method.
func (m *Mapper) open(ctx context.Context, name string) (method, error) {
	if name == "upnp" {
		return newUPnP(ctx, "D-PBX")
	}
	gw, err := m.gateway()
	if err != nil {
		return nil, err
	}
	ap := netip.AddrPortFrom(gw, natpmpPort)
	if name == "pcp" {
		return &pcp{gw: ap, nonces: map[Mapping][12]byte{}}, nil
	}
	return &natPMP{gw: ap}, nil
}

// store keeps what the router gave for a mapping.
func (m *Mapper) store(p Mapping, g Granted) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.granted[p] = g
}

// retryWait is the wait after a failure to find a router that answers.
const retryWait = 5 * time.Minute

// Run adds the mappings, renews them, and removes them when ctx ends.
func (m *Mapper) Run(ctx context.Context) {
	for {
		meth, err := m.connect(ctx)
		if err != nil {
			m.log.Warn("portmap: the router does not forward ports; forward them by hand", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(retryWait):
				continue
			}
		}
		m.mu.Lock()
		m.method = meth
		m.mu.Unlock()
		m.log.Info("portmap: the router forwards ports", "method", meth.name(), "ports", len(m.ports))
		if m.keep(ctx, meth) {
			return
		}
	}
}

// keep adds the mappings and renews them at half of the shortest
// lifetime. It returns true when ctx ended, after it removed the
// mappings, and false when the router stopped to answer.
func (m *Mapper) keep(ctx context.Context, meth method) bool {
	first := true
	for {
		renew := m.life / 2
		for i, p := range m.ports {
			if first && i == 0 {
				continue // connect mapped it
			}
			g, err := meth.add(ctx, p, m.life)
			if err != nil {
				if ctx.Err() != nil {
					break
				}
				m.log.Warn("portmap: mapping failed", "port", p, "method", meth.name(), "err", err)
				return false
			}
			m.store(p, g)
			if g.Lifetime > 0 {
				renew = min(renew, g.Lifetime/2)
			}
		}
		first = false
		if a, err := meth.external(ctx); err == nil {
			m.mu.Lock()
			m.ext = a
			m.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			m.removeAll(meth)
			return true
		case <-time.After(max(renew, 30*time.Second)):
		}
	}
}

// removeAll removes the mappings, with a new context, because the one of
// Run has ended.
func (m *Mapper) removeAll(meth method) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, p := range m.ports {
		if err := meth.remove(ctx, p); err != nil {
			m.log.Debug("portmap: remove", "port", p, "err", err)
		}
	}
}

// Status is the state of the Mapper, for the status pages.
type Status struct {
	Method   string             // the method that works; empty if none
	External netip.Addr         // the public address that the router gave
	Granted  map[string]Granted // by "udp:5060"
}

// Status returns the state of the Mapper.
func (m *Mapper) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{External: m.ext, Granted: map[string]Granted{}}
	if m.method != nil {
		st.Method = m.method.name()
	}
	for p, g := range m.granted {
		st.Granted[p.String()] = g
	}
	return st
}

// gatewaySource is a publicip source that asks the router for its
// public address with one method.
type gatewaySource struct {
	m    *Mapper
	name string

	mu   sync.Mutex
	meth method // made at the first lookup
}

// Lookup returns the public address that the router gives.
func (s *gatewaySource) Lookup(ctx context.Context, v6 bool) (netip.Addr, error) {
	if v6 {
		return netip.Addr{}, errors.New("portmap: IPv4 only")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meth == nil {
		meth, err := s.m.open(ctx, s.name)
		if err != nil {
			return netip.Addr{}, err
		}
		s.meth = meth
	}
	a, err := s.meth.external(ctx)
	if err != nil {
		s.meth = nil // find the router again at the next lookup
	}
	return a, err
}

func init() {
	// "upnp:" and "natpmp:" in "public_ip.sources" ask the router. The
	// text after ":" is the gateway address; empty: the default gateway.
	for _, name := range []string{"upnp", "natpmp"} {
		publicip.RegisterScheme(name, func(rest string) (publicip.Source, error) {
			m, err := New(Config{Method: name, Gateway: rest}, []string{"udp:5060"}, slog.Default())
			if err != nil {
				return nil, err
			}
			return &gatewaySource{m: m, name: name}, nil
		})
	}
}
