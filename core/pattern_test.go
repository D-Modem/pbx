package core

import (
	"fmt"
	"testing"
)

func TestMatch(t *testing.T) {
	tests := []struct {
		pattern, number string
		want            bool
	}{
		{"2XX", "201", true},
		{"2XX", "2011", false},
		{"2XX", "301", false},
		{"NXX", "201", true},
		{"NXX", "101", false},
		{"ZXX", "101", true},
		{"ZXX", "001", false},
		{"1NXXNXXXXXX", "15552234567", true},
		{"1NXXNXXXXXX", "15551234567", false},
		{"9.", "9", false},
		{"9.", "95551234", true},
		{"9!", "9", true},
		{"[15-7]00", "600", true},
		{"[15-7]00", "400", false},
		{"+.", "+44207", true},
		{"*72X.", "*72202", true},
		{"*72X.", "*73", false},
		{"**X.", "**201", true},
		{"**X.", "*8", false},
	}
	for _, tc := range tests {
		if got := match(tc.pattern, tc.number); got != tc.want {
			t.Errorf("match(%q, %q) = %v, want %v", tc.pattern, tc.number, got, tc.want)
		}
	}
}

func TestPatternOrder(t *testing.T) {
	p := []string{".", "NXX", "2XX", "20X", "9!"}
	sortPatterns(p)
	want := []string{"20X", "2XX", "NXX", "9!", "."}
	if fmt.Sprint(p) != fmt.Sprint(want) {
		t.Fatalf("order %v, want %v", p, want)
	}
}

func TestLookupLiteralFirst(t *testing.T) {
	d, err := NewDialplan(map[string]Target{
		"600":  {App: "app.echo", Args: []string{"literal"}},
		"_6XX": {App: "app.echo", Args: []string{"pattern"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if tg, _ := d.lookup(ContextLocal, "600"); tg.Args[0] != "literal" {
		t.Fatalf("600 went to %v", tg.Args)
	}
	if tg, _ := d.lookup(ContextLocal, "601"); tg.Args[0] != "pattern" {
		t.Fatalf("601 went to %v", tg.Args)
	}
}

// BenchmarkLookup measures a lookup in a dialplan with 200 patterns,
// where the number matches only the last pattern. The linear scan is
// fast enough for a PBX: a call does one lookup.
func BenchmarkLookup(b *testing.B) {
	routes := map[string]Target{"_.": {App: "app.echo"}}
	for i := range 200 {
		routes[fmt.Sprintf("_%03dXXXX", i)] = Target{App: "app.echo"}
	}
	d, err := NewDialplan(routes, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	b.ReportAllocs()
	for b.Loop() {
		d.lookup(ContextLocal, "99912345")
	}
}
