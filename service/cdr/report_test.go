package cdr

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
)

// TestQueueReport checks the counts, the service level, the averages
// and the members of a report.
func TestQueueReport(t *testing.T) {
	sec := func(n int) time.Duration { return time.Duration(n) * time.Second }
	calls := []store.QueueCall{
		{Queue: "support", Result: "answered", Member: "sip:201", Wait: sec(10), Talk: sec(100)},
		{Queue: "support", Result: "answered", Member: "sip:201", Wait: sec(30), Talk: sec(200)},
		{Queue: "support", Result: "answered", Member: "sip:202", Wait: sec(5), Talk: sec(60)},
		{Queue: "support", Result: "abandoned", Wait: sec(90)},
		{Queue: "support", Result: "callback", Wait: sec(40)},
		{Queue: "sales", Result: "timeout", Wait: sec(300)},
	}
	st := QueueReport(calls, 20*time.Second)
	if len(st) != 2 || st[0].Queue != "sales" || st[1].Queue != "support" {
		t.Fatalf("queues %+v", st)
	}
	s := st[1]
	if s.Calls != 5 || s.Answered != 3 || s.Abandoned != 1 || s.Callback != 1 || s.InService != 2 {
		t.Errorf("counts %+v", s)
	}
	if s.ServicePct != 50 || s.AvgWait != 15 || s.MaxWait != 90 || s.AvgTalk != 120 {
		t.Errorf("service %.1f avg wait %d max %d talk %d", s.ServicePct, s.AvgWait, s.MaxWait, s.AvgTalk)
	}
	if len(s.Agents) != 2 || s.Agents[0] != (AgentStats{Member: "sip:201", Calls: 2, Talk: 300, AvgTalk: 150}) {
		t.Errorf("agents %+v", s.Agents)
	}
	if st[0].Timeout != 1 || st[0].ServicePct != 0 {
		t.Errorf("sales %+v", st[0])
	}
	text := ReportText(st, time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), 20*time.Second)
	for _, want := range []string{"In 20s", "support", "50%", "Members of support", "sip:201", "2:30"} {
		if !strings.Contains(text, want) {
			t.Errorf("the text has no %q:\n%s", want, text)
		}
	}
}

// TestQueueCalls writes queue records to SQLite and reads them back.
func TestQueueCalls(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, _ := st.Tenant(ctx, "default", true)
	w := New(slog.New(slog.DiscardHandler), 0, NewStoreSink(st, tenant, nil))
	r := sample("q1")
	r.Peer = "sip:201"
	gone := sample("q2")
	gone.Peer, gone.QueueResult, gone.QueueWait = "", module.QueueAbandoned, 90*time.Second
	plain := sample("c1")
	plain.Queue, plain.QueueResult = "", ""
	for _, rec := range []module.CallRecord{r, gone, plain} {
		w.RecordCall(rec)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	from := r.Started.Add(-time.Hour)
	calls, err := st.QueueCalls(ctx, tenant, from, from.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("%d queue calls, want 2: %+v", len(calls), calls)
	}
	for _, c := range calls {
		switch c.Result {
		case "answered":
			// answered 5 s after the start, ended 60 s later; 42 s of wait
			if c.Member != "sip:201" || c.Wait != 42*time.Second || c.Talk != 18*time.Second {
				t.Errorf("answered call %+v", c)
			}
		case "abandoned":
			if c.Member != "" || c.Wait != 90*time.Second || c.Talk != 0 {
				t.Errorf("abandoned call %+v", c)
			}
		default:
			t.Errorf("call %+v", c)
		}
	}
}
