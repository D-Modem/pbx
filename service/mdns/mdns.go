// Package mdns announces D-PBX on the local network with multicast DNS
// and DNS service discovery (RFC 6762 and RFC 6763). Phones, softphones
// and browsers on the same LAN find "D-PBX._sip._udp.local" and
// "dpbx.local" with no DNS server.
//
// The responder answers PTR, SRV, TXT, A and AAAA questions for its own
// names only. It does not ask questions and it does not check for
// name conflicts: give each D-PBX on a LAN its own host name.
package mdns

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// Config is the "mdns" object.
type Config struct {
	Enabled  bool   `json:"enabled"`
	Instance string `json:"instance"` // the name of the service; default "D-PBX"
	Host     string `json:"host"`     // the host label, without ".local"; default the host name of the machine
}

// Service is one service to announce.
type Service struct {
	Type string   // for example "_sip._udp"
	Port int      // the port
	TXT  []string // "key=value" items; empty gives one empty item
}

// The time to live of the records (RFC 6762, section 10).
const (
	hostTTL  = 120  // A, AAAA and SRV
	otherTTL = 4500 // PTR and TXT
)

// group is the IPv4 multicast group and port of mDNS.
var group = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

// browse is the name that lists the service types (RFC 6763, 9).
const browse = "_services._dns-sd._udp.local."

// Responder answers mDNS questions about D-PBX.
type Responder struct {
	instance string
	host     string // the full host name, for example "dpbx.local."
	services []Service
	addrs    func() []netip.Addr // the addresses of the host; tests replace it
	log      *slog.Logger
}

// label is what a host label can have.
var label = regexp.MustCompile(`[^a-z0-9-]+`)

// New makes a responder.
//
//   - cfg: the "mdns" object.
//   - services: the services to announce.
func New(cfg Config, services []Service, log *slog.Logger) *Responder {
	host := cfg.Host
	if host == "" {
		host, _ = os.Hostname()
	}
	host, _, _ = strings.Cut(host, ".") // the first label only
	host = strings.Trim(label.ReplaceAllString(strings.ToLower(host), "-"), "-")
	return &Responder{
		instance: cmp.Or(cfg.Instance, "D-PBX"),
		host:     cmp.Or(host, "dpbx") + ".local.",
		services: services,
		addrs:    localAddrs,
		log:      log,
	}
}

// Host returns the full host name, for example "dpbx.local.".
func (r *Responder) Host() string { return r.host }

// instanceName returns the name of the instance of a service, for
// example "D-PBX._sip._udp.local.". The instance label can have spaces
// and dots, which the wire format keeps (RFC 6763, 4.3).
func (r *Responder) instanceName(s Service) string {
	return escape(r.instance) + "." + s.Type + ".local."
}

// escape escapes the dots and backslashes of a label.
func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, ".", `\.`).Replace(s)
}

// Run listens for questions and answers them until ctx ends. It first
// announces all records two times, one second apart (RFC 6762, 8.3).
func (r *Responder) Run(ctx context.Context) error {
	conn, err := net.ListenMulticastUDP("udp4", nil, group)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); conn.Close() }()
	go func() {
		for i := 0; i < 2 && ctx.Err() == nil; i++ {
			if m := r.announce(); m != nil {
				r.send(conn, m, group)
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}()
	buf := make([]byte, 9000)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			continue
		}
		var q dns.Msg
		if q.Unpack(buf[:n]) != nil || q.Response {
			continue
		}
		res := r.answer(&q)
		if res == nil {
			continue
		}
		// A question from a port that is not 5353 is a simple
		// resolver: answer to it directly, with its id (RFC 6762, 6.7).
		to := group
		if from.Port != group.Port || unicast(&q) {
			to = from
			res.Id = q.Id
			res.Question = q.Question
		}
		r.send(conn, res, to)
	}
}

// unicast tells if all questions ask for a unicast answer (the QU bit).
func unicast(q *dns.Msg) bool {
	for _, x := range q.Question {
		if x.Qclass&0x8000 == 0 {
			return false
		}
	}
	return len(q.Question) > 0
}

// send packs and sends a message. An error goes to the log.
func (r *Responder) send(conn *net.UDPConn, m *dns.Msg, to *net.UDPAddr) {
	b, err := m.Pack()
	if err == nil {
		_, err = conn.WriteToUDP(b, to)
	}
	if err != nil {
		r.log.Debug("mdns: send", "to", to, "err", err)
	}
}

// announce returns a message with all records.
func (r *Responder) announce() *dns.Msg {
	m := response()
	for _, s := range r.services {
		m.Answer = append(m.Answer, r.ptr(browse, s.Type+".local.", otherTTL), r.ptr(s.Type+".local.", r.instanceName(s), otherTTL))
		m.Answer = append(m.Answer, r.srv(s), r.txt(s))
	}
	m.Answer = append(m.Answer, r.hostRecords(dns.TypeANY)...)
	return m
}

// answer returns the answer to a question, or nil if no question is
// about the names of the responder.
func (r *Responder) answer(q *dns.Msg) *dns.Msg {
	m := response()
	for _, x := range q.Question {
		name, t := strings.ToLower(x.Name), x.Qtype
		all := t == dns.TypeANY
		switch {
		case name == browse && (t == dns.TypePTR || all):
			for _, s := range r.services {
				m.Answer = append(m.Answer, r.ptr(browse, s.Type+".local.", otherTTL))
			}
		case name == r.host && (t == dns.TypeA || t == dns.TypeAAAA || all):
			m.Answer = append(m.Answer, r.hostRecords(t)...)
		}
		for _, s := range r.services {
			inst := r.instanceName(s)
			switch {
			case name == strings.ToLower(s.Type+".local.") && (t == dns.TypePTR || all):
				m.Answer = append(m.Answer, r.ptr(name, inst, otherTTL))
				m.Extra = append(m.Extra, r.srv(s), r.txt(s))
				m.Extra = append(m.Extra, r.hostRecords(dns.TypeANY)...)
			case name == strings.ToLower(inst):
				if t == dns.TypeSRV || all {
					m.Answer = append(m.Answer, r.srv(s))
					m.Extra = append(m.Extra, r.hostRecords(dns.TypeANY)...)
				}
				if t == dns.TypeTXT || all {
					m.Answer = append(m.Answer, r.txt(s))
				}
			}
		}
	}
	if len(m.Answer) == 0 {
		return nil
	}
	return m
}

// response returns an empty authoritative response.
func response() *dns.Msg {
	m := new(dns.Msg)
	m.Response, m.Authoritative = true, true
	return m
}

// hdr returns a record header. Records that only D-PBX has set the
// cache-flush bit (RFC 6762, 10.2). Shared PTR records do not.
func hdr(name string, t uint16, ttl uint32, unique bool) dns.RR_Header {
	class := uint16(dns.ClassINET)
	if unique {
		class |= 0x8000
	}
	return dns.RR_Header{Name: name, Rrtype: t, Class: class, Ttl: ttl}
}

func (r *Responder) ptr(name, target string, ttl uint32) dns.RR {
	return &dns.PTR{Hdr: hdr(name, dns.TypePTR, ttl, false), Ptr: target}
}

func (r *Responder) srv(s Service) dns.RR {
	return &dns.SRV{Hdr: hdr(r.instanceName(s), dns.TypeSRV, hostTTL, true), Port: uint16(s.Port), Target: r.host}
}

func (r *Responder) txt(s Service) dns.RR {
	items := s.TXT
	if len(items) == 0 {
		items = []string{""} // a TXT record has at least one item (RFC 6763, 6.1)
	}
	return &dns.TXT{Hdr: hdr(r.instanceName(s), dns.TypeTXT, otherTTL, true), Txt: items}
}

// hostRecords returns the A and AAAA records of the host.
//
//   - t: TypeA, TypeAAAA, or TypeANY for both.
func (r *Responder) hostRecords(t uint16) []dns.RR {
	var out []dns.RR
	for _, a := range r.addrs() {
		switch {
		case a.Is4() && t != dns.TypeAAAA:
			out = append(out, &dns.A{Hdr: hdr(r.host, dns.TypeA, hostTTL, true), A: a.AsSlice()})
		case a.Is6() && t != dns.TypeA:
			out = append(out, &dns.AAAA{Hdr: hdr(r.host, dns.TypeAAAA, hostTTL, true), AAAA: a.AsSlice()})
		}
	}
	return out
}

// localAddrs returns the addresses of the interfaces that are up and
// can multicast, with no loopback and no IPv6 link-local addresses.
func localAddrs() []netip.Addr {
	ifs, _ := net.Interfaces()
	var out []netip.Addr
	for _, ifi := range ifs {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if ip, ok := netip.AddrFromSlice(n.IP); ok && !ip.Unmap().IsLinkLocalUnicast() {
					out = append(out, ip.Unmap())
				}
			}
		}
	}
	return out
}
