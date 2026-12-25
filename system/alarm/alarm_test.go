package alarm

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/mailer"
)

// TestBoard checks the life of an alarm: raise, change, ack, a higher
// severity that removes the ack, and clear into the history.
func TestBoard(t *testing.T) {
	b := New(2)
	var kinds []string
	b.Notify(func(e Event) { kinds = append(kinds, e.Kind) })
	b.Set("disk", "/", Minor, "82% used")
	b.Set("disk", "/", Minor, "82% used") // no change
	b.Set("trunk", "telnyx", Critical, "403")
	a := b.Active()
	if len(a) != 2 || a[0].Source != "trunk" || a[1].Severity != Minor {
		t.Fatalf("active = %+v", a)
	}
	if !b.Ack(a[1].ID, "ann") || b.Ack(999, "ann") {
		t.Fatal("ack")
	}
	b.Set("disk", "/", Major, "91% used")
	if got := b.Active()[1]; got.Acked || got.Severity != Major || got.Severest != Major {
		t.Errorf("after a higher severity: %+v", got)
	}
	b.Set("disk", "/", Cleared, "")
	b.Clear("disk", "/") // not active: no event
	h := b.History(0)
	if len(h) != 1 || h[0].Severest != Major || h[0].Cleared.IsZero() {
		t.Errorf("history = %+v", h)
	}
	want := []string{Raise, Raise, Ack, Change, Clear}
	if len(kinds) != len(want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("events = %v, want %v", kinds, want)
		}
	}
	c := b.Counts()
	if c.Total() != 1 || c.Highest() != Critical || b.Unacked()[Critical] != 1 {
		t.Errorf("counts = %v", c)
	}
	// The history keeps 2.
	for _, o := range []string{"a", "b", "c"} {
		b.Set("x", o, Warning, "")
		b.Clear("x", o)
	}
	if h := b.History(0); len(h) != 2 || h[0].Object != "c" {
		t.Errorf("history = %+v", h)
	}
}

// TestSeverityText checks the names, the codes and JSON.
func TestSeverityText(t *testing.T) {
	for _, s := range []Severity{Cleared, Warning, Minor, Major, Critical} {
		for _, n := range []string{s.String(), s.Code()} {
			if got, err := ParseSeverity(n); err != nil || got != s {
				t.Errorf("ParseSeverity(%q) = %v, %v", n, got, err)
			}
		}
	}
	if _, err := ParseSeverity("red"); err == nil {
		t.Error("red is accepted")
	}
	b, _ := json.Marshal(Alarm{Severity: Major})
	var a Alarm
	if err := json.Unmarshal(b, &a); err != nil || a.Severity != Major {
		t.Errorf("JSON %s: %v %v", b, a.Severity, err)
	}
	if Critical.Color() != "red" || Major.Color() != "orange" || Minor.Color() != "yellow" {
		t.Error("colors")
	}
}

// BenchmarkSet measures the change of one alarm among 100.
func BenchmarkSet(b *testing.B) {
	bd := New(0)
	for i := range 100 {
		bd.Set("s", string(rune('a'+i%26))+string(rune('a'+i/26)), Minor, "x")
	}
	for i := 0; b.Loop(); i++ {
		bd.Set("s", "aa", Severity(1+i%4), "y")
	}
}

// fakeSender keeps the messages.
type fakeSender chan mailer.Message

func (f fakeSender) Send(_ context.Context, m mailer.Message) error { f <- m; return nil }

// TestEmail checks that only the alarms of the minimum severity and
// their clears are sent.
func TestEmail(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := New(0)
	got := make(fakeSender, 8)
	email(ctx, b, EmailConfig{To: []string{"noc@example.com"}, MinSeverity: "major"}, got, slog.New(slog.DiscardHandler))
	b.Set("disk", "/", Minor, "82% used") // too low
	b.Set("trunk", "a", Critical, "down")
	b.Clear("trunk", "a")
	for _, want := range []string{"[D-PBX] CRITICAL alarm: trunk a: down", "[D-PBX] Cleared CRITICAL alarm: trunk a"} {
		select {
		case m := <-got:
			if m.Subject != want || !strings.Contains(m.Text, "Source: trunk") {
				t.Errorf("subject %q, want %q", m.Subject, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no email %q", want)
		}
	}
	select {
	case m := <-got:
		t.Errorf("more email: %q", m.Subject)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestTitle checks the names for a person.
func TestTitle(t *testing.T) {
	for s, want := range map[Severity]string{Cleared: "Normal", Warning: "Warning", Minor: "Minor", Major: "Major", Critical: "Critical"} {
		if got := s.Title(); got != want {
			t.Errorf("%v.Title() = %q, want %q", int(s), got, want)
		}
	}
}

// TestLog checks the status log.
func TestLog(t *testing.T) {
	b := New(0)
	b.Set("disk", "/", Minor, "82% used")
	b.Ack(b.Active()[0].ID, "ann")
	b.Clear("disk", "/")
	l := b.Log(0)
	if len(l) != 3 || l[0].Kind != Clear || l[2].Kind != Raise || l[1].Alarm.AckedBy != "ann" || l[0].Time.IsZero() {
		t.Fatalf("log = %+v", l)
	}
	if got := l[1].Text(); got != "MINOR alarm acknowledged by ann: disk /" {
		t.Errorf("ack text = %q", got)
	}
	if len(b.Log(1)) != 1 {
		t.Error("Log(1)")
	}
}
