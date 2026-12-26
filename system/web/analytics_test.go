package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/analytics"
	"github.com/D-Modem/pbx/system/store"
)

// TestAnalyticsPage checks the call analytics page: the summary, the
// keyword rules, the agents and a flagged call.
func TestAnalyticsPage(t *testing.T) {
	cfg := &analytics.Config{AlertBelow: -0.3, Rules: []analytics.Rule{{Name: "cancel", Words: []string{"cancel"}, Alert: true}}}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.History, d.Transcripts, d.Analytics = true, true, cfg })
	ctx := context.Background()
	t0 := time.Date(2027, 1, 5, 9, 0, 0, 0, time.Local)
	cols := []string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "disposition", "cause", "mode", "bytes_in", "bytes_out", "peer", "summary"}
	id, err := st.Insert(ctx, "pbx_cdr", cols, tenant, "a1", t0.UTC(), t0.UTC(), t0.Add(time.Minute).UTC(), "5551234", "600", "answered", 16, "voice", 0, 0, "sip:201", "Wants to cancel.")
	if err != nil {
		t.Fatal(err)
	}
	sent, talk, zero := -60, int64(3000), int64(0)
	a := store.Analysis{State: "done", Sentiment: &sent, CallerSentiment: &sent, TalkCaller: &talk, TalkAgent: &talk, Silence: &zero, Overtalk: &zero,
		Keywords: map[string]int{"cancel": 1}}
	if err := st.SetAnalysis(ctx, id, a); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	logIn(t, c, srv.URL)
	page := getOK(t, c, srv.URL+"/analytics?from=2027-01-05&to=2027-01-05")
	for _, want := range []string{"<td>1</td>", "-0.60 (1)", "50%", "<td>cancel</td><td>1</td>", "sip:201", "cancel, sentiment", "Wants to cancel.", `href="/analytics"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("no %q in the page:\n%s", want, page)
		}
	}
	if page := getOK(t, c, srv.URL+"/analytics?from=2027-01-06&to=2027-01-06"); !strings.Contains(page, "No flagged calls in this period.") {
		t.Errorf("empty day:\n%s", page)
	}

	t.Run("no analytics", func(t *testing.T) {
		srv, _, _, _ := testGUIWith(t, func(d *Deps) { d.History = true })
		c := client(t)
		logIn(t, c, srv.URL)
		resp, err := c.Get(srv.URL + "/analytics")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status %d", resp.StatusCode)
		}
	})
}
