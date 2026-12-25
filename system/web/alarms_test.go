package web

import (
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/health"
)

// TestAlarmsPage checks the alarms page, the badge of the menu and the
// acknowledgement.
func TestAlarmsPage(t *testing.T) {
	b := alarm.New(0)
	b.Set("trunk", "telnyx", alarm.Critical, "registration failed: 403")
	b.Set("disk", "/", alarm.Minor, "82% used")
	b.Set("dns", "x", alarm.Major, "no answer")
	b.Clear("dns", "x")
	srv, _, _, _ := testGUIWith(t, func(d *Deps) {
		d.Alarms = b
		d.Health = func() []health.State {
			return []health.State{{Name: "span", Title: "T1/E1 spans", Severity: alarm.Major, Results: []health.Result{{Object: "span 1", Severity: alarm.Major, Text: "yellow alarm"}}}}
		}
	})
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	res, err := c.Get(srv.URL + "/alarms")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{`badge sev-critical">2<`, `sev sev-critical">CR<`, "registration failed: 403", "T1/E1 spans", "yellow alarm", "Cleared alarms", `sev sev-major">MJ<`, "no answer", `class="light sev-critical" href="/alarms/log" title="Critical: 2 active alarms"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the alarms page has no %q", want)
		}
	}
	id := strconv.FormatInt(b.Active()[0].ID, 10)
	res, err = c.PostForm(srv.URL+"/alarms/"+id+"/ack", url.Values{"csrf": {csrf}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if a := b.Active()[0]; !a.Acked || a.AckedBy != "admin" {
		t.Fatalf("not acknowledged: %+v", a)
	}
	res, _ = c.PostForm(srv.URL+"/alarms/ack", url.Values{"csrf": {csrf}})
	body(t, res)
	if b.Unacked().Total() != 0 {
		t.Error("ack all left alarms")
	}
	res, _ = c.PostForm(srv.URL+"/alarms/999/ack", url.Values{"csrf": {csrf}})
	if body(t, res); res.StatusCode != 404 {
		t.Errorf("unknown alarm: %s", res.Status)
	}
	res, err = c.Get(srv.URL + "/alarms/log")
	if err != nil {
		t.Fatal(err)
	}
	page = body(t, res)
	for _, want := range []string{"<strong>Critical</strong>:", `1 CR`, "Acknowledged by admin", "Cleared", `title="Major">MJ<`, `href="/alarms/log" title="Critical: 2 active alarms"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the status log has no %q", want)
		}
	}
}
