package dnsclient

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// serve starts a name server on 127.0.0.1 with the records rrs. It
// returns its address.
func serve(t *testing.T, rrs ...string) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := dns.NewServeMux()
	mux.HandleFunc(".", func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		for _, s := range rrs {
			rr, err := dns.NewRR(s)
			if err != nil {
				t.Error(err)
				continue
			}
			if rr.Header().Name == r.Question[0].Name && rr.Header().Rrtype == r.Question[0].Qtype {
				m.Answer = append(m.Answer, rr)
			}
		}
		if len(m.Answer) == 0 {
			m.Rcode = dns.RcodeNameError
		}
		w.WriteMsg(m)
	})
	srv := &dns.Server{PacketConn: pc, Handler: mux}
	go srv.ActivateAndServe()
	t.Cleanup(func() { srv.Shutdown() })
	return pc.LocalAddr().String()
}

func TestLookupNAPTR(t *testing.T) {
	addr := serve(t,
		`example.net. 60 IN NAPTR 20 10 "s" "SIP+D2U" "" _sip._udp.example.net.`,
		`example.net. 60 IN NAPTR 10 50 "s" "SIPS+D2T" "" _sips._tcp.example.net.`,
		`example.net. 60 IN NAPTR 10 20 "s" "SIP+D2T" "" _sip._tcp.example.net.`,
	)
	c := &Client{Servers: []string{"127.0.0.1:1", addr}} // the first server does not answer
	c.Timeout = 200 * time.Millisecond
	got, err := c.LookupNAPTR(context.Background(), "example.net")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"SIP+D2T", "SIPS+D2T", "SIP+D2U"} // by order, then by preference
	if len(got) != 3 {
		t.Fatalf("got %v", got)
	}
	for i, w := range want {
		if got[i].Service != w {
			t.Errorf("record %d: %s, want %s", i, got[i].Service, w)
		}
	}
	if got[0].Replacement != "_sip._tcp.example.net" {
		t.Errorf("replacement %q", got[0].Replacement)
	}
	if _, err := c.LookupNAPTR(context.Background(), "none.example.net"); err != ErrNotFound {
		t.Errorf("missing name: %v, want ErrNotFound", err)
	}
}
