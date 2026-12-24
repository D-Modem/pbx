package sipdns

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/service/dnsprov"
)

// fakeZone keeps the records that it gets.
type fakeZone struct{ set map[string][]string }

func (f *fakeZone) SetRecords(_ context.Context, name, rtype string, values []string, ttl int) error {
	f.set[rtype+" "+name] = append(values, fmt.Sprint("ttl ", ttl))
	return nil
}

func (f *fakeZone) DeleteRecords(context.Context, string, string) error { return nil }

func TestRecords(t *testing.T) {
	d := Domain{Domain: "example.net", Host: "pbx.example.net.", Ports: map[string]int{"udp": 5060, "tls": 5061}}
	got := Records(d)
	want := []Record{
		{"example.net", "NAPTR", []string{`10 50 "s" "SIPS+D2T" "" _sips._tcp.example.net.`, `30 50 "s" "SIP+D2U" "" _sip._udp.example.net.`}},
		{"_sips._tcp.example.net", "SRV", []string{"10 50 5061 pbx.example.net."}},
		{"_sip._udp.example.net", "SRV", []string{"10 50 5060 pbx.example.net."}},
	}
	if !slices.EqualFunc(got, want, func(a, b Record) bool {
		return a.Name == b.Name && a.Type == b.Type && slices.Equal(a.Values, b.Values)
	}) {
		t.Errorf("records\n%v\nwant\n%v", got, want)
	}
	d.NoNAPTR = true
	if r := Records(d); len(r) != 2 || r[0].Type != "SRV" {
		t.Errorf("no_naptr: %v", r)
	}
}

func TestPublish(t *testing.T) {
	zone := &fakeZone{set: map[string][]string{}}
	provs := dnsprov.Set{"z": zone, "ddns-only": struct{}{}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	p, err := New([]Domain{{Domain: "example.net", Host: "pbx.example.net", Provider: "z"}}, provs, 5070, log)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := zone.set["SRV _sip._udp.example.net"]; !slices.Equal(got, []string{"10 50 5070 pbx.example.net.", "ttl 300"}) {
		t.Errorf("SRV %v", got)
	}
	if _, ok := zone.set["NAPTR example.net"]; !ok {
		t.Error("no NAPTR records")
	}
	for _, bad := range []Domain{
		{Host: "h", Provider: "z"},
		{Domain: "d", Host: "h", Provider: "nope"},
		{Domain: "d", Host: "h", Provider: "ddns-only"},
		{Domain: "d", Host: "h", Provider: "z", Ports: map[string]int{"sctp": 5060}},
		{Domain: "d", Host: "h", Provider: "z", Ports: map[string]int{"udp": 0}},
	} {
		if _, err := New([]Domain{bad}, provs, 5060, log); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}
