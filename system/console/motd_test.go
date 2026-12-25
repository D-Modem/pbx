package console

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/updates"
)

// TestMOTD checks the lines of the message of the day with no color.
func TestMOTD(t *testing.T) {
	a, _ := newTest(t)
	a.cfg.AssetTag = "PBX-7"
	a.cfg.Updates = &fakeUpdates{st: updates.State{Packages: []updates.Package{{Name: "dpbx"}, {Name: "musl"}}}}
	var b bytes.Buffer
	a.MOTD(context.Background(), &b, DepthNone, 80)
	out := b.String()
	if strings.Contains(out, "\x1b") {
		t.Error("escape codes with no color")
	}
	first, _, _ := strings.Cut(out, "\n")
	if len(first) != 80 || !strings.HasPrefix(first, " D-PBX v1.0.0") || !strings.HasSuffix(first, "pbx1.example.com ") {
		t.Errorf("bar = %q", first)
	}
	for _, want := range []string{
		"Asset tag PBX-7 · Dell Inc. PowerEdge R250, 4 CPUs, 4.0 GB memory",
		"D-PBX      running",
		"Uptime     1 day, 2 hours, 5 minutes",
		"Memory     3.0 GB of 4.0 GB used (75%)",
		"Disk /     60% of 30.0 GB used, 12.0 GB free",
		"Temp       85 °C (acpitz)",
		"eth0       192.0.2.10/24",
		"Web GUI    http://192.0.2.10:8080/",
		"Updates    2 updates available",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

// TestMOTDColor checks the escape codes of each color depth.
func TestMOTDColor(t *testing.T) {
	for d, want := range map[Depth]string{
		Depth16:   "\x1b[45m",               // the purple bar of the Linux console
		Depth256:  "\x1b[48;5;141m",         // the nearest xterm color
		DepthTrue: "\x1b[48;2;166;107;255m", // the brand purple
	} {
		a, _ := newTest(t)
		var b bytes.Buffer
		a.MOTD(context.Background(), &b, d, 80)
		if !strings.Contains(b.String(), want) {
			t.Errorf("depth %d: no %q", d, want)
		}
	}
}

// TestTermDepth checks the color depth of some terminals.
func TestTermDepth(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want Depth
	}{
		{map[string]string{"TERM": "linux"}, DepthLinux},
		{map[string]string{"TERM": "xterm"}, Depth16},
		{map[string]string{"TERM": "xterm-256color"}, Depth256},
		{map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}, DepthTrue},
		{map[string]string{"TERM": "xterm", "NO_COLOR": "1"}, DepthNone},
		{map[string]string{"TERM": "dumb"}, DepthNone},
		{map[string]string{}, DepthNone},
	} {
		if got := TermDepth(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("%v: %d, want %d", c.env, got, c.want)
		}
	}
}
