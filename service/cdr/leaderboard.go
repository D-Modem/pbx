package cdr

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
)

// The orders of the leaderboard.
const (
	RankCalls   = "calls"   // the most answered calls first
	RankTalk    = "talk"    // the most talk time first
	RankService = "service" // the best service level first
	RankScore   = "score"   // the best mean survey score first
)

// Ranks are the orders of the leaderboard, in the order of the GUI.
var Ranks = []string{RankCalls, RankTalk, RankService, RankScore}

// Leader is one agent on the leaderboard.
type Leader struct {
	Rank   int    `json:"rank"`
	Member string `json:"member"` // for example "sip:201"
	Name   string `json:"name"`   // the first name and the last initial, for example "Sam K."; the member if not known
	Calls  int    `json:"calls"`  // the answered queue calls
	Talk   int    `json:"talk"`   // all talk, in seconds
	// ServicePct is the answered calls with a wait in the service
	// level of their queue, in percent of the answered calls.
	ServicePct float64 `json:"service_pct"`
	Surveys    int     `json:"surveys"` // the calls with a survey answer
	Score      float64 `json:"score"`   // the mean survey score; 0 with no answers
	// Sentiments is the count of calls with a caller sentiment from
	// the call analytics, and Sentiment is their mean, -1 to 1.
	Sentiments int     `json:"sentiment_calls"`
	Sentiment  float64 `json:"sentiment"`
}

// Team is one call queue on the leaderboard, with its goal.
type Team struct {
	Queue      string  `json:"queue"`
	Calls      int     `json:"calls"` // the answered calls
	ServicePct float64 `json:"service_pct"`
	Surveys    int     `json:"surveys"`
	Score      float64 `json:"score"`
	// GoalCalls is the goal of answered calls in the period: the daily
	// goal times the days; 0 for no goal. GoalScore is the lowest good
	// mean score; 0 for no goal.
	GoalCalls int     `json:"goal_calls"`
	GoalScore float64 `json:"goal_score"`
	// Progress is Calls in percent of GoalCalls, at most 100; 0 with
	// no goal.
	Progress float64 `json:"progress"`
}

// Met tells if the team reached each goal that it has, and has at
// least one goal.
func (t Team) Met() bool {
	if t.GoalCalls == 0 && t.GoalScore == 0 {
		return false
	}
	return t.Calls >= t.GoalCalls && (t.GoalScore == 0 || (t.Surveys > 0 && t.Score >= t.GoalScore))
}

// Board is the leaderboard of one period.
type Board struct {
	Agents []Leader `json:"agents"`
	Teams  []Team   `json:"teams"`
}

// BoardInput is what Leaderboard needs besides the calls.
type BoardInput struct {
	// Levels are the service levels of the queues; a queue that is not
	// in the map has DefaultServiceLevel.
	Levels map[string]time.Duration
	// Goals are the daily goals of the queues; a queue that is not in
	// the map has none.
	Goals map[string]module.TeamGoal
	// Days is the days of the period, for the goals; at least 1.
	Days int
	// Names are the full names of the members, for example
	// {"sip:201": "Sam Kowalski"}.
	Names map[string]string
	// Rank is the order: RankCalls (the default), RankTalk,
	// RankService or RankScore.
	Rank string
}

// stats adds the answered calls of one agent or one team.
type stats struct {
	calls, inService int
	talk             time.Duration
	scores           scoreSum
	sentiment        struct{ n, sum int }
}

// add adds one answered call.
//
//   - level: the service level of the queue of the call.
func (s *stats) add(c store.QueueCall, level time.Duration) {
	s.calls++
	s.talk += c.Talk
	if c.Wait <= level {
		s.inService++
	}
	s.scores.add(c.Score)
	if c.Sentiment != nil {
		s.sentiment.n, s.sentiment.sum = s.sentiment.n+1, s.sentiment.sum+*c.Sentiment
	}
}

// servicePct returns the calls in the service level in percent.
func (s *stats) servicePct() float64 {
	if s.calls == 0 {
		return 0
	}
	return float64(s.inService) * 100 / float64(s.calls)
}

// Leaderboard ranks the agents that answered queue calls, and adds the
// results of each queue against its goal.
//
//   - calls: the queue calls of the period.
//   - in: the service levels, goals, days, names and order.
func Leaderboard(calls []store.QueueCall, in BoardInput) Board {
	agents := map[string]*stats{}
	teams := map[string]*stats{}
	for _, c := range calls {
		if c.Result != "answered" {
			continue
		}
		level, ok := in.Levels[c.Queue]
		if !ok {
			level = DefaultServiceLevel
		}
		team := teams[c.Queue]
		if team == nil {
			team = &stats{}
			teams[c.Queue] = team
		}
		team.add(c, level)
		if c.Member == "" {
			continue
		}
		a := agents[c.Member]
		if a == nil {
			a = &stats{}
			agents[c.Member] = a
		}
		a.add(c, level)
	}
	out := Board{Agents: make([]Leader, 0, len(agents)), Teams: make([]Team, 0, len(teams))}
	for m, s := range agents {
		l := Leader{Member: m, Name: ShortName(in.Names[m], m), Calls: s.calls, Talk: int(s.talk / time.Second),
			ServicePct: s.servicePct(), Surveys: s.scores.n, Score: s.scores.mean(), Sentiments: s.sentiment.n}
		if l.Sentiments > 0 {
			l.Sentiment = float64(s.sentiment.sum) / float64(l.Sentiments) / 100
		}
		out.Agents = append(out.Agents, l)
	}
	slices.SortFunc(out.Agents, leaderOrder(in.Rank))
	for i := range out.Agents {
		out.Agents[i].Rank = i + 1
	}
	// A queue with a goal shows also with no calls.
	for q := range in.Goals {
		if teams[q] == nil {
			teams[q] = &stats{}
		}
	}
	days := max(in.Days, 1)
	for q, s := range teams {
		t := Team{Queue: q, Calls: s.calls, ServicePct: s.servicePct(), Surveys: s.scores.n, Score: s.scores.mean()}
		if g, ok := in.Goals[q]; ok {
			t.GoalCalls, t.GoalScore = g.Calls*days, g.Score
			if t.GoalCalls > 0 {
				t.Progress = min(float64(t.Calls)*100/float64(t.GoalCalls), 100)
			}
		}
		out.Teams = append(out.Teams, t)
	}
	slices.SortFunc(out.Teams, func(a, b Team) int { return cmp.Compare(a.Queue, b.Queue) })
	return out
}

// leaderOrder returns the compare function of an order. The answered
// calls and then the name break a tie.
func leaderOrder(rank string) func(a, b Leader) int {
	var key func(Leader) float64
	switch rank {
	case RankTalk:
		key = func(l Leader) float64 { return float64(l.Talk) }
	case RankService:
		key = func(l Leader) float64 { return l.ServicePct }
	case RankScore:
		key = func(l Leader) float64 { return l.Score } // no answers: 0, the last
	default:
		key = func(l Leader) float64 { return float64(l.Calls) }
	}
	return func(a, b Leader) int {
		return cmp.Or(cmp.Compare(key(b), key(a)), cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Member, b.Member))
	}
}

// ShortName returns the first name and the initial of the last name,
// for example "Sam K." for "Sam Kowalski". A name of one word stays
// as it is.
//
//   - full: the full name; empty if not known.
//   - fallback: the text for no name, for example the member.
func ShortName(full, fallback string) string {
	f := strings.Fields(full)
	switch len(f) {
	case 0:
		return fallback
	case 1:
		return f[0]
	}
	r, _ := utf8.DecodeRuneInString(f[len(f)-1])
	return f[0] + " " + strings.ToUpper(string(r)) + "."
}

// Period returns the start of a leaderboard view and its days to the
// end of today: "today", "week" (from Monday) or "month" (from the
// first day). Another view is "today".
//
//   - now: the time now, in the local time zone of the views.
func Period(view string, now time.Time) (from time.Time, days int) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch view {
	case "week":
		back := (int(today.Weekday()) + 6) % 7 // the days since Monday
		return today.AddDate(0, 0, -back), back + 1
	case "month":
		return today.AddDate(0, 0, 1-today.Day()), today.Day()
	}
	return today, 1
}
