package web

import (
	"context"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/system/trunkmon"
)

// probeTrunks has one trunk that answers OPTIONS in 30 ms.
type probeTrunks struct{ up bool }

func (probeTrunks) TrunkNames() []string { return []string{"telnyx"} }

func (p *probeTrunks) Probe(context.Context, string) ([]trunkmon.Probe, error) {
	if !p.up {
		return []trunkmon.Probe{{}}, nil
	}
	return []trunkmon.Probe{{RTT: 30 * time.Millisecond, Status: 200}}, nil
}

// TestTrunkTestsPage checks the chart, the table and "run now".
func TestTrunkTestsPage(t *testing.T) {
	pt := &probeTrunks{up: true}
	m := trunkmon.New(trunkmon.Config{File: filepath.Join(t.TempDir(), "t.json")}, pt, nil, nil, nil)
	m.RunOnce(context.Background())
	pt.up = false
	m.RunOnce(context.Background())
	srv, _, _, _ := testGUIWith(t, func(d *Deps) { d.TrunkTests = m })
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	page := getOK(t, c, srv.URL+"/trunks/tests")
	for _, want := range []string{"<h2>telnyx", "✕ failed", "OPTIONS response time (ms)", `class="line"`, ": 30 ms</title>", "no server answered OPTIONS", "1 of 2 tests passed", "OPTIONS only"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	pt.up = true
	res, err := c.PostForm(srv.URL+"/trunks/tests", url.Values{"csrf": {csrf}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	for i := 0; m.Running() || len(m.Results()["telnyx"]) < 3; i++ {
		if i > 100 {
			t.Fatal("the run did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if page := getOK(t, c, srv.URL+"/trunks"); !strings.Contains(page, `href="/trunks/tests"`) {
		t.Error("the trunks page has no link to the tests")
	}
}

// TestNiceCeil checks the top of the y axis.
func TestNiceCeil(t *testing.T) {
	for in, want := range map[float64]float64{0: 1, 0.7: 1, 1.2: 2, 3.3: 5, 7: 10, 55: 100, 120: 200} {
		if got := niceCeil(in); got != want {
			t.Errorf("niceCeil(%v) = %v, want %v", in, got, want)
		}
	}
}
