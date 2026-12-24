package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// testCollector makes a collector with fixed sources and a fixed time.
func testCollector(now *time.Time) *Collector {
	c := New(Sources{
		Calls: func() []core.CallInfo {
			return []core.CallInfo{{Trunk: "pstn"}, {Trunk: "pstn"}, {Authenticated: true}, {}}
		},
		Registrations: func() int { return 7 },
		HotDesks:      func() int { return 2 },
		Queues: func() []Queue {
			return []Queue{{Name: "support", Waiting: 3, Longest: 90 * time.Second, Members: 4, Busy: 1}, {Name: "sales"}}
		},
		Conferences: func() []Conference { return []Conference{{Name: "a\"b", Members: 3}} },
		Cluster:     func() []Node { return []Node{{Name: "pbx1", Up: true, Active: true}, {Name: "pbx2"}} },
		Sites:       func() []Site { return []Site{{Name: "north", Kbps: 175, Limit: 256, Legs: 2}} },
	})
	c.now = func() time.Time { return *now }
	return c
}

// call makes a call record that started at t.
func call(t time.Time, trunk string, answerAfter, talk time.Duration) module.CallRecord {
	r := module.CallRecord{Trunk: trunk, Authenticated: trunk == "", Started: t, Mode: "voice", Disposition: module.DispNoAnswer}
	r.Ended = t.Add(answerAfter + talk)
	if talk > 0 {
		r.Answered, r.Disposition = t.Add(answerAfter), module.DispAnswered
	}
	return r
}

// TestToday checks the counts of today and the new day at midnight.
func TestToday(t *testing.T) {
	now := time.Date(2027, 1, 5, 10, 0, 0, 0, time.Local)
	c := testCollector(&now)
	c.RecordCall(call(now, "pstn", 4*time.Second, time.Minute))
	c.RecordCall(call(now, "pstn", 10*time.Second, time.Minute))
	c.RecordCall(call(now, "pstn", 30*time.Second, 0))
	c.RecordCall(call(now, "", time.Second, time.Minute))
	s := c.Snapshot()
	want := Today{Calls: 4, Inbound: 3, Answered: 2, Missed: 1, AvgAnswer: 7 * time.Second, LongestAnswer: 10 * time.Second}
	if s.Today != want {
		t.Errorf("today %+v, want %+v", s.Today, want)
	}
	if s.Calls != 4 || s.ByOrigin[OriginTrunk] != 2 || s.ByTrunk["pstn"] != 2 || s.Registrations != 7 || s.HotDesks != 2 {
		t.Errorf("snapshot %+v", s)
	}
	if s.Queues[0].Name != "sales" {
		t.Errorf("queues not sorted: %+v", s.Queues)
	}
	now = now.Add(14 * time.Hour) // the next day
	if got := c.Snapshot().Today; got != (Today{}) {
		t.Errorf("after midnight: %+v", got)
	}
}

// TestWriteTo checks the text format: each sample has a family, the
// histograms are cumulative, and label values are escaped.
func TestWriteTo(t *testing.T) {
	now := time.Date(2027, 1, 5, 10, 0, 0, 0, time.Local)
	c := testCollector(&now)
	c.RecordCall(call(now, "pstn", 4*time.Second, 45*time.Second))
	c.RecordCall(call(now, "pstn", 30*time.Second, 0))
	var b strings.Builder
	n, err := c.WriteTo(&b)
	out := b.String()
	if err != nil || n != int64(len(out)) {
		t.Fatalf("WriteTo: %d %v", n, err)
	}
	for _, line := range []string{
		`dpbx_active_calls{origin="trunk"} 2`,
		`dpbx_active_trunk_calls{trunk="pstn"} 2`,
		`dpbx_registrations 7`,
		`dpbx_cluster_node_up{node="pbx1"} 1`,
		`dpbx_cluster_node_up{node="pbx2"} 0`,
		`dpbx_cluster_node_active{node="pbx1"} 1`,
		`dpbx_queue_longest_wait_seconds{queue="support"} 90`,
		`dpbx_queue_members{queue="support",state="idle"} 3`,
		`dpbx_conference_members{room="a\"b"} 3`,
		`dpbx_site_kbps{site="north"} 175`,
		`dpbx_site_limit_kbps{site="north"} 256`,
		`dpbx_site_legs{site="north"} 2`,
		`dpbx_calls_total{origin="trunk",disposition="answered",mode="voice"} 1`,
		`dpbx_trunk_calls_total{trunk="pstn",disposition="no-answer"} 1`,
		`dpbx_call_duration_seconds_bucket{le="30"} 0`,
		`dpbx_call_duration_seconds_bucket{le="60"} 1`,
		`dpbx_call_duration_seconds_bucket{le="+Inf"} 1`,
		`dpbx_call_duration_seconds_sum 45`,
		`dpbx_call_answer_seconds_bucket{le="5"} 1`,
	} {
		if !strings.Contains(out, line+"\n") {
			t.Errorf("no line %s", line)
		}
	}
	families := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if name, ok := strings.CutPrefix(line, "# TYPE "); ok {
			families[strings.Fields(name)[0]] = true
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		name := strings.FieldsFunc(line, func(r rune) bool { return r == '{' || r == ' ' })[0]
		base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, "_bucket"), "_sum"), "_count")
		if !families[name] && !families[base] {
			t.Errorf("sample with no TYPE: %s", line)
		}
		if _, err := strconv.ParseFloat(line[strings.LastIndexByte(line, ' ')+1:], 64); err != nil {
			t.Errorf("bad value: %s", line)
		}
	}
}

// TestHandler checks the networks, the token, the path and the method.
func TestHandler(t *testing.T) {
	now := time.Now()
	c := testCollector(&now)
	allow, _ := guard.ParseAllow([]string{"10.0.0.0/8"})
	h := c.Handler(allow, "s3cret")
	for _, tc := range []struct {
		method, path, from, auth string
		code                     int
	}{
		{"GET", "/metrics", "10.1.2.3:5000", "Bearer s3cret", 200},
		{"HEAD", "/metrics", "10.1.2.3:5000", "Bearer s3cret", 200},
		{"GET", "/metrics", "10.1.2.3:5000", "Bearer nope", 401},
		{"GET", "/metrics", "10.1.2.3:5000", "", 401},
		{"GET", "/metrics", "192.168.1.2:5000", "Bearer s3cret", 403},
		{"POST", "/metrics", "10.1.2.3:5000", "Bearer s3cret", 405},
		{"GET", "/other", "10.1.2.3:5000", "Bearer s3cret", 404},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.RemoteAddr = tc.from
		if tc.auth != "" {
			r.Header.Set("Authorization", tc.auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Errorf("%s %s from %s auth %q: %d, want %d", tc.method, tc.path, tc.from, tc.auth, w.Code, tc.code)
		}
		if w.Code == 200 && w.Header().Get("Content-Type") != ContentType {
			t.Errorf("content type %q", w.Header().Get("Content-Type"))
		}
	}
	// No token: the network is enough.
	r := httptest.NewRequest("GET", "/metrics", nil)
	r.RemoteAddr = "10.1.2.3:5000"
	w := httptest.NewRecorder()
	c.Handler(allow, "").ServeHTTP(w, r)
	if body, _ := io.ReadAll(w.Result().Body); w.Code != http.StatusOK || !strings.Contains(string(body), "go_goroutines") {
		t.Errorf("no token: %d", w.Code)
	}
}

// BenchmarkRecordCall measures the cost that the end of each call adds.
func BenchmarkRecordCall(b *testing.B) {
	now := time.Now()
	c := testCollector(&now)
	r := call(now, "pstn", 3*time.Second, time.Minute)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			c.RecordCall(r)
		}
	})
}

// BenchmarkWriteTo measures one scrape with 20 trunks and 20 queues.
func BenchmarkWriteTo(b *testing.B) {
	now := time.Now()
	c := testCollector(&now)
	var calls []core.CallInfo
	var queues []Queue
	for i := range 20 {
		name := "t" + strconv.Itoa(i)
		calls = append(calls, core.CallInfo{Trunk: name})
		queues = append(queues, Queue{Name: name, Waiting: i, Members: 5})
		for _, d := range []string{module.DispAnswered, module.DispBusy, module.DispNoAnswer} {
			c.RecordCall(module.CallRecord{Trunk: name, Disposition: d, Mode: "voice", Started: now, Ended: now})
		}
	}
	c.src.Calls = func() []core.CallInfo { return calls }
	c.src.Queues = func() []Queue { return queues }
	b.ReportAllocs()
	for b.Loop() {
		c.WriteTo(io.Discard)
	}
}

// TestQuality checks the mean MOS and the poor calls of today, and that
// a data call does not count.
func TestQuality(t *testing.T) {
	now := time.Date(2027, 1, 5, 10, 0, 0, 0, time.Local)
	c := testCollector(&now)
	good := call(now, "pstn", time.Second, time.Minute)
	good.Quality, good.PeerQuality = module.MediaQuality{Received: 1, MOS: 4.4}, module.MediaQuality{Received: 1, MOS: 4.2}
	poor := call(now, "", time.Second, time.Minute)
	poor.Quality = module.MediaQuality{Received: 1, MOS: 3.0}
	data := call(now, "pstn", time.Second, time.Minute)
	data.Mode, data.Quality = "data", module.MediaQuality{Received: 1}
	for _, r := range []module.CallRecord{good, poor, data} {
		c.RecordCall(r)
	}
	td := c.Snapshot().Today
	if td.PoorCalls != 1 || td.AvgMOS < 3.86 || td.AvgMOS > 3.87 {
		t.Errorf("today %+v", td)
	}
	var b strings.Builder
	c.WriteTo(&b)
	if !strings.Contains(b.String(), `dpbx_call_mos_bucket{le="3.6"} 1`) || !strings.Contains(b.String(), "dpbx_call_mos_count 3") {
		t.Errorf("no MOS histogram:\n%s", b.String())
	}
}
