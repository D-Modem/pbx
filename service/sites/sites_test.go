package sites

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

var gsm20 = media.Format{Codec: media.CodecGSM, Rate: 8000, Ptime: 20 * time.Millisecond}

// TestCost checks the bandwidth of the usual formats against the
// numbers of Cisco CAC for Ethernet.
func TestCost(t *testing.T) {
	for _, c := range []struct {
		f    media.Format
		want int
	}{
		{media.G711u20, 87200},
		{media.Format{Codec: media.CodecPCMA, Rate: 8000, Ptime: 30 * time.Millisecond}, 79467},
		{gsm20, 36400},
		{media.Format{Codec: media.CodecPCMU}, 87200}, // no packet time: 20 ms
	} {
		if got := Cost(c.f); got != c.want {
			t.Errorf("Cost(%v) = %d, want %d", c.f, got, c.want)
		}
	}
}

// TestSite checks the site of a phone: a listed user first, then the
// longest subnet.
func TestSite(t *testing.T) {
	s, err := New(map[string]Config{
		"north": {Subnets: []string{"10.2.0.0/16"}, Users: []string{"301"}},
		"lab":   {Subnets: []string{"10.2.9.0/24"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		user, addr, want string
	}{
		{"", "10.2.1.5", "north"},
		{"", "10.2.9.5", "lab"},
		{"", "::ffff:10.2.1.5", "north"},
		{"301", "192.0.2.1", "north"},
		{"", "192.0.2.1", ""},
	} {
		if got := s.Site(c.user, netip.MustParseAddr(c.addr)); got != c.want {
			t.Errorf("Site(%q, %s) = %q, want %q", c.user, c.addr, got, c.want)
		}
	}
	var none *Set
	if got := none.Site("301", netip.MustParseAddr("10.2.1.5")); got != "" {
		t.Errorf("nil set: %q", got)
	}
}

// TestNewErrors checks the configuration errors.
func TestNewErrors(t *testing.T) {
	for name, cfg := range map[string]map[string]Config{
		"no name":    {"": {}},
		"bad subnet": {"a": {Subnets: []string{"10.0.0.0/33"}}},
		"bad codec":  {"a": {Codecs: []string{"g729"}}},
		"negative":   {"a": {Kbps: -1}},
		"user twice": {"a": {Users: []string{"1"}}, "b": {Users: []string{"1"}}},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestAdmit checks the budget: two G.711 legs fit in 220 kbit/s, the
// third leg gets GSM, the fourth is refused. A release gives the
// bandwidth back.
func TestAdmit(t *testing.T) {
	s, err := New(map[string]Config{
		"north": {Kbps: 220, Codecs: []string{"GSM"}, OverLimit: "busy-message"},
		"south": {},
	})
	if err != nil {
		t.Fatal(err)
	}
	offer := []media.Format{media.G711u20, gsm20}
	var grants []func()
	for i, want := range []media.Codec{media.CodecPCMU, media.CodecPCMU, media.CodecGSM} {
		g, err := s.Admit("north", offer)
		if err != nil || g.Format.Codec != want {
			t.Fatalf("leg %d: %v %v, want %v", i+1, g.Format, err, want)
		}
		grants = append(grants, g.Release)
	}
	if _, err := s.Admit("north", offer); !errors.Is(err, ErrOverLimit) {
		t.Fatalf("leg 4: %v, want ErrOverLimit", err)
	}
	if got := s.OverLimit("north"); got != "busy-message" {
		t.Errorf("OverLimit: %q", got)
	}
	if u := s.Usage()[0]; u.Name != "north" || u.Legs != 3 || u.Kbps != 211 || u.Limit != 220 {
		t.Errorf("usage: %+v", u)
	}
	grants[0]()
	grants[0]() // a second release does nothing
	if g, err := s.Admit("north", offer); err != nil || g.Format.Codec != media.CodecPCMU {
		t.Fatalf("after a release: %v %v", g.Format, err)
	}
	if u := s.Usage()[0]; u.Legs != 3 {
		t.Errorf("legs after a release and a new leg: %d", u.Legs)
	}

	// No limit: the zero format, but the leg counts.
	g, err := s.Admit("south", offer)
	if err != nil || g.Format.Codec != media.CodecUnknown || g.Release == nil {
		t.Fatalf("no limit: %+v %v", g, err)
	}
	if u := s.Usage()[1]; u.Legs != 1 || u.Kbps != 88 {
		t.Errorf("south: %+v", u)
	}
	// The main site and an unknown site: no grant.
	for _, name := range []string{"", "west"} {
		if g, err := s.Admit(name, offer); err != nil || g.Release != nil {
			t.Errorf("site %q: %+v %v", name, g, err)
		}
	}
}

// BenchmarkSite measures the site lookup of a call, with 50 sites of
// two subnets each.
func BenchmarkSite(b *testing.B) {
	cfg := make(map[string]Config)
	for i := range 50 {
		cfg[string(rune('A'+i%26))+string(rune('a'+i/26))] = Config{Subnets: []string{
			netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i), 0, 0}), 16).String(),
			netip.PrefixFrom(netip.AddrFrom4([4]byte{172, 16, byte(i), 0}), 24).String(),
		}}
	}
	s, err := New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	addr := netip.MustParseAddr("10.49.3.4") // the last subnet of its length
	b.ReportAllocs()
	for b.Loop() {
		s.Site("", addr)
	}
}

// BenchmarkAdmit measures one admitted and released leg.
func BenchmarkAdmit(b *testing.B) {
	s, _ := New(map[string]Config{"north": {Kbps: 1000}})
	offer := []media.Format{media.G711u20}
	b.ReportAllocs()
	for b.Loop() {
		g, _ := s.Admit("north", offer)
		g.Release()
	}
}
