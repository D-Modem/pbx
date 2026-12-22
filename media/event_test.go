package media

import "testing"

// TestEventRoundTrip writes events and reads them back.
func TestEventRoundTrip(t *testing.T) {
	for _, e := range []Event{{Code: 11, End: true, Volume: 10, Duration: 800}, {Code: 0, Volume: 63, Duration: 65535}} {
		got, err := ParseEvent(e.Append(nil))
		if err != nil || got != e {
			t.Errorf("ParseEvent(%+v.Append) = %+v, %v", e, got, err)
		}
	}
	if _, err := ParseEvent([]byte{1, 2, 3}); err != ErrShortEvent {
		t.Errorf("short payload: %v, want ErrShortEvent", err)
	}
}

// TestEventDigits checks the digit names in both directions.
func TestEventDigits(t *testing.T) {
	for i, d := range []byte("0123456789*#ABCD") {
		code, ok := EventCode(d)
		if !ok || int(code) != i || (Event{Code: code}).Digit() != d {
			t.Errorf("digit %c: code %d %v", d, code, ok)
		}
	}
	if c, ok := EventCode('b'); !ok || c != 13 {
		t.Errorf("EventCode('b') = %d %v, want 13", c, ok)
	}
	if _, ok := EventCode('x'); ok {
		t.Error("EventCode('x') is ok")
	}
	if d := (Event{Code: 16}).Digit(); d != 0 {
		t.Errorf("code 16: digit %q, want 0", d)
	}
}
