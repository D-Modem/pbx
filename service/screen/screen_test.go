package screen

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/service/guard"
)

// TestNormalize checks the E.164 form of caller IDs.
func TestNormalize(t *testing.T) {
	for _, c := range []struct{ in, country, want string }{
		{"+1 (555) 123-4567", "1", "+15551234567"},
		{"5551234567", "1", "+15551234567"},
		{"15551234567", "1", "+15551234567"},
		{"anonymous", "1", ""},
		{"201", "1", "201"},
		{"02071234567", "44", "+442071234567"},
		{"0044207", "44", "+44207"},
	} {
		if got := normalize(c.in, c.country); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
}

// TestDecide checks the order of the rules.
func TestDecide(t *testing.T) {
	s, err := New(Config{
		Block: []string{"+1900*", "5550001111"}, Allow: []string{"+15550002222", "+1900555*"},
		Anonymous: "block", MinAttest: "B", Context: "screening",
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, c := range []struct {
		user, attest string
		want         core.Verdict
	}{
		{"+19001234567", "A", core.Verdict{Block: true, Reason: "block list"}},
		{"19005551234", "", core.Verdict{Reason: "allow list"}},
		{"(555) 000-1111", "A", core.Verdict{Block: true, Reason: "block list"}},
		{"+15550002222", "failed", core.Verdict{Reason: "allow list"}},
		{"", "", core.Verdict{Block: true, Reason: "no caller ID"}},
		{"+15553334444", "failed", core.Verdict{Context: "screening", Reason: "STIR/SHAKEN check failed"}},
		{"+15553334444", "C", core.Verdict{Context: "screening", Reason: "STIR/SHAKEN level C"}},
		{"+15553334444", "", core.Verdict{Context: "screening", Reason: "STIR/SHAKEN level none"}},
		{"+15553334444", "B", core.Verdict{}},
		{"+15553334444", "A", core.Verdict{}},
	} {
		got := s.Screen(ctx, guard.Caller{User: c.user, Trunk: "telnyx", Attest: c.attest})
		if got != c.want {
			t.Errorf("%q %q: %+v, want %+v", c.user, c.attest, got, c.want)
		}
	}
	// A trunk that is not in Trunks is not screened.
	s.SetConfig(Config{Trunks: []string{"other"}, Block: []string{"+1900*"}})
	if v := s.Screen(ctx, guard.Caller{User: "+19001234567", Trunk: "telnyx"}); v.Block {
		t.Error("a trunk that is not in trunks is screened")
	}
}

// TestConfigErrors checks the errors of the configuration.
func TestConfigErrors(t *testing.T) {
	for _, cfg := range []Config{
		{Anonymous: "drop"}, {Failed: "x"}, {MinAttest: "D"}, {Block: []string{"*"}},
		{Block: []string{"12"}}, {Country: "+1"}, {CNAM: &CNAMConfig{URL: "ftp://x/{number}"}},
		{CNAM: &CNAMConfig{URL: "https://x/"}},
	} {
		if _, err := New(cfg, nil); err == nil {
			t.Errorf("%+v is accepted", cfg)
		}
	}
}

// TestCNAM checks the lookup, the cache, JSON answers and failures.
func TestCNAM(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/+15551234567":
			fmt.Fprint(w, "  ACME \"Widgets\" <Inc>\n")
		case "/+15559990000":
			fmt.Fprint(w, `{"name":"JSON NAME","number":"+15559990000"}`)
		case "/+15558887777":
			http.Error(w, "down", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s, err := New(Config{CNAM: &CNAMConfig{URL: srv.URL + "/{number}"}}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	name := func(user, have string) string {
		return s.Screen(ctx, guard.Caller{User: user, Name: have, Trunk: "t"}).Name
	}
	if n := name("5551234567", ""); n != "ACME Widgets Inc" {
		t.Errorf("name %q", n)
	}
	name("5551234567", "")
	if hits.Load() != 1 {
		t.Errorf("%d lookups; the cache did not work", hits.Load())
	}
	if n := name("+15559990000", ""); n != "JSON NAME" {
		t.Errorf("JSON name %q", n)
	}
	if n := name("+15558887777", ""); n != "" {
		t.Errorf("failed lookup %q", n)
	}
	name("+15558887777", "")
	if hits.Load() != 4 { // a failure is not cached
		t.Errorf("%d lookups", hits.Load())
	}
	if n := name("+15551112222", "Trunk Name"); n != "" || hits.Load() != 4 {
		t.Error("a call with a name was looked up")
	}
	// A new configuration with the same CNAM keeps the cache.
	s.SetConfig(Config{CNAM: &CNAMConfig{URL: srv.URL + "/{number}"}})
	name("5551234567", "")
	if hits.Load() != 4 {
		t.Error("the cache was lost")
	}
}

func BenchmarkScreen(b *testing.B) {
	block := make([]string, 1000)
	for i := range block {
		block[i] = fmt.Sprintf("+1555%07d", i)
	}
	s, _ := New(Config{Block: append(block, "+1900*", "+1976*"), MinAttest: "B", Context: "x"}, nil)
	ctx := context.Background()
	c := guard.Caller{User: "(555) 123-4567", Trunk: "t", Attest: "A"}
	b.ReportAllocs()
	for b.Loop() {
		s.Screen(ctx, c)
	}
}
