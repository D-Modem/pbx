package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/system/store"
)

// TestLeaderboard checks the leaderboard of the wallboard: the short
// names, the team goal, the links of the views with the key, and the
// cache.
func TestLeaderboard(t *testing.T) {
	live := &fakeLive{}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.Queues, d.History = live, true })
	ctx := context.Background()
	if _, err := st.AddExtension(ctx, tenant, store.Extension{Number: "201", Name: "Sam Kowalski", SIPUser: "201", SIPSecret: "pw", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	cols := []string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "disposition", "cause", "mode",
		"bytes_in", "bytes_out", "peer", "queue", "queue_result", "queue_wait", "survey_score"}
	insert := func(id, peer string, wait, score int) {
		t.Helper()
		if _, err := st.Insert(ctx, "pbx_cdr", cols, tenant, id, now, now, now.Add(100*time.Second), "300", "600", "answered", 16, "voice", 0, 0,
			peer, "support", "answered", wait, score); err != nil {
			t.Fatal(err)
		}
	}
	insert("l1", "sip:201", 10, 450)
	insert("l2", "sip:201", 40, 0)
	insert("l3", "sip:209", 5, 0)
	c := client(t)
	logIn(t, c, srv.URL)
	page := getOK(t, c, srv.URL+"/wallboard?key=tv-key&board=week&rank=service")
	for _, want := range []string{"Leaderboard", "<strong>This week</strong>", "<strong>service</strong>",
		`href="/wallboard?board=month&amp;key=tv-key&amp;rank=service"`,
		"<td>1</td><td>sip:209</td><td>1</td>", "<td>2</td><td>Sam K.</td><td>2</td><td>2m30s</td><td>50%</td>", "<td>4.5 (1)</td>",
		"<td>support</td><td>3</td>", "4.5 (goal 4.0)"} {
		if !strings.Contains(page, want) {
			t.Fatalf("no %q in the wallboard:\n%s", want, page)
		}
	}
	if strings.Contains(page, "Kowalski") {
		t.Error("the wallboard shows the full name")
	}
	// The cache keeps the board: a new call shows after boardTTL.
	insert("l4", "sip:209", 5, 0)
	if page := getOK(t, c, srv.URL+"/wallboard?board=week&rank=service"); !strings.Contains(page, "<td>1</td><td>sip:209</td><td>1</td>") {
		t.Error("the cache did not keep the board")
	}
}
