package console

import (
	"context"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Depth is the number of colors that a terminal can show.
type Depth int

// The color depths, from none to 24-bit color.
const (
	DepthNone Depth = iota // no escape codes
	Depth16                // the 16 ANSI colors, for example the Linux console
	Depth256               // the 256 xterm colors
	DepthTrue              // 24-bit color
	// DepthLinux is the Linux console: the 16 ANSI colors, and a
	// bright background for blinking text, because the framebuffer
	// console never blinks.
	DepthLinux
)

// TermDepth finds the color depth of a terminal from its environment, as
// most programs do: NO_COLOR and a dumb terminal turn the color off,
// TERM "linux" is the Linux console, COLORTERM tells 24-bit color, and
// a TERM with "256color" tells 256 colors.
//
//   - env: reads an environment variable, for example os.Getenv.
func TermDepth(env func(string) string) Depth {
	term := env("TERM")
	switch {
	case env("NO_COLOR") != "", term == "", term == "dumb":
		return DepthNone
	case term == "linux":
		return DepthLinux
	case env("COLORTERM") == "truecolor", env("COLORTERM") == "24bit":
		return DepthTrue
	case strings.Contains(term, "256color"):
		return Depth256
	}
	return Depth16
}

// color is one color of the D-PBX palette, with the nearest color of
// each smaller depth.
type color struct {
	rgb  uint32 // 24-bit color
	x256 int    // the nearest of the 256 xterm colors
	ansi int    // the SGR code of the nearest ANSI foreground color
	// brightBG keeps a bright ansi color bright as a background. Else
	// the background is the normal form, as the bars of tty1 use.
	brightBG bool
}

// The colors of the D-PBX palette (the brand repository, docs/palette.md).
var (
	cPurple = color{0xa66bff, 141, 95, false}
	cText   = color{0xe8f0ff, 255, 97, false}
	cMuted  = color{0x7f8bab, 103, 37, false}
	cBack   = color{0x0a0f1c, 234, 30, false}
	cGreen  = color{0x3ddc84, 78, 92, false}
	cYellow = color{0xffd23d, 221, 93, true}
	cOrange = color{0xff8a3d, 209, 33, false}
	cRed    = color{0xff4d5e, 203, 91, false}
	cBlue   = color{0x3d8bff, 75, 94, false}
)

// sgr returns the escape code that sets a color, or "" with no color.
//
//   - d: the depth of the terminal.
//   - bg: set the background, not the foreground.
func (c color) sgr(d Depth, bg bool) string {
	base := 38
	if bg {
		base = 48
	}
	switch d {
	case DepthTrue:
		return fmt.Sprintf("\x1b[%d;2;%d;%d;%dm", base, c.rgb>>16, c.rgb>>8&0xff, c.rgb&0xff)
	case Depth256:
		return fmt.Sprintf("\x1b[%d;5;%dm", base, c.x256)
	case Depth16, DepthLinux:
		code := c.ansi
		if !bg {
			return fmt.Sprintf("\x1b[%dm", code)
		}
		// 30-37 become 40-47, and the bright 90-97 become 100-107. The
		// Linux console has no 100-107: blink gives the bright form.
		switch {
		case code < 90 || !c.brightBG:
			return fmt.Sprintf("\x1b[%dm", code%60+10)
		case d == DepthLinux:
			return fmt.Sprintf("\x1b[%d;5m", code-50)
		}
		return fmt.Sprintf("\x1b[%dm", code+10)
	}
	return ""
}

// painter writes text in the colors of a terminal.
type painter struct {
	w     io.Writer
	depth Depth
}

// paint writes text in a color, then resets the color.
//
//   - c: the color of the text.
//   - bold: the text is bold.
//   - text: the text.
func (p painter) paint(c color, bold bool, text string) {
	if p.depth == DepthNone {
		io.WriteString(p.w, text)
		return
	}
	b := ""
	if bold {
		b = "\x1b[1m"
	}
	io.WriteString(p.w, b+c.sgr(p.depth, false)+text+"\x1b[0m")
}

// bar writes a line of the given width with the left and right texts on
// a background.
//
//   - bg: the background, for example the brand purple.
//   - left, right: the texts at the two ends of the bar.
//   - width: the width of the bar in columns.
func (p painter) bar(bg color, left, right string, width int) {
	gap := width - utf8.RuneCountInString(left) - utf8.RuneCountInString(right)
	line := left + strings.Repeat(" ", max(gap, 1)) + right
	if p.depth == DepthNone {
		fmt.Fprintln(p.w, line)
		return
	}
	// Dark text on the bright colors. The 16 colors have a darker
	// magenta and red: white text on them, as on the status screen of
	// tty1.
	// Bold black is gray on the 16 colors: the dark text is not bold.
	fg, bold := cBack, "\x1b[1m"
	if p.depth == Depth16 || p.depth == DepthLinux {
		bold = ""
		if bg == cPurple || bg == cRed {
			fg, bold = cText, "\x1b[1m"
		}
	}
	fmt.Fprintf(p.w, "%s%s%s%s\x1b[0m\n", bold, bg.sgr(p.depth, true), fg.sgr(p.depth, false), line)
}

// row writes one line of the MOTD: a label in the muted color and a
// value in a color.
//
//   - label: the name of the value, for example "Memory".
//   - c: the color of the value.
//   - value: the value.
func (p painter) row(label string, c color, value string) {
	p.paint(cMuted, false, fmt.Sprintf("  %-10s ", label))
	p.paint(c, false, value)
	io.WriteString(p.w, "\n")
}

// MOTD writes the message of the day for a shell log-in: the product,
// the machine, its load, the status of D-PBX, the addresses of the web
// GUI and the pending updates. It reads the status once.
//
//   - ctx: the time limit of the metrics request.
//   - w: the terminal.
//   - depth: the color depth of the terminal.
//   - width: the width of the terminal in columns.
func (a *App) MOTD(ctx context.Context, w io.Writer, depth Depth, width int) {
	a.refresh(ctx)
	p := painter{w: w, depth: depth}
	width = min(max(width, 40), 100)

	name := a.fqdn
	if name == "" {
		name = a.sys.Hostname()
	}
	// A critical, major or minor alarm colors the bar, as the status
	// screen of tty1.
	bar := cPurple
	if l, ok := worstAlarm(a.status.Alarms); ok && l.top != (Style{}) {
		bar = l.color
	}
	p.bar(bar, " D-PBX "+a.cfg.Version, name+" ", width)
	var about []string
	if t := a.assetTag(); t != "" {
		about = append(about, "Asset tag "+t)
	}
	if h := a.hardware(); h != "" {
		about = append(about, h)
	}
	if len(about) > 0 {
		p.paint(cMuted, false, " "+strings.Join(about, " · ")+"\n")
	}
	io.WriteString(w, "\n")

	// The service.
	switch {
	case a.status.OK:
		p.row("D-PBX", cGreen, fmt.Sprintf("running: %d calls, %d on trunks, %d phones registered",
			a.status.Calls, a.status.TrunkCalls, a.status.Registrations))
	case a.sys.Running():
		p.row("D-PBX", cGreen, "running")
	default:
		p.row("D-PBX", cRed, "not running. Start it with: rc-service dpbx start")
	}
	if al := a.status.Alarms; al != nil {
		var parts []string
		for _, l := range alarmLevels {
			if n := al[l.name]; n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", n, l.name))
			}
		}
		if l, ok := worstAlarm(al); ok {
			p.row("Alarms", l.color, strings.Join(parts, ", "))
		} else {
			p.row("Alarms", cGreen, "none")
		}
	}
	if a.status.Cluster {
		role := "standby"
		if a.status.Active {
			role = "active"
		}
		p.row("Cluster", cText, role+" node")
	}

	// The machine.
	s := a.sample
	p.row("Uptime", cText, a.uptime())
	load := fmt.Sprintf("%.2f %.2f %.2f", s.Load[0], s.Load[1], s.Load[2])
	p.row("Load", level(s.Load[0]/float64(max(s.CPUs, 1))), load)
	if s.MemTotal > 0 {
		used := float64(s.MemTotal-min(s.MemAvail, s.MemTotal)) / float64(s.MemTotal)
		p.row("Memory", level(used), fmt.Sprintf("%s of %s used (%.0f%%)",
			size(float64(s.MemTotal-min(s.MemAvail, s.MemTotal))), size(float64(s.MemTotal)), used*100))
	}
	for _, d := range s.Disks {
		if d.Total == 0 {
			continue
		}
		used := float64(d.Total-min(d.Free, d.Total)) / float64(d.Total)
		p.row("Disk "+d.Mount, level(used), fmt.Sprintf("%.0f%% of %s used, %s free",
			used*100, size(float64(d.Total)), size(float64(d.Free))))
	}
	if t := hottest(s.Temps); t != nil {
		p.row("Temp", level(t.C/90), fmt.Sprintf("%.0f °C (%s)", t.C, t.Name))
	}

	// The network and the web GUI.
	for _, i := range a.ifaces {
		if len(i.Addrs) == 0 {
			continue
		}
		p.row(i.Name, cText, strings.Join(i.Addrs, ", "))
	}
	urls := a.urls()
	if code := a.setupCode(); code != "" && len(urls) > 0 {
		p.row("Setup", cYellow, "open "+urls[0]+" and type the setup code "+code)
	} else if len(urls) > 0 {
		p.row("Web GUI", cPurple, strings.Join(urls, "  "))
	}

	// The updates.
	if a.cfg.Updates != nil {
		st := a.cfg.Updates.State()
		switch n := len(st.Packages); {
		case n > 0:
			p.row("Updates", cYellow, plural(n, "update")+" available. Install: dpbx-console, F2, System Updates")
		case !st.Checked.IsZero():
			p.row("Updates", cText, "up to date (checked "+st.Checked.Format("2006-01-02 15:04")+")")
		}
		if st.Reboot {
			p.row("Restart", cYellow, "restart the machine to use the new kernel")
		}
	}

	io.WriteString(w, "\n")
	p.paint(cMuted, false, "  Status screen: dpbx-console    Log: /var/log/dpbx.log\n\n")
}

// level returns the color of a use from 0 to 1: green below 0.75,
// yellow below 0.9, else red.
//
//   - used: the used part, for example 0.5 for half.
func level(used float64) color {
	switch {
	case used >= 0.9:
		return cRed
	case used >= 0.75:
		return cYellow
	}
	return cGreen
}

// hottest returns the sensor with the highest temperature, or nil.
//
//   - ts: the sensors.
func hottest(ts []Temp) *Temp {
	var h *Temp
	for i := range ts {
		if h == nil || ts[i].C > h.C {
			h = &ts[i]
		}
	}
	return h
}
