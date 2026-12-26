package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// postForm posts a form with the CSRF token and returns the Location
// of the redirect.
func postForm(t *testing.T, c *http.Client, u, csrf string, form url.Values) string {
	t.Helper()
	form.Set("csrf", csrf)
	res, err := c.PostForm(u, form)
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST %s: %s", u, res.Status)
	}
	return res.Header.Get("Location")
}

// getOK gets a page and fails if the status is not 200.
func getOK(t *testing.T, c *http.Client, u string) string {
	t.Helper()
	res, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s\n%s", u, res.Status, page)
	}
	return page
}

// TestHistory checks the filter, the next page, the MOS and the
// recordings of the call history.
func TestHistory(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, "2027", "c1.wav")
	os.MkdirAll(filepath.Dir(rec), 0o755)
	os.WriteFile(rec, []byte("RIFF-fake"), 0o644)
	outside := filepath.Join(t.TempDir(), "secret.wav")
	os.WriteFile(outside, []byte("secret"), 0o644)

	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.History, d.RecordDir = true, dir })
	ctx := context.Background()
	t0 := time.Date(2027, 1, 5, 9, 0, 0, 0, time.Local)
	cols := []string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "disposition", "cause", "mode", "bytes_in", "bytes_out", "recording", "mos", "peer_mos"}
	ids := map[string]int64{}
	add := func(callID string, started time.Time, src, disp, recording string, mos, peer any) {
		var answered any
		if disp == "answered" {
			answered = started.Add(5 * time.Second).UTC()
		}
		id, err := st.Insert(ctx, "pbx_cdr", cols, tenant, callID, started.UTC(), answered, started.Add(65*time.Second).UTC(),
			src, "15551234567", disp, 16, "voice", 0, 0, recording, mos, peer)
		if err != nil {
			t.Fatal(err)
		}
		ids[callID] = id
	}
	// The newest records come last, as the writer adds them.
	for i := range historyPage {
		add("old"+itoa(int64(i)), t0.AddDate(0, 0, -2), "300", "no-answer", "", nil, nil)
	}
	add("c1", t0, "201", "answered", rec, 437, 312)
	add("c2", t0.AddDate(0, 0, 1), "202", "busy", outside, nil, nil)

	c := client(t)
	logIn(t, c, srv.URL)
	page := getOK(t, c, srv.URL+"/history")
	if !strings.Contains(page, `href="/history" aria-current="page"`) || !strings.Contains(page, "Older calls") {
		t.Fatalf("first page:\n%s", page)
	}
	if !strings.Contains(page, "4.37") || !strings.Contains(page, `class="bad">3.12`) || !strings.Contains(page, "1m0s") {
		t.Errorf("no MOS or talk time:\n%s", page)
	}
	if n := strings.Count(page, "<tr>") - 1; n != historyPage {
		t.Errorf("%d rows on the first page, want %d", n, historyPage)
	}

	// The second page has the last two old calls.
	next := page[strings.Index(page, `href="/history?`)+len(`href="`):]
	next = strings.ReplaceAll(next[:strings.Index(next, `"`)], "&amp;", "&")
	if page := getOK(t, c, srv.URL+next); strings.Count(page, "<tr>")-1 != 2 || strings.Contains(page, "Older calls") {
		t.Errorf("second page %s:\n%s", next, page)
	}

	// The filter: one day, a number, a result.
	q := url.Values{"from": {"2027-01-05"}, "to": {"2027-01-05"}}
	if page := getOK(t, c, srv.URL+"/history?"+q.Encode()); !strings.Contains(page, "<audio") || strings.Count(page, "<tr>") != 2 {
		t.Errorf("one day:\n%s", page)
	}
	if page := getOK(t, c, srv.URL+"/history?number=20&result=busy"); !strings.Contains(page, ">202<") || strings.Contains(page, ">201<") {
		t.Errorf("number and result:\n%s", page)
	}
	if page := getOK(t, c, srv.URL+"/history?number=%25"); !strings.Contains(page, "No calls.") {
		t.Errorf("a %% must not match all:\n%s", page)
	}
	if page := getOK(t, c, srv.URL+"/history?from=tomorrow"); !strings.Contains(page, "the date From is not valid") {
		t.Errorf("bad date:\n%s", page)
	}

	// The recording in the folder plays; the file outside does not.
	res, _ := c.Get(srv.URL + "/history/" + itoa(ids["c1"]) + "/recording?download=1")
	if b := body(t, res); res.StatusCode != 200 || b != "RIFF-fake" || !strings.Contains(res.Header.Get("Content-Disposition"), "c1.wav") {
		t.Errorf("recording: %s %q %v", res.Status, b, res.Header)
	}
	for _, id := range []int64{ids["c2"], ids["old0"], 999999} {
		res, _ := c.Get(srv.URL + "/history/" + itoa(id) + "/recording")
		if body(t, res); res.StatusCode != http.StatusNotFound {
			t.Errorf("recording %d: %s, want 404", id, res.Status)
		}
	}
}

// TestInside checks the folder test of the recordings.
func TestInside(t *testing.T) {
	for _, c := range []struct {
		dir, path string
		want      bool
	}{
		{"/rec", "/rec/2027/a.wav", true},
		{"/rec/", "/rec/a.wav", true},
		{"/rec", "/rec", false},
		{"/rec", "/rec/../etc/passwd", false},
		{"/rec", "/records/a.wav", false},
		{"/rec", "rec/a.wav", false},
		{"", "/rec/a.wav", false},
	} {
		if got := inside(c.dir, c.path); got != c.want {
			t.Errorf("inside(%q, %q) = %v", c.dir, c.path, got)
		}
	}
}

// fakeBoxes is a voicemail store in memory.
type fakeBoxes struct {
	module.Voicemail // nil: the methods that the test does not use
	mu               sync.Mutex
	msgs             map[string][]module.VoicemailMessage
}

func (f *fakeBoxes) Boxes() []string { return []string{"201", "202"} }
func (f *fakeBoxes) HasMailbox(b string) bool {
	return b == "201" || b == "202"
}
func (f *fakeBoxes) Email(b string) string { return b + "@example.com" }
func (f *fakeBoxes) Counts(b string) (n, o int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.msgs[b] {
		if m.New {
			n++
		} else {
			o++
		}
	}
	return n, o
}
func (f *fakeBoxes) Messages(b string) ([]module.VoicemailMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.msgs[b]), nil
}
func (f *fakeBoxes) Audio(b, id string) ([]int16, error) {
	if b == "201" && id == "m1" {
		return make([]int16, 800), nil
	}
	return nil, os.ErrNotExist
}
func (f *fakeBoxes) change(b, id string, set func(*module.VoicemailMessage) bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.msgs[b] {
		if f.msgs[b][i].ID == id {
			if !set(&f.msgs[b][i]) {
				f.msgs[b] = slices.Delete(f.msgs[b], i, i+1)
			}
			return nil
		}
	}
	return os.ErrNotExist
}
func (f *fakeBoxes) MarkOld(b, id string) error {
	return f.change(b, id, func(m *module.VoicemailMessage) bool { m.New = false; return true })
}
func (f *fakeBoxes) Delete(b, id string) error {
	return f.change(b, id, func(*module.VoicemailMessage) bool { return false })
}

// TestVoicemail lists the boxes, plays a message, marks it as heard and
// deletes it.
func TestVoicemail(t *testing.T) {
	vm := &fakeBoxes{msgs: map[string][]module.VoicemailMessage{"201": {
		{ID: "m1", From: "+15550001111", FromName: "Ann", Time: time.Now(), Duration: 12 * time.Second, New: true, Transcript: "Call me back"},
	}}}
	srv, _, _, _ := testGUIWith(t, func(d *Deps) { d.Voicemail = vm })
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	if page := getOK(t, c, srv.URL+"/voicemail"); !strings.Contains(page, `href="/voicemail/201"`) || !strings.Contains(page, "202@example.com") {
		t.Fatalf("boxes:\n%s", page)
	}
	page := getOK(t, c, srv.URL+"/voicemail/201")
	if !strings.Contains(page, "Ann &#43;15550001111") || !strings.Contains(page, "Call me back") || !strings.Contains(page, "Mark heard") {
		t.Fatalf("box:\n%s", page)
	}
	res, _ := c.Get(srv.URL + "/voicemail/201/m1/audio")
	if b := body(t, res); res.StatusCode != 200 || res.Header.Get("Content-Type") != "audio/wav" || !strings.HasPrefix(b, "RIFF") || len(b) != 44+1600 {
		t.Errorf("audio: %s %s %d bytes", res.Status, res.Header.Get("Content-Type"), len(b))
	}
	if n, _ := vm.Counts("201"); n != 1 {
		t.Error("listening on the web must not mark the message as heard")
	}
	for _, u := range []string{"/voicemail/999", "/voicemail/201/nope/audio"} {
		res, _ := c.Get(srv.URL + u)
		if body(t, res); res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s: %s, want 404", u, res.Status)
		}
	}
	if loc := postForm(t, c, srv.URL+"/voicemail/201/m1/heard", csrf, url.Values{}); loc != "/voicemail/201?done=heard" {
		t.Errorf("heard: %s", loc)
	}
	if n, o := vm.Counts("201"); n != 0 || o != 1 {
		t.Errorf("after heard: %d new, %d old", n, o)
	}
	postForm(t, c, srv.URL+"/voicemail/201/m1/delete", csrf, url.Values{})
	if loc := postForm(t, c, srv.URL+"/voicemail/201/m1/delete", csrf, url.Values{}); !strings.Contains(loc, "error=") {
		t.Errorf("second delete: %s", loc)
	}
	if page := getOK(t, c, srv.URL+"/voicemail/201"); !strings.Contains(page, "No messages.") {
		t.Errorf("after delete:\n%s", page)
	}
}

// fakeLive is a set of queues and rooms in memory.
type fakeLive struct {
	mu     sync.Mutex
	agents []string // the agents of the queue "support"
	muted  bool     // member 7 of the room "ops"
	kicked bool
	run    bool     // the campaign "renewals" runs
	nums   []string // the numbers of "renewals"
	pin    string   // the PIN of "ops", which user 201 owns
	locked bool     // "ops" is locked
	paused bool     // sip:201 is paused
	picked string   // the member that picked caller 7
}

func (f *fakeLive) Campaigns() []Campaign {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []Campaign{{Name: "renewals", Queue: "support", Running: f.run, Pending: len(f.nums), Abandoned: 1}}
}

func (f *fakeLive) SetCampaign(name string, run bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "renewals" {
		return errors.New("unknown campaign")
	}
	f.run = run
	return nil
}

func (f *fakeLive) AddNumbers(name string, numbers []string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "renewals" || slices.Contains(numbers, "bad") {
		return 0, errors.New("bad number")
	}
	f.nums = append(f.nums, numbers...)
	return len(numbers), nil
}

func (f *fakeLive) Queues() []Queue {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := "on-call"
	if f.paused {
		state = "paused"
	}
	q := Queue{Name: "support", Waiting: 2, Longest: 75 * time.Second, Level: 62, LevelCalls: 8, Target: 80, Seconds: 30, Goal: &module.TeamGoal{Calls: 10, Score: 4},
		Members: []QueueMember{{Target: "sip:201", Busy: true, Calls: 4, State: state, Since: time.Now().Add(-90 * time.Second)}},
		Callers: []QueueCaller{{ID: 7, Number: "+15551234567", Name: "Ada Lovelace (Acme)", Wait: 75 * time.Second, Picked: f.picked}, {ID: 8, Number: "5550002", Wait: 10 * time.Second}}}
	for _, a := range f.agents {
		q.Members = append(q.Members, QueueMember{Target: a, Agent: true})
	}
	return []Queue{q}
}

func (f *fakeLive) SetPaused(target string, paused bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if target != "sip:201" {
		return errors.New("not a member")
	}
	f.paused = paused
	return nil
}

func (f *fakeLive) Pick(queue string, id int64, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if queue != "support" || id != 7 {
		return errors.New("the caller does not wait in the queue")
	}
	f.picked = target
	return nil
}

func (f *fakeLive) SetAgent(queue, target string, in bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case queue != "support":
		return errors.New("unknown queue")
	case target == "sip:201":
		return errors.New("a member of the configuration cannot log out")
	case in:
		f.agents = append(f.agents, target)
	default:
		f.agents = slices.DeleteFunc(f.agents, func(a string) bool { return a == target })
	}
	return nil
}

func (f *fakeLive) Rooms() []Room {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kicked {
		return nil
	}
	return []Room{{Name: "ops", Members: []RoomMember{{ID: 7, Who: "Ann <201>", Joined: time.Now().Add(-time.Minute), Muted: f.muted}}}}
}

func (f *fakeLive) Mute(room string, id int, on bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if room != "ops" || id != 7 || f.kicked {
		return false
	}
	f.muted = on
	return true
}

func (f *fakeLive) Kick(room string, id int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	ok := room == "ops" && id == 7 && !f.kicked
	f.kicked = f.kicked || ok
	return ok
}

func (f *fakeLive) Owned(user string) []OwnedRoom {
	if user != "201" {
		return nil
	}
	rooms := f.Rooms()
	f.mu.Lock()
	defer f.mu.Unlock()
	o := OwnedRoom{Name: "ops", PIN: f.pin, Locked: f.locked}
	if len(rooms) > 0 {
		o.Members = rooms[0].Members
	}
	return []OwnedRoom{o}
}

func (f *fakeLive) SetPIN(user, room, pin string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if user != "201" || room != "ops" || strings.Trim(pin, "0123456789") != "" {
		return errors.New("no")
	}
	f.pin = pin
	return nil
}

func (f *fakeLive) SetLocked(user, room string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if user != "201" || room != "ops" {
		return errors.New("no")
	}
	f.locked = on
	return nil
}

// TestQueuesAndConferences logs an agent in and out, and mutes and
// removes a conference member.
func TestQueuesAndConferences(t *testing.T) {
	live := &fakeLive{}
	srv, _, _, _ := testGUIWith(t, func(d *Deps) { d.Queues, d.Conferences = live, live })
	c := client(t)
	csrf := logIn(t, c, srv.URL)

	page := getOK(t, c, srv.URL+"/queues")
	if !strings.Contains(page, "Callers waiting: 2. Longest wait: 1m15s") || !strings.Contains(page, "On a call") || strings.Contains(page, "Log out</button>") {
		t.Fatalf("queues:\n%s", page)
	}
	if !strings.Contains(page, `<span class="bad">62%</span> of 8 calls, target 80%`) || !strings.Contains(page, "1m30s") || !strings.Contains(page, ">Pause</button>") {
		t.Errorf("live state:\n%s", page)
	}
	if loc := postForm(t, c, srv.URL+"/queues/pause", csrf, url.Values{"target": {"sip:201"}, "paused": {"1"}}); loc != "/queues?done=paused" || !live.paused {
		t.Errorf("pause: %s", loc)
	}
	if page := getOK(t, c, srv.URL+"/queues?done=paused"); !strings.Contains(page, "The agent is paused in all queues.") || !strings.Contains(page, ">Ready</button>") || !strings.Contains(page, "<td>Paused</td>") {
		t.Errorf("after pause:\n%s", page)
	}
	if loc := postForm(t, c, srv.URL+"/queues/pause", csrf, url.Values{"target": {"sip:299"}, "paused": {"1"}}); !strings.Contains(loc, "error=") {
		t.Errorf("pause of no member: %s", loc)
	}
	if loc := postForm(t, c, srv.URL+"/queues/support/agents", csrf, url.Values{"target": {" sip:202 "}, "in": {"1"}}); loc != "/queues?done=in" {
		t.Errorf("log in: %s", loc)
	}
	if page := getOK(t, c, srv.URL+"/queues?done=in"); !strings.Contains(page, "The agent is logged in.") || !strings.Contains(page, "Log out</button>") {
		t.Errorf("after log in:\n%s", page)
	}
	if loc := postForm(t, c, srv.URL+"/queues/support/agents", csrf, url.Values{"target": {"sip:201"}, "in": {"0"}}); !strings.Contains(loc, "error=") {
		t.Errorf("static member: %s", loc)
	}
	if loc := postForm(t, c, srv.URL+"/queues/support/agents", csrf, url.Values{"target": {""}, "in": {"1"}}); !strings.Contains(loc, "error=") {
		t.Errorf("no target: %s", loc)
	}
	postForm(t, c, srv.URL+"/queues/support/agents", csrf, url.Values{"target": {"sip:202"}, "in": {"0"}})
	if len(live.agents) != 0 {
		t.Errorf("agents after log out: %v", live.agents)
	}

	// The campaigns: start, add numbers, and errors.
	if !strings.Contains(page, "renewals") || !strings.Contains(page, ">Start</button>") || !strings.Contains(page, `<span class="bad">1</span>`) {
		t.Errorf("campaigns:\n%s", page)
	}
	if loc := postForm(t, c, srv.URL+"/campaigns/renewals", csrf, url.Values{"run": {"1"}}); loc != "/queues?done=started" || !live.run {
		t.Errorf("start: %s", loc)
	}
	if page := getOK(t, c, srv.URL+"/queues?done=started"); !strings.Contains(page, "The campaign is started.") || !strings.Contains(page, ">Stop</button>") {
		t.Errorf("after start:\n%s", page)
	}
	if loc := postForm(t, c, srv.URL+"/campaigns/renewals/numbers", csrf, url.Values{"numbers": {"+1555 +1666,\r\n+1777"}}); loc != "/queues?added=3" || len(live.nums) != 3 {
		t.Errorf("add: %s %v", loc, live.nums)
	}
	if page := getOK(t, c, srv.URL+"/queues?added=3"); !strings.Contains(page, "3 new numbers are in the campaign.") {
		t.Errorf("after add:\n%s", page)
	}
	for _, v := range []url.Values{{"numbers": {"bad"}}, {"numbers": {" , "}}} {
		if loc := postForm(t, c, srv.URL+"/campaigns/renewals/numbers", csrf, v); !strings.Contains(loc, "error=") {
			t.Errorf("%v: %s", v, loc)
		}
	}
	if loc := postForm(t, c, srv.URL+"/campaigns/nope", csrf, url.Values{"run": {"1"}}); !strings.Contains(loc, "error=") {
		t.Errorf("unknown campaign: %s", loc)
	}

	if page := getOK(t, c, srv.URL+"/conferences"); !strings.Contains(page, "Ann &lt;201&gt;") || !strings.Contains(page, `value="mute"`) {
		t.Fatalf("conferences:\n%s", page)
	}
	if loc := postForm(t, c, srv.URL+"/conferences/ops/7", csrf, url.Values{"do": {"mute"}}); loc != "/conferences?done=muted" || !live.muted {
		t.Errorf("mute: %s", loc)
	}
	if loc := postForm(t, c, srv.URL+"/conferences/ops/7", csrf, url.Values{"do": {"kick"}}); loc != "/conferences?done=kicked" {
		t.Errorf("kick: %s", loc)
	}
	if loc := postForm(t, c, srv.URL+"/conferences/ops/7", csrf, url.Values{"do": {"unmute"}}); loc != "/conferences?done=notfound" {
		t.Errorf("gone member: %s", loc)
	}
	if page := getOK(t, c, srv.URL+"/conferences"); !strings.Contains(page, "No conferences now.") {
		t.Errorf("after kick:\n%s", page)
	}
}

// TestMenuHidesPages checks that the GUI has no history, voicemail,
// queues or conferences pages without their parts.
func TestMenuHidesPages(t *testing.T) {
	srv, _, _, _ := testGUI(t)
	c := client(t)
	logIn(t, c, srv.URL)
	page := getOK(t, c, srv.URL+"/")
	for _, p := range []string{"/history", "/voicemail", "/queues", "/conferences"} {
		if strings.Contains(page, `href="`+p+`"`) {
			t.Errorf("the menu has %s", p)
		}
		res, _ := c.Get(srv.URL + p)
		if body(t, res); res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s: %s, want 404", p, res.Status)
		}
	}
}

// TestHistoryTranscripts: the history shows the summary and a link to
// the transcript, which comes as plain text.
func TestHistoryTranscripts(t *testing.T) {
	dir := t.TempDir()
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.History, d.RecordDir, d.Transcripts = true, dir, true })
	ctx := context.Background()
	t0 := time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)
	cols := []string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "disposition", "cause", "mode", "bytes_in", "bytes_out", "recording"}
	id, err := st.Insert(ctx, "pbx_cdr", cols, tenant, "c1", t0, t0, t0.Add(time.Minute), "201", "202", "answered", 16, "voice", 0, 0, dir+"/c1.wav")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetTranscript(ctx, id, "done", "[00:01] 201: <b>Hello</b>", "The caller <i>asked</i> for a quote."); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	logIn(t, c, srv.URL)
	page := getOK(t, c, srv.URL+"/history")
	if !strings.Contains(page, "The caller &lt;i&gt;asked&lt;/i&gt; for a quote.") || !strings.Contains(page, `href="/history/`+itoa(id)+`/transcript"`) {
		t.Fatalf("no summary:\n%s", page)
	}
	code, ctype, text := get(t, c, srv.URL+"/history/"+itoa(id)+"/transcript")
	if code != 200 || ctype != "text/plain; charset=utf-8" || text != "Summary:\nThe caller <i>asked</i> for a quote.\n\nTranscript:\n[00:01] 201: <b>Hello</b>\n" {
		t.Errorf("transcript: %d %s %q", code, ctype, text)
	}
	if code, _, _ := get(t, c, srv.URL+"/history/999999/transcript"); code != http.StatusNotFound {
		t.Errorf("unknown transcript: %d", code)
	}
}
