package console

import (
	"strings"
	"testing"
	"time"
)

// TestHomeCustom checks the title, the lines, the color and the hidden
// items of a customized status screen.
func TestHomeCustom(t *testing.T) {
	a, _ := newTest(t)
	a.cfg.Home = Home{Title: "Example ISP", Lines: []string{"Support: 555-0100"}, Color: "blue",
		Hide: []string{"hardware", "web"}}
	s := screen(a)
	for _, want := range []string{"Example ISP", "Support: 555-0100", "pbx1.example.com", "Up 1 day"} {
		if !strings.Contains(s, want) {
			t.Errorf("home has no %q:\n%s", want, s)
		}
	}
	for _, not := range []string{"D-PBX v1.0.0", "PowerEdge", "http://"} {
		if strings.Contains(s, not) {
			t.Errorf("home shows hidden %q:\n%s", not, s)
		}
	}
	if st := a.Draw().cells[0].s; st.BG != Blue {
		t.Errorf("top background %v, want blue", st.BG)
	}
}

// TestHomeValidate checks that a wrong color or item is refused.
func TestHomeValidate(t *testing.T) {
	for _, h := range []Home{{Color: "Purple"}, {Hide: []string{"clock"}}} {
		if h.Validate() == nil {
			t.Errorf("%+v is accepted", h)
		}
	}
	if err := (Home{Color: "Cyan", Hide: HomeItems}).Validate(); err != nil {
		t.Error(err)
	}
}

// TestDim checks that the screen dims after DimAfter, that the next
// key only wakes it, and that a Dim function gets each change.
func TestDim(t *testing.T) {
	a, _ := newTest(t)
	var calls []bool
	a.cfg.Dim = func(on bool) { calls = append(calls, on) }
	a.lastKey = time.Now().Add(-2 * time.Minute)
	a.idle()
	if !a.dimmed || len(calls) != 1 || !calls[0] {
		t.Fatalf("no dim after 2 minutes: %v %v", a.dimmed, calls)
	}
	typeKeys(a, "\x1bOQ") // F2 wakes the screen and opens nothing
	if a.dimmed || len(calls) != 2 || calls[1] {
		t.Fatalf("a key does not wake the screen: %v %v", a.dimmed, calls)
	}
	if _, ok := a.view.(home); !ok {
		t.Fatal("the key that woke the screen opened a view")
	}

	// With no Dim function, the canvas is gray.
	a.cfg.Dim = nil
	a.lastKey = time.Now().Add(-2 * time.Minute)
	a.idle()
	if st := a.Draw().cells[0].s; st != (Style{FG: Black, BG: Black, Bold: true}) {
		t.Errorf("dim cell style %+v", st)
	}

	// A negative DimAfter never dims.
	b, _ := newTest(t)
	b.cfg.DimAfter = -1
	b.lastKey = time.Now().Add(-time.Hour)
	b.idle()
	if b.dimmed {
		t.Error("DimAfter < 0 dims")
	}
}

// TestHomeAlarms checks the alarm counts of the metrics on the status
// screen, in the colors of the severities.
func TestHomeAlarms(t *testing.T) {
	st := ParseMetrics(strings.NewReader("# TYPE dpbx_alarms gauge\ndpbx_alarms{severity=\"critical\"} 1\ndpbx_alarms{severity=\"major\"} 2\ndpbx_alarms{severity=\"minor\"} 0\n"), "")
	if st.Alarms["critical"] != 1 || st.Alarms["major"] != 2 {
		t.Fatalf("alarms = %v", st.Alarms)
	}
	a, _ := newTest(t)
	a.status = st
	c := a.Draw()
	s := screen(a)
	if !strings.Contains(s, "Alarms: 1 CR 2 MJ") {
		t.Fatalf("no alarm line:\n%s", s)
	}
	found := false
	for _, cl := range c.cells {
		if cl.r == 'C' && cl.s.FG == Red && cl.s.Bold {
			found = true
		}
	}
	if !found {
		t.Error("CR is not bold red")
	}
	a.status.Alarms = map[string]int{}
	if s := screen(a); !strings.Contains(s, "Alarms: none") {
		t.Errorf("no alarms:\n%s", s)
	}
}
