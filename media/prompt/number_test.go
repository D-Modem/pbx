package prompt

import (
	"math"
	"slices"
	"strings"
	"testing"
)

// TestNumber checks the names of numbers against the "say number"
// output of Asterisk in English.
func TestNumber(t *testing.T) {
	for _, c := range []struct {
		n    int
		want string
	}{
		{0, "0"},
		{7, "7"},
		{19, "19"},
		{20, "20"},
		{42, "40 2"},
		{100, "1 hundred"},
		{1234, "1 thousand 2 hundred 30 4"},
		{-5, "minus 5"},
		{2_000_017, "2 million 17"},
		{3_000_000_000, "3 billion"},
	} {
		var want []string
		for w := range strings.FieldsSeq(c.want) {
			want = append(want, "digits/"+w)
		}
		if got := Number(c.n); !slices.Equal(got, want) {
			t.Errorf("Number(%d) = %q, want %q", c.n, got, want)
		}
	}
	if got := Number(math.MinInt); got[0] != "digits/minus" || got[len(got)-1] != "digits/8" {
		t.Errorf("Number(MinInt) = %q", got)
	}
}

// TestDigitNames checks the names of each character.
func TestDigitNames(t *testing.T) {
	got := DigitNames("2*#A+")
	want := []string{"digits/2", "digits/star", "digits/pound", "letters/a"}
	if !slices.Equal(got, want) {
		t.Errorf("DigitNames = %q, want %q", got, want)
	}
}

// TestNames checks the expansion of a "prompt=" list.
func TestNames(t *testing.T) {
	got, err := Names("vm-youhave+number:21+digits:7#+vm-messages")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"vm-youhave", "digits/20", "digits/1", "digits/7", "digits/pound", "vm-messages"}
	if !slices.Equal(got, want) {
		t.Errorf("Names = %q, want %q", got, want)
	}
	for _, bad := range []string{"number:x", "../etc", "a++b"} {
		if _, err := Names(bad); err == nil {
			t.Errorf("Names(%q): no error", bad)
		}
	}
}
