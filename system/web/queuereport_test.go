package web

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestQueueReport checks the queue reports page: the counts and the
// members of the day of the filter, and the page with no call records
// in the database.
func TestQueueReport(t *testing.T) {
	live := &fakeLive{}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.Queues, d.History = live, true })
	ctx := context.Background()
	t0 := time.Date(2027, 1, 5, 9, 0, 0, 0, time.Local)
	cols := []string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "disposition", "cause", "mode",
		"bytes_in", "bytes_out", "peer", "queue", "queue_result", "queue_wait"}
	for i, c := range []struct {
		peer, result string
		wait         int
	}{{"sip:201", "answered", 10}, {"sip:201", "answered", 40}, {"", "abandoned", 70}} {
		var peer any
		if c.peer != "" {
			peer = c.peer
		}
		if _, err := st.Insert(ctx, "pbx_cdr", cols, tenant, "q"+itoa(int64(i)), t0.UTC(), t0.UTC(), t0.Add(160*time.Second).UTC(),
			"300", "600", "answered", 16, "voice", 0, 0, peer, "support", c.result, c.wait); err != nil {
			t.Fatal(err)
		}
	}
	c := client(t)
	logIn(t, c, srv.URL)
	page := getOK(t, c, srv.URL+"/queues/report?from=2027-01-05&to=2027-01-05&level=30")
	for _, want := range []string{"<td>support</td><td>3</td><td>2</td><td>1</td>", "Answered in 30 s", "33%", "Members of support", "sip:201"} {
		if !strings.Contains(page, want) {
			t.Fatalf("no %q in the report:\n%s", want, page)
		}
	}
	if page := getOK(t, c, srv.URL+"/queues/report?from=2027-01-06&to=2027-01-06"); !strings.Contains(page, "No queue calls in this period.") {
		t.Errorf("empty day:\n%s", page)
	}

	t.Run("no database", func(t *testing.T) {
		srv, _, _, _ := testGUIWith(t, func(d *Deps) { d.Queues = live })
		c := client(t)
		logIn(t, c, srv.URL)
		if page := getOK(t, c, srv.URL+"/queues/report"); !strings.Contains(page, `"database": true`) {
			t.Errorf("no database:\n%s", page)
		}
	})
}
