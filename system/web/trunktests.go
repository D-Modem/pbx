package web

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/system/trunkmon"
)

// trunkTestRoutes registers the scheduled trunk tests page.
func (s *Server) trunkTestRoutes() {
	if s.deps.TrunkTests == nil {
		return
	}
	s.mux.HandleFunc("GET /trunks/tests", s.auth(s.trunkTests))
	s.mux.HandleFunc("POST /trunks/tests", s.auth(s.runTrunkTests))
}

// trunkTestView is the data of one trunk on the trunk tests page.
type trunkTestView struct {
	Name    string
	Number  string // the number of the test call; empty: OPTIONS only
	Last    *trunkmon.Result
	Passed  int // the passed tests of the period
	Tests   int
	Charts  []chart
	Results []trunkmon.Result // the last 24, the newest first
}

// The geometry of a chart, in pixels.
const (
	chartW, chartH       = 640, 150
	chartLeft, chartRght = 48, 12
	chartTop, chartBot   = 10, 22
)

// chart is a line chart of one value over time, drawn in SVG.
type chart struct {
	Title     string
	Path      string // the line through the good tests; it breaks at a failed test
	Points    []chartPoint
	YTicks    []chartTick
	XTicks    []chartTick
	Limit     *chartTick // the limit of a good value; nil for none
	W, H      int
	Left      int
	Right     int // the x of the right end of the plot
	Bottom    int // the y of the axis
	FailLabel string
	// Dense hides the dots of a long line; a dot shows when the
	// pointer is on it.
	Dense bool
}

// chartPoint is one test on a chart.
type chartPoint struct {
	X, Y  int
	Title string // the tooltip
	Fail  bool   // a failed test, drawn on the axis
}

// chartTick is a label of an axis or of the limit.
type chartTick struct {
	At     int // x or y
	Label  string
	Anchor string // the text-anchor of an x label: the ends stay in the chart
}

// trunkTests shows the last result and the graphs of each trunk.
func (s *Server) trunkTests(w http.ResponseWriter, r *http.Request) {
	m := s.deps.TrunkTests
	results := m.Results()
	now := time.Now()
	var views []trunkTestView
	for _, tc := range m.Configured() {
		list := results[tc.Name]
		v := trunkTestView{Name: tc.Name, Number: tc.Number, Tests: len(list)}
		for _, x := range list {
			if x.OK() {
				v.Passed++
			}
		}
		if len(list) > 0 {
			v.Last = &list[len(list)-1]
			from := list[0].Time
			if tc.Number != "" {
				limit := cmp.Or(parseDur(tc.MaxSetup), trunkmon.DefaultSetup).Seconds()
				v.Charts = append(v.Charts,
					lineChart("Setup time of the test call (s)", list, from, now, func(x trunkmon.Result) (float64, bool) {
						return x.Setup.Seconds(), x.Answered
					}, 0, 0, limit, "%.1f s"),
					lineChart("MOS of the test call", list, from, now, func(x trunkmon.Result) (float64, bool) {
						return x.MOS, x.Answered && x.MOS > 0
					}, 1, 4.5, cmp.Or(tc.MinMOS, trunkmon.DefaultMOS), "%.2f"))
			} else {
				v.Charts = append(v.Charts, lineChart("OPTIONS response time (ms)", list, from, now, func(x trunkmon.Result) (float64, bool) {
					return float64(x.OptionsRTT) / float64(time.Millisecond), x.OptionsOK
				}, 0, 0, 0, "%.0f ms"))
			}
		}
		for i := len(list) - 1; i >= 0 && len(v.Results) < 24; i-- {
			v.Results = append(v.Results, list[i])
		}
		views = append(views, v)
	}
	p := page{Title: "Trunk tests", Items: views, Notice: notices[r.URL.Query().Get("done")]}
	if m.Running() {
		p.Notice, p.Refresh = "The tests run now. This page loads again in 10 seconds.", 10
	}
	s.render(w, r, "trunk-tests", p)
}

// runTrunkTests starts a run of the tests now, in the background.
func (s *Server) runTrunkTests(w http.ResponseWriter, r *http.Request) {
	go s.deps.TrunkTests.RunOnce(context.WithoutCancel(r.Context()))
	time.Sleep(100 * time.Millisecond) // the page then shows that the run is in progress
	http.Redirect(w, r, "/trunks/tests", http.StatusSeeOther)
}

// parseDur parses a duration; 0 if it is empty or bad.
func parseDur(s string) time.Duration {
	d, _ := time.ParseDuration(s)
	return d
}

// lineChart makes the chart of one value of the results.
//
//   - title: the title of the chart.
//   - list: the results, the oldest first.
//   - from, to: the period of the x axis.
//   - value: the value of a result, and false for a failed test.
//   - lo, hi: the range of the y axis; hi 0 fits the values.
//   - limit: the limit of a good value; 0 for none.
//   - format: the format of a value in a tooltip.
func lineChart(title string, list []trunkmon.Result, from, to time.Time, value func(trunkmon.Result) (float64, bool), lo, hi, limit float64, format string) chart {
	c := chart{Title: title, W: chartW, H: chartH, Left: chartLeft, Right: chartW - chartRght, Bottom: chartH - chartBot}
	if hi == 0 {
		for _, x := range list {
			if v, ok := value(x); ok {
				hi = max(hi, v)
			}
		}
		hi = niceCeil(max(hi, limit) * 1.1)
	}
	span := max(to.Sub(from), time.Hour)
	xOf := func(t time.Time) int {
		return c.Left + int(float64(c.Right-c.Left)*float64(t.Sub(from))/float64(span))
	}
	yOf := func(v float64) int {
		v = min(max(v, lo), hi)
		return c.Bottom - int(float64(c.Bottom-chartTop)*(v-lo)/(hi-lo))
	}
	var path strings.Builder
	pen := false
	for _, x := range list {
		v, ok := value(x)
		when := x.Time.Local().Format("Jan 2 15:04")
		if !ok {
			why := cmp.Or(x.Error, "failed")
			c.Points = append(c.Points, chartPoint{X: xOf(x.Time), Y: c.Bottom, Fail: true, Title: when + ": " + why})
			pen = false
			continue
		}
		px, py := xOf(x.Time), yOf(v)
		cmd := "L"
		if !pen {
			cmd = "M"
		}
		fmt.Fprintf(&path, "%s%d,%d ", cmd, px, py)
		pen = true
		c.Points = append(c.Points, chartPoint{X: px, Y: py, Title: when + ": " + fmt.Sprintf(format, v)})
	}
	c.Path = strings.TrimSpace(path.String())
	c.Dense = len(c.Points) > 48
	for i := range 3 {
		v := lo + (hi-lo)*float64(i)/2
		c.YTicks = append(c.YTicks, chartTick{At: yOf(v), Label: trimFloat(v)})
	}
	for i := range 4 {
		t := from.Add(span * time.Duration(i) / 3)
		anchor := []string{"start", "middle", "middle", "end"}[i]
		c.XTicks = append(c.XTicks, chartTick{At: xOf(t), Label: t.Local().Format("Jan 2 15:04"), Anchor: anchor})
	}
	if limit > 0 {
		c.Limit = &chartTick{At: yOf(limit), Label: "limit " + trimFloat(limit)}
	}
	if slices.ContainsFunc(c.Points, func(p chartPoint) bool { return p.Fail }) {
		c.FailLabel = "✕ failed test"
	}
	return c
}

// niceCeil rounds a value up to 1, 2 or 5 times a power of 10.
func niceCeil(v float64) float64 {
	if v <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 5, 10} {
		if m*p >= v {
			return m * p
		}
	}
	return 10 * p
}

// trimFloat formats a value with at most two decimals.
func trimFloat(v float64) string {
	s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
	return cmp.Or(s, "0")
}
