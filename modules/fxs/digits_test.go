package fxs

import "testing"

// TestDigitMap checks when a number is complete.
func TestDigitMap(t *testing.T) {
	m, err := newDigitMap([]string{"911", "_NXXXXXX", "_1NXXNXXXXXX", "_*X.", "_0!"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		digits         string
		complete, more bool
	}{
		{"9", false, true},
		{"91", false, true},
		{"911", true, true}, // also the first digits of a 7-digit number
		{"5551234", true, false},
		{"555123", false, true},
		{"55512345", false, false},
		{"1", false, true},
		{"15552345678", true, false},
		{"15551345678", false, false}, // N does not take 1
		{"*7", false, true},
		{"*72", true, true},
		{"*", false, true},
		{"0", true, true},
		{"#", false, false},
	} {
		c, more := m.check(tc.digits)
		if c != tc.complete || more != tc.more {
			t.Errorf("%q: got %v %v, want %v %v", tc.digits, c, more, tc.complete, tc.more)
		}
	}
	if c, more := digitMap(nil).check("123"); c || !more {
		t.Errorf("no map: %v %v", c, more)
	}
	if _, err := newDigitMap([]string{"_[12"}); err == nil {
		t.Error("an open [ must fail")
	}
	if !inSet("1-35", '2') || !inSet("1-35", '5') || inSet("1-35", '4') {
		t.Error("ranges")
	}
}
