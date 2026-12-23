package console

import (
	"fmt"
	"math"
	"strings"
)

// Graph draws the last values of a series as columns of block
// characters, one value for each column, with the newest on the right.
// Each cell holds two steps: "▄" and "█".
//
//   - x, y, w, h: the area of the graph.
//   - vals: the series.
//   - top: the value of a full column; 0 or less uses the largest value.
//   - s: the style of the columns.
func (c *Canvas) Graph(x, y, w, h int, vals []float64, top float64, s Style) {
	if top <= 0 {
		for _, v := range vals {
			top = max(top, v)
		}
	}
	if top <= 0 {
		top = 1
	}
	vals = vals[max(len(vals)-w, 0):]
	x0 := x + w - len(vals)
	for i, v := range vals {
		steps := int(math.Round(min(max(v/top, 0), 1) * float64(2*h)))
		for row := 0; row < h; row++ {
			left := steps - 2*row // the steps of this cell, from the bottom
			switch {
			case left >= 2:
				c.Text(x0+i, y+h-1-row, "█", s)
			case left == 1:
				c.Text(x0+i, y+h-1-row, "▄", s)
			}
		}
	}
}

// Bar draws a horizontal bar of a part: "█" for the part and "░" for
// the rest.
//
//   - x, y, w: the place and width of the bar.
//   - part: 0 to 1.
//   - s: the style.
func (c *Canvas) Bar(x, y, w int, part float64, s Style) {
	n := int(math.Round(min(max(part, 0), 1) * float64(w)))
	c.Text(x, y, strings.Repeat("█", n)+strings.Repeat("░", w-n), s)
}

// size writes a size with a unit: B, kB, MB, GB or TB.
//
//   - n: the size in bytes.
func size(n float64) string {
	units := []string{"B", "kB", "MB", "GB", "TB"}
	i := 0
	for n >= 1000 && i < len(units)-1 {
		n /= 1000
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", n, units[i])
	}
	return fmt.Sprintf("%.1f %s", n, units[i])
}

// monitor is the System Monitor screen: graphs of the CPU and the
// calls, and the memory, disks, temperatures and network.
type monitor struct{}

// The styles of the graphs and the warnings.
var (
	stGraph = Style{FG: Magenta, BG: Black, Bold: true}
	stCalls = Style{FG: Cyan, BG: Black, Bold: true}
	stWarn  = Style{FG: Red, BG: Black, Bold: true}
	stDim   = Style{FG: White, BG: Black}
)

// draw shows the two panes.
func (monitor) draw(a *App, c *Canvas) {
	left := c.W / 2
	frame(c, "System Monitor", left)
	s := a.sample
	gw := left - 4

	// Left pane: the CPU and the calls, as graphs over time.
	y := 2
	cpu := fmt.Sprintf("CPU %3.0f%%   Load %.2f %.2f %.2f", s.CPU*100, s.Load[0], s.Load[1], s.Load[2])
	c.Text(2, y, cpu, stBodyB)
	gh := max((c.H-12)/2, 3)
	c.Graph(2, y+1, gw, gh, fit(a.cpu.vals, a.cpu.size, gw, mean), 1, stGraph)
	y += gh + 2
	peak := 0.0
	for _, v := range a.calls.vals {
		peak = max(peak, v)
	}
	c.Text(2, y, fmt.Sprintf("Calls %d   highest %.0f", a.status.Calls, peak), stBodyB)
	c.Graph(2, y+1, gw, gh, fit(a.calls.vals, a.calls.size, gw, highest), max(peak, 4), stCalls)
	y += gh + 2
	span := a.cpu.size * int(a.tick.Seconds())
	c.Text(2, y, fmt.Sprintf("The graphs show the last %d minutes.", span/60), stDim)

	// Right pane: the current values.
	x, rw := left+2, c.W-left-4
	y = 2
	line := func(text string, st Style) {
		if y < c.H-2 {
			c.Text(x, y, text[:min(len(text), rw)], st)
		}
		y++
	}
	if s.MemTotal > 0 {
		used := float64(s.MemTotal-s.MemAvail) / float64(s.MemTotal)
		line(fmt.Sprintf("Memory  %s of %s used", size(float64(s.MemTotal-s.MemAvail)), size(float64(s.MemTotal))), stBodyB)
		c.Bar(x, y, rw, used, warn(used > 0.9, stGraph))
		y += 2
	}
	for _, d := range s.Disks {
		if d.Total == 0 {
			continue
		}
		used := 1 - float64(d.Free)/float64(d.Total)
		line(fmt.Sprintf("Disk %s  %s free of %s", d.Mount, size(float64(d.Free)), size(float64(d.Total))), stBodyB)
		c.Bar(x, y, rw, used, warn(used > 0.9, stGraph))
		y += 2
	}
	if len(s.Temps) > 0 {
		line("Temperatures", stBodyB)
		for _, t := range s.Temps {
			line(fmt.Sprintf("  %-22s %5.1f °C", t.Name, t.C), warn(t.C >= 80, stBody))
		}
		y++
	}
	if len(s.Net) > 0 {
		line("Network (now / since boot)", stBodyB)
		for _, n := range s.Net {
			line(fmt.Sprintf("  %-6s rx %s/s  tx %s/s", n.Iface, size(n.Rx), size(n.Tx)), stBody)
			line(fmt.Sprintf("  %-6s rx %s  tx %s", "", size(float64(n.RxAll)), size(float64(n.TxAll))), stDim)
		}
		y++
	}
	if a.status.OK {
		line(fmt.Sprintf("D-PBX  %d phones, %d calls on trunks", a.status.Registrations, a.status.TrunkCalls), stBodyB)
	}
	keys(c, "Esc", "Back")
}

// warn returns the warning style if the condition holds, else st.
//
//   - bad: the condition.
//   - st: the normal style.
func warn(bad bool, st Style) Style {
	if bad {
		return stWarn
	}
	return st
}

// key goes back on Esc, q or F3.
func (monitor) key(a *App, e Event) {
	if e.Key == KeyEsc || e.Key == KeyF3 || (e.Key == KeyRune && e.Rune == 'q') {
		a.view = home{}
	}
}

// fit makes a series of all samples of the graph period into one value
// for each column. The columns at the left stay empty until the history
// is full.
//
//   - vals: the samples, the newest last.
//   - period: the number of samples of the whole graph.
//   - w: the number of columns.
//   - agg: makes one value from the samples of a column.
func fit(vals []float64, period, w int, agg func([]float64) float64) []float64 {
	if w <= 0 || len(vals) == 0 {
		return nil
	}
	per := max(period/w, 1)
	n := min((len(vals)+per-1)/per, w)
	out := make([]float64, n)
	for i := range n {
		hi := len(vals) - (n-1-i)*per
		out[i] = agg(vals[max(hi-per, 0):hi])
	}
	return out
}

// mean returns the mean of the values.
func mean(v []float64) float64 {
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(len(v))
}

// highest returns the largest value.
func highest(v []float64) float64 {
	h := v[0]
	for _, x := range v[1:] {
		h = max(h, x)
	}
	return h
}
