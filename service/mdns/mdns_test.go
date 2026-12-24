package mdns

import (
	"io"
	"log/slog"
	"net/netip"
	"slices"
	"testing"

	"github.com/miekg/dns"
)

func testResponder() *Responder {
	r := New(Config{Host: "Front Desk.lan"}, []Service{{Type: "_sip._udp", Port: 5060}, {Type: "_https._tcp", Port: 443, TXT: []string{"path=/"}}},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.addrs = func() []netip.Addr {
		return []netip.Addr{netip.MustParseAddr("192.168.1.10"), netip.MustParseAddr("fd00::10")}
	}
	return r
}

// ask returns the answer to one question as "type name data" lines.
func ask(r *Responder, name string, t uint16) (answers, extra []string) {
	q := new(dns.Msg)
	q.SetQuestion(name, t)
	m := r.answer(q)
	if m == nil {
		return nil, nil
	}
	str := func(rrs []dns.RR) []string {
		var out []string
		for _, rr := range rrs {
			out = append(out, dns.TypeToString[rr.Header().Rrtype]+" "+rr.Header().Name+" "+rr.String()[len(rr.Header().String()):])
		}
		return out
	}
	return str(m.Answer), str(m.Extra)
}

func TestNames(t *testing.T) {
	r := testResponder()
	if r.Host() != "front-desk.local." {
		t.Errorf("host %q", r.Host())
	}
	if New(Config{Instance: "PBX 2.0"}, nil, nil).instanceName(Service{Type: "_sip._udp"}) != `PBX 2\.0._sip._udp.local.` {
		t.Error("the dot in the instance is not escaped")
	}
}

func TestAnswer(t *testing.T) {
	r := testResponder()
	ans, extra := ask(r, "_sip._udp.local.", dns.TypePTR)
	if !slices.Equal(ans, []string{"PTR _sip._udp.local. D-PBX._sip._udp.local."}) {
		t.Errorf("PTR answer %q", ans)
	}
	if !slices.Contains(extra, "SRV D-PBX._sip._udp.local. 0 0 5060 front-desk.local.") || !slices.Contains(extra, "A front-desk.local. 192.168.1.10") {
		t.Errorf("PTR extra %q", extra)
	}
	if ans, _ := ask(r, "front-desk.local.", dns.TypeA); !slices.Equal(ans, []string{"A front-desk.local. 192.168.1.10"}) {
		t.Errorf("A %q", ans)
	}
	if ans, _ := ask(r, "front-desk.local.", dns.TypeAAAA); !slices.Equal(ans, []string{"AAAA front-desk.local. fd00::10"}) {
		t.Errorf("AAAA %q", ans)
	}
	if ans, _ := ask(r, browse, dns.TypePTR); len(ans) != 2 {
		t.Errorf("browse %q", ans)
	}
	if ans, _ := ask(r, "D-PBX._https._tcp.local.", dns.TypeTXT); !slices.Equal(ans, []string{`TXT D-PBX._https._tcp.local. "path=/"`}) {
		t.Errorf("TXT %q", ans)
	}
	if ans, _ := ask(r, "D-PBX._sip._udp.local.", dns.TypeTXT); !slices.Equal(ans, []string{`TXT D-PBX._sip._udp.local. ""`}) {
		t.Errorf("empty TXT %q", ans)
	}
	if ans, _ := ask(r, "other.local.", dns.TypeA); ans != nil {
		t.Errorf("a different name: %q", ans)
	}
	m := r.announce()
	if len(m.Answer) != 10 {
		t.Errorf("the announcement has %d records, want 10", len(m.Answer))
	}
	if _, err := m.Pack(); err != nil {
		t.Error(err)
	}
}
