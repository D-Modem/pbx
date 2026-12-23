package console

import (
	"path/filepath"
	"testing"
	"time"
)

// TestUptimeRecord checks the "(!)" over three boots.
func TestUptimeRecord(t *testing.T) {
	boot := "a"
	r := &UptimeRecord{Path: filepath.Join(t.TempDir(), "rec"), BootID: func() string { return boot }}
	h := time.Hour
	for _, c := range []struct {
		boot string
		up   time.Duration
		want bool
	}{
		{"a", 5 * h, false},  // the first boot: no previous record
		{"a", 10 * h, false}, // still no previous boot
		{"b", 2 * h, false},  // shorter than boot a
		{"b", 11 * h, true},  // longer than boot a: a new record
		{"b", 12 * h, true},  // still the record
		{"c", 12 * h, false}, // as long as the record: not longer
		{"c", 13 * h, true},
	} {
		boot = c.boot
		if got := r.Check(c.up); got != c.want {
			t.Errorf("boot %s, up %v: %v, want %v", c.boot, c.up, got, c.want)
		}
	}
	var none *UptimeRecord
	if none.Check(time.Hour) {
		t.Error("a nil record gives (!)")
	}
}

// TestUptimeMark checks the 100-day rule with no record.
func TestUptimeMark(t *testing.T) {
	a, _ := newTest(t)
	if got := a.uptime(); got != "1 day, 2 hours, 5 minutes" {
		t.Errorf("uptime = %q", got)
	}
	a.sys = longSys{a.sys}
	if got := a.uptime(); got != "101 days, 0 hours, 0 minutes (!)" {
		t.Errorf("uptime = %q", got)
	}
}

// longSys is a machine that has run for 101 days.
type longSys struct{ System }

func (longSys) Uptime() time.Duration { return 101 * 24 * time.Hour }
