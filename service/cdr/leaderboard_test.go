package cdr

import (
	"fmt"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
)

// sent returns a pointer to a sentiment.
func sent(v int) *int { return &v }

// boardCalls are the queue calls of the leaderboard tests: sip:201
// answers 2 calls (one slow), sip:202 answers 1 long call with a high
// score, and one caller hangs up.
func boardCalls() []store.QueueCall {
	return []store.QueueCall{
		{Queue: "support", Result: "answered", Member: "sip:201", Wait: 5 * time.Second, Talk: 60 * time.Second, Score: 300, Sentiment: sent(-20)},
		{Queue: "support", Result: "answered", Member: "sip:201", Wait: 50 * time.Second, Talk: 30 * time.Second},
		{Queue: "sales", Result: "answered", Member: "sip:202", Wait: 25 * time.Second, Talk: 300 * time.Second, Score: 500, Sentiment: sent(60)},
		{Queue: "support", Result: "abandoned", Wait: 90 * time.Second},
	}
}

// TestLeaderboard checks the values, the orders, the names and the
// team goals.
func TestLeaderboard(t *testing.T) {
	in := BoardInput{Levels: map[string]time.Duration{"sales": 30 * time.Second},
		Goals: map[string]module.TeamGoal{"support": {Calls: 2, Score: 4}, "billing": {Calls: 5}},
		Days:  3, Names: map[string]string{"sip:201": "Sam Kowalski", "sip:202": "ana maria lópez"}}
	b := Leaderboard(boardCalls(), in)
	if len(b.Agents) != 2 {
		t.Fatalf("agents %+v", b.Agents)
	}
	a := b.Agents[0]
	if a.Rank != 1 || a.Name != "Sam K." || a.Calls != 2 || a.Talk != 90 || a.ServicePct != 50 || a.Surveys != 1 || a.Score != 3 || a.Sentiments != 1 || a.Sentiment != -0.2 {
		t.Errorf("first %+v", a)
	}
	if a := b.Agents[1]; a.Rank != 2 || a.Name != "ana L." || a.ServicePct != 100 || a.Score != 5 {
		t.Errorf("second %+v", a)
	}
	for rank, first := range map[string]string{RankCalls: "sip:201", RankTalk: "sip:202", RankService: "sip:202", RankScore: "sip:202"} {
		in.Rank = rank
		if got := Leaderboard(boardCalls(), in).Agents[0].Member; got != first {
			t.Errorf("rank %s: first %s", rank, got)
		}
	}
	want := []Team{
		{Queue: "billing", GoalCalls: 15},
		{Queue: "sales", Calls: 1, ServicePct: 100, Surveys: 1, Score: 5},
		{Queue: "support", Calls: 2, ServicePct: 50, Surveys: 1, Score: 3, GoalCalls: 6, GoalScore: 4, Progress: 100 * 2.0 / 6},
	}
	if fmt.Sprint(b.Teams) != fmt.Sprint(want) {
		t.Errorf("teams\n%+v\nwant\n%+v", b.Teams, want)
	}
	for _, tc := range []struct {
		t   Team
		met bool
	}{{want[0], false}, {want[1], false}, {Team{Calls: 6, GoalCalls: 6}, true}, {Team{Calls: 6, GoalCalls: 6, GoalScore: 4, Surveys: 1, Score: 3}, false},
		{Team{GoalScore: 4, Surveys: 2, Score: 4.5}, true}} {
		if tc.t.Met() != tc.met {
			t.Errorf("Met %+v: %v", tc.t, !tc.met)
		}
	}
	if e := Leaderboard(nil, BoardInput{}); e.Agents == nil || e.Teams == nil {
		t.Errorf("empty board has null lists: %+v", e)
	}
}

// TestShortName checks the names of the leaderboard.
func TestShortName(t *testing.T) {
	for full, want := range map[string]string{"Sam Kowalski": "Sam K.", " Sam  van der Berg ": "Sam B.", "Cher": "Cher", "": "sip:201", "Zoë Østergaard": "Zoë Ø.", "jo smith": "jo S."} {
		if got := ShortName(full, "sip:201"); got != want {
			t.Errorf("ShortName(%q) = %q, want %q", full, got, want)
		}
	}
}

// TestPeriod checks the start and the days of each view.
func TestPeriod(t *testing.T) {
	now := time.Date(2027, 1, 14, 15, 4, 0, 0, time.UTC) // a Thursday
	for view, want := range map[string]struct {
		from time.Time
		days int
	}{
		"today": {time.Date(2027, 1, 14, 0, 0, 0, 0, time.UTC), 1},
		"week":  {time.Date(2027, 1, 11, 0, 0, 0, 0, time.UTC), 4},
		"month": {time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 14},
		"other": {time.Date(2027, 1, 14, 0, 0, 0, 0, time.UTC), 1},
	} {
		if from, days := Period(view, now); !from.Equal(want.from) || days != want.days {
			t.Errorf("%s: %v %d", view, from, days)
		}
	}
	if from, days := Period("week", time.Date(2027, 1, 17, 9, 0, 0, 0, time.UTC)); from.Day() != 11 || days != 7 { // a Sunday
		t.Errorf("Sunday: %v %d", from, days)
	}
}

// BenchmarkLeaderboard ranks a month of a busy contact center: 60000
// answered calls of 200 agents in 10 queues.
func BenchmarkLeaderboard(b *testing.B) {
	calls := make([]store.QueueCall, 60000)
	for i := range calls {
		calls[i] = store.QueueCall{Queue: fmt.Sprint("q", i%10), Result: "answered", Member: fmt.Sprint("sip:", 200+i%200),
			Wait: time.Duration(i%60) * time.Second, Talk: time.Duration(i%600) * time.Second, Score: 100 * (i%5 + 1)}
	}
	in := BoardInput{Days: 30, Names: map[string]string{}}
	for i := range 200 {
		in.Names[fmt.Sprint("sip:", 200+i)] = fmt.Sprint("Agent Number", i)
	}
	for b.Loop() {
		Leaderboard(calls, in)
	}
}
