package dnsprov

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

var (
	v4 = netip.MustParseAddr("198.51.100.7")
	v6 = netip.MustParseAddr("2001:db8::7")
)

// open makes a provider from a JSON object.
func open(t *testing.T, js string) Provider {
	t.Helper()
	p, err := Open(json.RawMessage(js))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDynDNS(t *testing.T) {
	var answer string
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		fmt.Fprint(w, answer)
	}))
	defer srv.Close()
	p := open(t, `{"type": "noip", "url": "`+srv.URL+`/nic/update", "user": "u", "password": "p"}`)

	answer = "good 198.51.100.7"
	if err := UpdateAddress(context.Background(), p, "pbx.example.net.", v4, v6, 60); err != nil {
		t.Fatal(err)
	}
	user, pass, _ := got.BasicAuth()
	q := got.URL.Query()
	if user != "u" || pass != "p" || q.Get("hostname") != "pbx.example.net" || q.Get("myip") != v4.String() ||
		q.Get("myipv6") != v6.String() || got.UserAgent() == "" {
		t.Errorf("request %v %s:%s", got.URL, user, pass)
	}
	answer = "nochg 198.51.100.7"
	if err := UpdateAddress(context.Background(), p, "pbx.example.net", v4, netip.Addr{}, 60); err != nil {
		t.Error(err)
	}
	answer = "badauth"
	if err := UpdateAddress(context.Background(), p, "pbx.example.net", v4, netip.Addr{}, 60); !errors.Is(err, ErrPermanent) {
		t.Errorf("badauth: %v, want a permanent error", err)
	}
	answer = "911"
	if err := UpdateAddress(context.Background(), p, "pbx.example.net", v4, netip.Addr{}, 60); err == nil || errors.Is(err, ErrPermanent) {
		t.Errorf("911: %v, want a temporary error", err)
	}
	if _, err := Open(json.RawMessage(`{"type": "dyndns2", "user": "u"}`)); err == nil {
		t.Error("dyndns2 with no url: no error")
	}
	if _, err := Open(json.RawMessage(`{"type": "noip", "user": "u", "pasword": "typo"}`)); err == nil {
		t.Error("an unknown key: no error")
	}
}

func TestDuckDNS(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.RawQuery)
		fmt.Fprint(w, "OK")
	}))
	defer srv.Close()
	p := open(t, `{"type": "duckdns", "token": "tok", "url": "`+srv.URL+`"}`)
	if err := UpdateAddress(context.Background(), p, "mypbx.duckdns.org", v4, netip.Addr{}, 60); err != nil {
		t.Fatal(err)
	}
	z := p.(Zone)
	if err := z.SetRecords(context.Background(), "_acme-challenge.mypbx.duckdns.org", "TXT", []string{"abc"}, 60); err != nil {
		t.Fatal(err)
	}
	if err := z.DeleteRecords(context.Background(), "_acme-challenge.mypbx.duckdns.org", "TXT"); err != nil {
		t.Fatal(err)
	}
	want := []string{"domains=mypbx&ip=198.51.100.7&token=tok", "domains=mypbx&token=tok&txt=abc", "clear=true&domains=mypbx&token=tok&txt="}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("requests\n%v\nwant\n%v", got, want)
	}
	if err := UpdateAddress(context.Background(), p, "pbx.example.net", v4, netip.Addr{}, 60); !errors.Is(err, ErrPermanent) {
		t.Errorf("a name outside duckdns.org: %v", err)
	}
}

// fakeCloudflare is the part of the Cloudflare API that the provider
// uses, with one zone "example.net".
type fakeCloudflare struct {
	mu   sync.Mutex
	recs map[string]cfRecord
	next int
}

func (f *fakeCloudflare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	reply := func(result any) {
		json.NewEncoder(w).Encode(map[string]any{"success": true, "errors": []any{}, "result": result})
	}
	path := strings.TrimPrefix(r.URL.Path, "/client/v4")
	switch {
	case path == "/zones":
		if r.URL.Query().Get("name") == "example.net" {
			reply([]map[string]string{{"id": "z1"}})
		} else {
			reply([]any{})
		}
	case path == "/zones/z1/dns_records" && r.Method == http.MethodGet:
		out := []cfRecord{}
		for _, rec := range f.recs {
			if rec.Type == r.URL.Query().Get("type") && rec.Name == r.URL.Query().Get("name") {
				out = append(out, rec)
			}
		}
		reply(out)
	case path == "/zones/z1/dns_records" && r.Method == http.MethodPost:
		var rec cfRecord
		json.NewDecoder(r.Body).Decode(&rec)
		f.next++
		rec.ID = fmt.Sprint("r", f.next)
		f.recs[rec.ID] = rec
		reply(rec)
	case strings.HasPrefix(path, "/zones/z1/dns_records/"):
		id := strings.TrimPrefix(path, "/zones/z1/dns_records/")
		if r.Method == http.MethodDelete {
			delete(f.recs, id)
			reply(map[string]string{"id": id})
			return
		}
		var rec cfRecord
		json.NewDecoder(r.Body).Decode(&rec)
		rec.ID = id
		f.recs[id] = rec
		reply(rec)
	default:
		http.NotFound(w, r)
	}
}

// find returns the records of a name and type.
func (f *fakeCloudflare) find(name, rtype string) []cfRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []cfRecord
	for _, r := range f.recs {
		if r.Name == name && r.Type == rtype {
			out = append(out, r)
		}
	}
	return out
}

func TestCloudflare(t *testing.T) {
	fake := &fakeCloudflare{recs: map[string]cfRecord{}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	p := open(t, `{"type": "cloudflare", "token": "tok", "url": "`+srv.URL+`/client/v4"}`)
	ctx := context.Background()

	if err := UpdateAddress(ctx, p, "pbx.example.net", v4, v6, 60); err != nil {
		t.Fatal(err)
	}
	// A second update changes the record in place.
	if err := UpdateAddress(ctx, p, "pbx.example.net", netip.MustParseAddr("198.51.100.8"), netip.Addr{}, 60); err != nil {
		t.Fatal(err)
	}
	a := fake.find("pbx.example.net", "A")
	if len(a) != 1 || a[0].Content != "198.51.100.8" || a[0].Proxied == nil || *a[0].Proxied || a[0].TTL != 60 {
		t.Errorf("A records %+v", a)
	}
	if aaaa := fake.find("pbx.example.net", "AAAA"); len(aaaa) != 1 || aaaa[0].Content != v6.String() {
		t.Errorf("AAAA records %+v", aaaa)
	}

	z := p.(Zone)
	srv2 := []string{"10 60 5060 pbx.example.net.", "20 60 5060 backup.example.net."}
	if err := z.SetRecords(ctx, "_sip._udp.example.net", "SRV", srv2, 300); err != nil {
		t.Fatal(err)
	}
	if s := fake.find("_sip._udp.example.net", "SRV"); len(s) != 2 || s[0].Data["port"] != float64(5060) {
		t.Errorf("SRV records %+v", s)
	}
	if err := z.SetRecords(ctx, "_sip._udp.example.net", "SRV", srv2[:1], 300); err != nil {
		t.Fatal(err)
	}
	if s := fake.find("_sip._udp.example.net", "SRV"); len(s) != 1 {
		t.Errorf("after one value: %d SRV records", len(s))
	}
	if err := z.DeleteRecords(ctx, "_sip._udp.example.net", "SRV"); err != nil || len(fake.find("_sip._udp.example.net", "SRV")) != 0 {
		t.Errorf("delete: %v", err)
	}
	if err := z.SetRecords(ctx, "pbx.other.org", "A", []string{"198.51.100.9"}, 60); !errors.Is(err, ErrPermanent) {
		t.Errorf("a name in no zone: %v", err)
	}
	bad := open(t, `{"type": "cloudflare", "token": "wrong", "url": "`+srv.URL+`/client/v4"}`)
	if err := UpdateAddress(ctx, bad, "pbx.example.net", v4, netip.Addr{}, 60); !errors.Is(err, ErrPermanent) {
		t.Errorf("a bad token: %v", err)
	}
}

// updateServer is a name server that takes signed updates. It keeps
// the records of the last update.
func updateServer(t *testing.T, key, secret string) (string, func() []dns.RR) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var last []dns.RR
	srv := &dns.Server{PacketConn: pc, TsigSecret: map[string]string{key: secret},
		MsgAcceptFunc: func(dns.Header) dns.MsgAcceptAction { return dns.MsgAccept }, // updates too
		Handler: dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
			m := new(dns.Msg)
			m.SetReply(r)
			if r.IsTsig() == nil || w.TsigStatus() != nil {
				m.Rcode = dns.RcodeRefused
			} else {
				mu.Lock()
				last = r.Ns
				mu.Unlock()
				m.SetTsig(key, dns.HmacSHA256, 300, time.Now().Unix())
			}
			w.WriteMsg(m)
		})}
	go srv.ActivateAndServe()
	t.Cleanup(func() { srv.Shutdown() })
	return pc.LocalAddr().String(), func() []dns.RR {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

func TestRFC2136(t *testing.T) {
	const secret = "c2VjcmV0c2VjcmV0c2VjcmV0c2VjcmV0" // base64
	addr, last := updateServer(t, "pbx-key.", secret)
	p := open(t, `{"type": "rfc2136", "server": "`+addr+`", "zone": "example.net", "key_name": "pbx-key", "secret": "`+secret+`"}`)
	if err := UpdateAddress(context.Background(), p, "pbx.example.net", v4, netip.Addr{}, 60); err != nil {
		t.Fatal(err)
	}
	rrs := last()
	// The update removes the old A records and adds the new one.
	if len(rrs) != 2 || rrs[0].Header().Class != dns.ClassANY || rrs[1].(*dns.A).A.String() != v4.String() || rrs[1].Header().Ttl != 60 {
		t.Errorf("update %v", rrs)
	}
	if err := p.(Zone).SetRecords(context.Background(), "_sip._udp.example.net", "SRV", []string{"10 60 5060 pbx.example.net."}, 300); err != nil {
		t.Fatal(err)
	}
	if rrs := last(); len(rrs) != 2 || rrs[1].(*dns.SRV).Port != 5060 {
		t.Errorf("SRV update %v", rrs)
	}
	wrong := open(t, `{"type": "rfc2136", "server": "`+addr+`", "zone": "example.net", "key_name": "pbx-key", "secret": "d3Jvbmc="}`)
	if err := UpdateAddress(context.Background(), wrong, "pbx.example.net", v4, netip.Addr{}, 60); err == nil {
		t.Error("a wrong key: no error")
	}
	if err := UpdateAddress(context.Background(), p, "pbx.other.org", v4, netip.Addr{}, 60); !errors.Is(err, ErrPermanent) {
		t.Errorf("a name outside the zone: %v", err)
	}
}
