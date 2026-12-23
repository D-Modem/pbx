package lcr

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// testPlan makes a plan of three trunks: one with a CSV file.
func testPlan(t testing.TB) *Plan {
	t.Helper()
	file := filepath.Join(t.TempDir(), "cheap.csv")
	csv := "prefix,rate,name\n1,0.004,USA\n1876,0.15,Jamaica\n# comment\n\n44,0.02,UK\n"
	if err := os.WriteFile(file, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := New(Config{MaxRate: 0.5, Trunks: []Trunk{
		{Name: "telnyx", Rates: []Rate{{"1", 0.005}, {"1876", 0.12}, {"", 0.9}}, Minimum: 6, Increment: 6},
		{Name: "cheap", File: file, Target: "sip:+{number}@cheap"},
		{Name: "backup", Rates: []Rate{{"1", 0.004}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestChoose checks the order of the trunks, the longest prefix, the
// limit, and the targets.
func TestChoose(t *testing.T) {
	p := testPlan(t)
	got, err := p.Choose("+15551234567")
	if err != nil {
		t.Fatal(err)
	}
	// cheap and backup have the same rate: cheap is first in the
	// configuration.
	want := []string{"cheap", "backup", "telnyx"}
	if len(got) != 3 || got[0].Trunk != want[0] || got[1].Trunk != want[1] || got[2].Trunk != want[2] {
		t.Fatalf("order %+v", got)
	}
	if got[0].Target != "sip:++15551234567@cheap" || got[2].Target != "sip:+15551234567@telnyx" || got[2].Tariff != (module.Tariff{Rate: 5000, Minimum: 6, Increment: 6}) {
		t.Errorf("choices %+v", got)
	}
	// Jamaica: the longer prefix of telnyx and cheap; backup has only
	// "1", which matches too.
	if got, _ := p.Choose("18765551234"); got[0].Trunk != "backup" || got[1].Tariff.Rate != 120000 || got[2].Tariff.Rate != 150000 {
		t.Errorf("1876: %+v", got)
	}
	// The default rate of telnyx is over max_rate.
	if _, err := p.Choose("33123456789"); err != ErrNoRoute {
		t.Errorf("France: %v", err)
	}
	for _, bad := range []string{"", "+", "12a4", "*72"} {
		if _, err := p.Choose(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// TestNewErrors checks the configuration errors.
func TestNewErrors(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no name":   {Trunks: []Trunk{{}}},
		"twice":     {Trunks: []Trunk{{Name: "a"}, {Name: "a"}}},
		"target":    {Trunks: []Trunk{{Name: "a", Target: "sip:1@a"}}},
		"prefix":    {Trunks: []Trunk{{Name: "a", Rates: []Rate{{"1x", 1}}}}},
		"negative":  {Trunks: []Trunk{{Name: "a", Rates: []Rate{{"1", -1}}}}},
		"no file":   {Trunks: []Trunk{{Name: "a", File: "/nonexistent/rates.csv"}}},
		"increment": {Trunks: []Trunk{{Name: "a", Increment: -1}}},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestCost checks the billing of module.Tariff.
func TestCost(t *testing.T) {
	for _, tc := range []struct {
		tariff module.Tariff
		talk   time.Duration
		want   int64 // 1/1000 of the currency
	}{
		{module.Tariff{Rate: 60000}, 0, 0},                                        // not answered
		{module.Tariff{Rate: 60000}, 10 * time.Second, 10},                        // 0.06 a minute, 10 s
		{module.Tariff{Rate: 60000}, 10*time.Second + time.Millisecond, 11},       // part of a second
		{module.Tariff{Rate: 60000, Minimum: 60, Increment: 60}, time.Second, 60}, // 60/60
		{module.Tariff{Rate: 60000, Minimum: 60, Increment: 60}, 61 * time.Second, 120},
		{module.Tariff{Rate: 60000, Minimum: 6, Increment: 6}, 7 * time.Second, 12}, // 6/6
		{module.Tariff{Rate: 4000}, time.Second, 1},                                 // rounded up
	} {
		if got := tc.tariff.Cost(tc.talk); got != tc.want {
			t.Errorf("%+v for %v: %d, want %d", tc.tariff, tc.talk, got, tc.want)
		}
	}
}

// BenchmarkChoose measures the choice for one call with 5 trunks of
// 50,000 prefixes each, as a full international rate deck.
func BenchmarkChoose(b *testing.B) {
	var cfg Config
	for t := range 5 {
		tr := Trunk{Name: "t" + strconv.Itoa(t)}
		for i := range 50000 {
			tr.Rates = append(tr.Rates, Rate{Prefix: strconv.Itoa(1000 + i*7), Rate: float64(t+1) / 1000})
		}
		cfg.Trunks = append(cfg.Trunks, tr)
	}
	p, err := New(cfg)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		p.Choose("+4420794600000")
	}
}
