package analytics

import (
	"cmp"
	"maps"
	"slices"

	"github.com/D-Modem/pbx/system/store"
)

// Summary is the analytics of the calls of a period, for the web page
// and the control API.
type Summary struct {
	Calls      int     `json:"calls"`           // the analyzed calls
	Sentiment  float64 `json:"sentiment"`       // the mean overall sentiment, -1 to 1
	Sentiments int     `json:"sentiment_calls"` // the calls with a sentiment
	CallerTalk float64 `json:"caller_talk_pct"` // the mean speech of the callers in percent of all speech
	Silence    float64 `json:"silence_pct"`     // the mean silence in percent of the conversation
	// Keywords are the counts of the calls that matched each rule,
	// the most first.
	Keywords []KeywordCount `json:"keywords"`
	// Agents are the results of each agent (the peer of the call), the
	// most calls first.
	Agents []AgentSummary `json:"agents"`
	// Flagged are the calls with an alert: an alert rule, or a
	// sentiment under the alert level; at most MaxFlagged, the newest
	// first.
	Flagged []FlaggedCall `json:"flagged"`
}

// KeywordCount is the count of the calls that matched one rule.
type KeywordCount struct {
	Name  string `json:"name"`
	Calls int    `json:"calls"`
}

// AgentSummary is the analytics of the calls of one agent.
type AgentSummary struct {
	Agent      string  `json:"agent"` // for example "sip:201"
	Calls      int     `json:"calls"`
	Sentiment  float64 `json:"sentiment"`       // the mean sentiment of the caller; 0 with no sentiment
	Sentiments int     `json:"sentiment_calls"` // the calls with a caller sentiment
	CallerTalk float64 `json:"caller_talk_pct"`
	Overtalk   int64   `json:"overtalk_ms"` // the mean overtalk of a call
}

// FlaggedCall is one call with an alert.
type FlaggedCall struct {
	ID        int64    `json:"id"`
	CallID    string   `json:"call_id"`
	Src       string   `json:"src"`
	Agent     string   `json:"agent"`
	Queue     string   `json:"queue,omitempty"`
	Sentiment *int     `json:"sentiment,omitempty"` // -100 to 100
	Alerts    []string `json:"alerts"`
	Summary   string   `json:"summary,omitempty"`
}

// MaxFlagged is the most flagged calls in a summary.
const MaxFlagged = 50

// mean adds values and gives their mean.
type mean struct {
	sum float64
	n   int
}

// add adds one value.
func (m *mean) add(v float64) { m.sum, m.n = m.sum+v, m.n+1 }

// value returns the mean; 0 with no values.
func (m mean) value() float64 {
	if m.n == 0 {
		return 0
	}
	return m.sum / float64(m.n)
}

// Summarize makes the summary of analyzed calls.
//
//   - calls: the calls of the period, the newest first.
//   - alertRules: the names of the rules that send an alert.
//   - alertBelow: a sentiment under this value (-1 to 1) flags the
//     call; 0 for none.
func Summarize(calls []store.AnalyzedCall, alertRules []string, alertBelow float64) Summary {
	type agentAcc struct {
		s                AgentSummary
		sent, talk, over mean
	}
	// Empty lists, not null, in JSON.
	out := Summary{Keywords: []KeywordCount{}, Agents: []AgentSummary{}, Flagged: []FlaggedCall{}}
	var (
		sent, talk, sil mean
		keywords        = map[string]int{}
		agents          = map[string]*agentAcc{}
	)
	for _, c := range calls {
		out.Calls++
		if c.Sentiment != nil {
			sent.add(float64(*c.Sentiment) / 100)
		}
		ratio, hasTalk := callerRatio(c.Analysis)
		if hasTalk {
			talk.add(ratio)
			sil.add(silencePct(c.Analysis))
		}
		for name := range c.Keywords {
			keywords[name]++
		}
		if c.Peer != "" {
			a := agents[c.Peer]
			if a == nil {
				a = &agentAcc{s: AgentSummary{Agent: c.Peer}}
				agents[c.Peer] = a
			}
			a.s.Calls++
			if c.CallerSentiment != nil {
				a.sent.add(float64(*c.CallerSentiment) / 100)
			}
			if hasTalk {
				a.talk.add(ratio)
				a.over.add(float64(*c.Overtalk))
			}
		}
		if alerts := callAlerts(c, alertRules, alertBelow); len(alerts) > 0 && len(out.Flagged) < MaxFlagged {
			out.Flagged = append(out.Flagged, FlaggedCall{ID: c.ID, CallID: c.CallID, Src: c.Src, Agent: c.Peer, Queue: c.Queue,
				Sentiment: c.Sentiment, Alerts: alerts, Summary: c.Summary})
		}
	}
	out.Sentiment, out.Sentiments, out.CallerTalk, out.Silence = sent.value(), sent.n, talk.value(), sil.value()
	for _, name := range slices.Sorted(maps.Keys(keywords)) {
		out.Keywords = append(out.Keywords, KeywordCount{Name: name, Calls: keywords[name]})
	}
	slices.SortStableFunc(out.Keywords, func(a, b KeywordCount) int { return cmp.Compare(b.Calls, a.Calls) })
	for _, a := range agents {
		s := a.s
		s.Sentiment, s.Sentiments, s.CallerTalk, s.Overtalk = a.sent.value(), a.sent.n, a.talk.value(), int64(a.over.value())
		out.Agents = append(out.Agents, s)
	}
	slices.SortFunc(out.Agents, func(a, b AgentSummary) int {
		return cmp.Or(cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Agent, b.Agent))
	})
	return out
}

// callerRatio returns the speech of the caller in percent of all
// speech; ok is false when the call has no speech times.
func callerRatio(a store.Analysis) (pct float64, ok bool) {
	if a.TalkCaller == nil || a.TalkAgent == nil || a.Overtalk == nil {
		return 0, false
	}
	all := *a.TalkCaller + *a.TalkAgent
	if all == 0 {
		return 0, false
	}
	return float64(*a.TalkCaller) * 100 / float64(all), true
}

// silencePct returns the silence in percent of the conversation: the
// speech of the two sides without the overtalk, and the silence.
func silencePct(a store.Analysis) float64 {
	if a.Silence == nil {
		return 0
	}
	conv := *a.TalkCaller + *a.TalkAgent - *a.Overtalk + *a.Silence
	if conv <= 0 {
		return 0
	}
	return float64(*a.Silence) * 100 / float64(conv)
}

// callAlerts returns the alerts of a call: the alert rules that
// matched, and "sentiment" for a sentiment under alertBelow.
func callAlerts(c store.AnalyzedCall, alertRules []string, alertBelow float64) []string {
	var out []string
	for _, r := range alertRules {
		if c.Keywords[r] > 0 {
			out = append(out, r)
		}
	}
	if alertBelow != 0 && c.Sentiment != nil && float64(*c.Sentiment)/100 < alertBelow {
		out = append(out, "sentiment")
	}
	return out
}

// AlertRules returns the names of the rules that send an alert.
func (c Config) AlertRules() []string {
	var out []string
	for _, r := range c.Rules {
		if r.Alert {
			out = append(out, r.Name)
		}
	}
	return out
}
