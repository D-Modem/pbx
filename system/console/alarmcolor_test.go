package console

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestTopAlarmColor checks the background of the top half of the
// status screen for each worst alarm. A warning keeps the background.
func TestTopAlarmColor(t *testing.T) {
	for _, c := range []struct {
		alarms map[string]int
		want   Style
	}{
		{nil, Style{FG: White, BG: Magenta}},
		{map[string]int{"warning": 3}, Style{FG: White, BG: Magenta}},
		{map[string]int{"minor": 1, "warning": 1}, Style{FG: Black, BG: Yellow, Bright: true}},
		{map[string]int{"major": 1, "minor": 1}, Style{FG: Black, BG: Yellow}},
		{map[string]int{"critical": 1, "major": 2}, Style{FG: White, BG: Red}},
	} {
		a, _ := newTest(t)
		a.status.Alarms = c.alarms
		if got := a.Draw().cells[0].s; got != c.want {
			t.Errorf("%v: top = %+v, want %+v", c.alarms, got, c.want)
		}
	}
}

// TestTopStylesBold checks that black text on a light background is
// never bold, because bold black is gray on the Linux console.
func TestTopStylesBold(t *testing.T) {
	_, stB := Home{Color: "yellow"}.topStyles(nil)
	if stB.Bold {
		t.Error("bold black on yellow")
	}
	_, stB = Home{}.topStyles(map[string]int{"critical": 1})
	if !stB.Bold {
		t.Error("the bold text on red is not bold")
	}
}

// TestRenderBright checks the bright background on the Linux console
// (blink) and on other terminals (SGR 103), and that blink stops after
// the bright cells.
func TestRenderBright(t *testing.T) {
	for _, c := range []struct {
		linux     bool
		want, not string
	}{
		{true, "\x1b[22;30;43;5m", "103"},
		{false, "\x1b[22;30;103m", ";5m"},
	} {
		cv := NewCanvas(4, 1)
		cv.Linux = c.linux
		cv.Text(0, 0, "ab", Style{FG: Black, BG: Yellow, Bright: true})
		var b bytes.Buffer
		cv.Render(&b)
		out := b.String()
		if !strings.Contains(out, c.want) || strings.Contains(out, c.not) {
			t.Errorf("linux %v: %q", c.linux, out)
		}
		if c.linux && !strings.Contains(out, "\x1b[22;37;40;25m") {
			t.Errorf("blink does not stop: %q", out)
		}
	}
}

// TestMOTDAlarms checks the alarm line and the color of the bar of the
// message of the day.
func TestMOTDAlarms(t *testing.T) {
	for _, c := range []struct {
		metrics string
		depth   Depth
		bar     string // the background of the bar
		line    string
	}{
		{`dpbx_alarms{severity="warning"} 1`, DepthTrue, "\x1b[48;2;166;107;255m", "1 warning"},
		{`dpbx_alarms{severity="minor"} 2`, DepthLinux, "\x1b[43;5m", "2 minor"},
		{`dpbx_alarms{severity="minor"} 2`, Depth16, "\x1b[103m", "2 minor"},
		{`dpbx_alarms{severity="major"} 1`, DepthTrue, "\x1b[48;2;255;138;61m", "1 major"},
		{"dpbx_alarms{severity=\"critical\"} 1\ndpbx_alarms{severity=\"major\"} 2", DepthLinux, "\x1b[1m\x1b[41m", "1 critical, 2 major"},
		{`dpbx_alarms{severity="critical"} 0`, DepthTrue, "\x1b[48;2;166;107;255m", "Alarms     \x1b[0m\x1b[38;2;61;220;132mnone"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintln(w, c.metrics)
		}))
		a, _ := newTest(t)
		a.cfg.Metrics = Metrics{URL: srv.URL}
		var b bytes.Buffer
		a.MOTD(context.Background(), &b, c.depth, 80)
		srv.Close()
		first, _, _ := strings.Cut(b.String(), "\n")
		if !strings.Contains(first, c.bar) {
			t.Errorf("%s: bar = %q, want %q", c.metrics, first, c.bar)
		}
		if !strings.Contains(b.String(), c.line) {
			t.Errorf("%s: no %q in\n%q", c.metrics, c.line, b.String())
		}
	}
}
