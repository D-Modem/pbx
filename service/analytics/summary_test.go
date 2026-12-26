package analytics

import (
	"reflect"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// call makes an analyzed call for the summary tests.
func call(id int64, peer string, sentiment *int, caller, agent int64, keywords map[string]int) store.AnalyzedCall {
	c := store.AnalyzedCall{ID: id, Peer: peer, Src: "555", Analysis: store.Analysis{State: "done", Sentiment: sentiment, CallerSentiment: sentiment, Keywords: keywords}}
	if caller+agent > 0 {
		sil, over := int64(1000), int64(500)
		c.TalkCaller, c.TalkAgent, c.Silence, c.Overtalk = &caller, &agent, &sil, &over
	}
	return c
}

// ip returns a pointer to v.
func ip(v int) *int { return &v }

// TestSummarize checks the means, the keyword counts, the agents and
// the flagged calls.
func TestSummarize(t *testing.T) {
	calls := []store.AnalyzedCall{
		call(3, "sip:201", ip(-50), 3000, 1000, map[string]int{"cancel": 2, "price": 1}),
		call(2, "sip:202", ip(50), 1000, 1000, map[string]int{"price": 1}),
		call(1, "sip:201", nil, 0, 0, nil),
	}
	s := Summarize(calls, []string{"cancel"}, -0.3)
	if s.Calls != 3 || s.Sentiment != 0 || s.Sentiments != 2 || s.CallerTalk != 62.5 {
		t.Errorf("summary %+v", s)
	}
	// silence: 1000 of 3000+1000-500+1000 and of 1000+1000-500+1000.
	if want := (1000.0/4500 + 1000.0/2500) * 50; s.Silence != want {
		t.Errorf("silence %v, want %v", s.Silence, want)
	}
	if want := []KeywordCount{{"price", 2}, {"cancel", 1}}; !reflect.DeepEqual(s.Keywords, want) {
		t.Errorf("keywords %+v", s.Keywords)
	}
	if len(s.Agents) != 2 || s.Agents[0].Agent != "sip:201" || s.Agents[0].Calls != 2 || s.Agents[0].Sentiment != -0.5 ||
		s.Agents[0].CallerTalk != 75 || s.Agents[0].Overtalk != 500 || s.Agents[1].Agent != "sip:202" {
		t.Errorf("agents %+v", s.Agents)
	}
	if len(s.Flagged) != 1 || s.Flagged[0].ID != 3 || !reflect.DeepEqual(s.Flagged[0].Alerts, []string{"cancel", "sentiment"}) {
		t.Errorf("flagged %+v", s.Flagged)
	}
	if e := Summarize(nil, nil, 0); e.Calls != 0 || e.Sentiment != 0 || len(e.Keywords) != 0 || e.Flagged == nil {
		t.Errorf("empty %+v", e)
	}
	cfg := Config{Rules: []Rule{{Name: "a", Alert: true}, {Name: "b"}}}
	if got := cfg.AlertRules(); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("AlertRules %v", got)
	}
}
