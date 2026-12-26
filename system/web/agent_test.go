package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/system/store"
)

// TestAgentPage checks the agent page of the user portal: the callers,
// the counts of today, the pause, the log-in and the pick, and that a
// user cannot act for another member.
func TestAgentPage(t *testing.T) {
	live := &fakeLive{}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.Queues, d.History = live, true })
	ctx := context.Background()
	for _, e := range []store.Extension{
		{Number: "201", Name: "Sam Kowalski", SIPUser: "201", SIPSecret: "x", PIN: "4711", Enabled: true},
		{Number: "205", SIPUser: "u205", SIPSecret: "x", PIN: "4711", Enabled: true},
	} {
		if _, err := st.AddExtension(ctx, tenant, e); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	cols := []string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "disposition", "cause", "mode",
		"bytes_in", "bytes_out", "peer", "queue", "queue_result", "queue_wait", "survey_score"}
	if _, err := st.Insert(ctx, "pbx_cdr", cols, tenant, "a1", now, now, now.Add(70*time.Second), "300", "600", "answered", 16, "voice", 0, 0,
		"sip:201", "support", "answered", 10, 500); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	_, _, csrf := phoneLogIn(t, c, srv.URL, "201", "4711")
	if home := getOK(t, c, srv.URL+"/phone"); !strings.Contains(home, `href="/phone/queues"`) {
		t.Error("the portal has no link to the queues")
	}
	page := getOK(t, c, srv.URL+"/phone/queues")
	for _, want := range []string{"<h2>support</h2>", "You are in this queue", "Ada Lovelace (Acme)", "15551234567", "1m15s",
		`<span class="value">1</span><span class="label">Calls answered today`, `<span class="value">5.0</span>`, `name="id" value="7"`, ">Pause</button>"} {
		if !strings.Contains(page, want) {
			t.Fatalf("no %q in the agent page:\n%s", want, page)
		}
	}
	if strings.Contains(page, `name="in" value="0"`) {
		t.Error("a member of the configuration can log out")
	}
	if loc := postForm(t, c, srv.URL+"/phone/queues/pause", csrf, url.Values{"target": {"sip:201"}, "paused": {"1"}}); loc != "/phone/queues?done=paused" || !live.paused {
		t.Errorf("pause: %s %v", loc, live.paused)
	}
	if loc := postForm(t, c, srv.URL+"/phone/queues/support/pick", csrf, url.Values{"target": {"sip:201"}, "id": {"7"}}); loc != "/phone/queues?done=picked" || live.picked != "sip:201" {
		t.Errorf("pick: %s %q", loc, live.picked)
	}
	if page := getOK(t, c, srv.URL+"/phone/queues"); !strings.Contains(page, "Picked by you") || !strings.Contains(page, "I am ready") {
		t.Errorf("after the pick:\n%s", page)
	}
	if loc := postForm(t, c, srv.URL+"/phone/queues/support/pick", csrf, url.Values{"target": {"sip:202"}, "id": {"8"}}); !strings.Contains(loc, "error=") {
		t.Errorf("pick for another member: %s", loc)
	}
	if loc := postForm(t, c, srv.URL+"/phone/queues/pause", csrf, url.Values{"target": {"sip:202"}, "paused": {"0"}}); !strings.Contains(loc, "error=") || !live.paused {
		t.Errorf("pause of another member: %s", loc)
	}

	// User 205 is no member: it logs in with its SIP user, as the
	// agent feature code does, and logs out.
	c2 := client(t)
	_, _, csrf2 := phoneLogIn(t, c2, srv.URL, "205", "4711")
	if page := getOK(t, c2, srv.URL+"/phone/queues"); !strings.Contains(page, "You are not in this queue") || strings.Contains(page, ">Pick</button>") {
		t.Errorf("no member:\n%s", page)
	}
	if loc := postForm(t, c2, srv.URL+"/phone/queues/support/agent", csrf2, url.Values{"in": {"1"}}); loc != "/phone/queues?done=in" || len(live.agents) != 1 || live.agents[0] != "sip:u205" {
		t.Errorf("log in: %s %v", loc, live.agents)
	}
	if page := getOK(t, c2, srv.URL+"/phone/queues"); !strings.Contains(page, `name="in" value="0"`) {
		t.Errorf("no log out:\n%s", page)
	}
	if loc := postForm(t, c2, srv.URL+"/phone/queues/support/agent", csrf2, url.Values{"in": {"0"}}); loc != "/phone/queues?done=out" || len(live.agents) != 0 {
		t.Errorf("log out: %s %v", loc, live.agents)
	}
}
