package cdr

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/D-Modem/pbx/system/store"
)

// QueueStats are the statistics of one call queue in a period.
type QueueStats struct {
	Queue     string `json:"queue"`
	Calls     int    `json:"calls"`     // all calls that came to the queue
	Answered  int    `json:"answered"`  // a member answered
	Abandoned int    `json:"abandoned"` // the caller hung up while it waited
	Timeout   int    `json:"timeout"`   // the wait was over, or the queue had no members
	Full      int    `json:"full"`      // the queue was full
	Callback  int    `json:"callback"`  // the caller asked for a callback
	// InService is the answered calls with a wait of ServiceLevel or
	// less.
	InService int `json:"in_service"`
	// ServicePct is InService in percent of the calls that did not ask
	// for a callback; 0 with no such calls.
	ServicePct float64 `json:"service_pct"`
	AvgWait    int     `json:"avg_wait"` // the average wait of the answered calls, in seconds
	MaxWait    int     `json:"max_wait"` // the longest wait of all calls, in seconds
	AvgTalk    int     `json:"avg_talk"` // the average talk of the answered calls, in seconds
	// Surveys is the count of calls with a survey answer, and Score
	// is the mean of their scores; 0 with no answers.
	Surveys int     `json:"surveys"`
	Score   float64 `json:"score"`
	// Agents are the members that answered calls, sorted by calls.
	Agents []AgentStats `json:"agents"`
}

// AgentStats are the statistics of one member of a queue in a period.
type AgentStats struct {
	Member  string `json:"member"`
	Calls   int    `json:"calls"`
	Talk    int    `json:"talk"`     // all talk, in seconds
	AvgTalk int    `json:"avg_talk"` // the average talk, in seconds
	// Surveys is the count of calls with a survey answer, and Score
	// is the mean of their scores; 0 with no answers.
	Surveys int     `json:"surveys"`
	Score   float64 `json:"score"`
}

// scoreSum adds the survey scores of calls: the count and the sum of
// the scores times 100.
type scoreSum struct{ n, sum int }

// add adds the score of one call; 0 is no answer.
func (s *scoreSum) add(score int) {
	if score > 0 {
		s.n, s.sum = s.n+1, s.sum+score
	}
}

// mean returns the mean score; 0 with no answers.
func (s scoreSum) mean() float64 {
	if s.n == 0 {
		return 0
	}
	return float64(s.sum) / float64(s.n) / 100
}

// DefaultServiceLevel is the wait that counts as good service when the
// configuration sets none.
const DefaultServiceLevel = 20 * time.Second

// QueueReport makes the statistics of each queue from its calls,
// sorted by queue.
//
//   - calls: the queue calls of the period.
//   - level: the longest wait of an answer in good service.
func QueueReport(calls []store.QueueCall, level time.Duration) []QueueStats {
	type acc struct {
		s               QueueStats
		wait, talk      time.Duration
		agents          map[string]*AgentStats
		agentTalk       map[string]time.Duration
		serviceableCall int
		scores          scoreSum
		agentScores     map[string]*scoreSum
	}
	byQueue := map[string]*acc{}
	for _, c := range calls {
		a := byQueue[c.Queue]
		if a == nil {
			a = &acc{s: QueueStats{Queue: c.Queue}, agents: map[string]*AgentStats{}, agentTalk: map[string]time.Duration{},
				agentScores: map[string]*scoreSum{}}
			byQueue[c.Queue] = a
		}
		a.s.Calls++
		a.s.MaxWait = max(a.s.MaxWait, int(c.Wait/time.Second))
		if c.Result != "callback" {
			a.serviceableCall++
		}
		switch c.Result {
		case "answered":
			a.s.Answered++
			a.wait += c.Wait
			a.talk += c.Talk
			if c.Wait <= level {
				a.s.InService++
			}
			if c.Member != "" {
				ag := a.agents[c.Member]
				if ag == nil {
					ag = &AgentStats{Member: c.Member}
					a.agents[c.Member] = ag
				}
				ag.Calls++
				a.agentTalk[c.Member] += c.Talk
				if a.agentScores[c.Member] == nil {
					a.agentScores[c.Member] = &scoreSum{}
				}
				a.agentScores[c.Member].add(c.Score)
			}
			a.scores.add(c.Score)
		case "abandoned":
			a.s.Abandoned++
		case "timeout":
			a.s.Timeout++
		case "full":
			a.s.Full++
		case "callback":
			a.s.Callback++
		}
	}
	out := make([]QueueStats, 0, len(byQueue))
	for _, a := range byQueue {
		s := a.s
		if s.Answered > 0 {
			s.AvgWait = int(a.wait / time.Duration(s.Answered) / time.Second)
			s.AvgTalk = int(a.talk / time.Duration(s.Answered) / time.Second)
		}
		if a.serviceableCall > 0 {
			s.ServicePct = float64(s.InService) * 100 / float64(a.serviceableCall)
		}
		s.Surveys, s.Score = a.scores.n, a.scores.mean()
		for m, ag := range a.agents {
			ag.Talk = int(a.agentTalk[m] / time.Second)
			ag.AvgTalk = ag.Talk / ag.Calls
			ag.Surveys, ag.Score = a.agentScores[m].n, a.agentScores[m].mean()
			s.Agents = append(s.Agents, *ag)
		}
		slices.SortFunc(s.Agents, func(x, y AgentStats) int {
			return cmp.Or(cmp.Compare(y.Calls, x.Calls), cmp.Compare(x.Member, y.Member))
		})
		out = append(out, s)
	}
	slices.SortFunc(out, func(x, y QueueStats) int { return cmp.Compare(x.Queue, y.Queue) })
	return out
}

// ReportText writes the statistics as plain text, for an email.
//
//   - from, to: the period, for the title.
//   - level: the service level, for the title of its column.
func ReportText(stats []QueueStats, from, to time.Time, level time.Duration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Call queues from %s to %s\n\n", from.Format("2006-01-02 15:04"), to.Format("2006-01-02 15:04"))
	if len(stats) == 0 {
		b.WriteString("No queue calls.\n")
		return b.String()
	}
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Queue\tCalls\tAnswered\tAbandoned\tTimeout\tCallback\tIn %ds\tAvg wait\tMax wait\tAvg talk\tScore\n", int(level/time.Second))
	for _, s := range stats {
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%.0f%%\t%s\t%s\t%s\t%s\n", s.Queue, s.Calls, s.Answered, s.Abandoned,
			s.Timeout+s.Full, s.Callback, s.ServicePct, clock(s.AvgWait), clock(s.MaxWait), clock(s.AvgTalk), scoreText(s.Score, s.Surveys))
	}
	tw.Flush()
	for _, s := range stats {
		if len(s.Agents) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\nMembers of %s\n", s.Queue)
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "Member\tCalls\tTalk\tAvg talk\tScore")
		for _, a := range s.Agents {
			fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\n", a.Member, a.Calls, clock(a.Talk), clock(a.AvgTalk), scoreText(a.Score, a.Surveys))
		}
		tw.Flush()
	}
	return b.String()
}

// scoreText writes a mean survey score and its count, for example
// "4.5 (12)"; "-" with no answers.
func scoreText(score float64, n int) string {
	if n == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f (%d)", score, n)
}

// clock writes seconds as m:ss, or h:mm:ss from one hour.
func clock(sec int) string {
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}
