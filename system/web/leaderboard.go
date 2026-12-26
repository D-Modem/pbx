package web

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/cdr"
)

// boardTTL is the time that the wallboard keeps a leaderboard. Each
// screen loads the wallboard every 5 seconds; the query of a month is
// done once for all screens.
const boardTTL = 30 * time.Second

// leaderPeriod is one period of the leaderboard.
type leaderPeriod struct{ Key, Label string }

// boardViews are the periods of the leaderboard, in the order of the
// GUI. The keys are the views of cdr.Period.
var boardViews = []leaderPeriod{{"today", "Today"}, {"week", "This week"}, {"month", "This month"}}

// leaderView is the leaderboard part of the wallboard.
type leaderView struct {
	cdr.Board
	View  string // "today", "week" or "month"
	Rank  string // the order, one of cdr.Ranks
	Views []leaderPeriod
	Ranks []string
	Query url.Values // the query of the wallboard, for the links
}

// Link returns the address of the wallboard with another view or
// order, and the same key.
//
//   - name: "board" or "rank".
//   - value: the new value.
func (v leaderView) Link(name, value string) string {
	q := url.Values{}
	for k, vs := range v.Query {
		q[k] = slices.Clone(vs)
	}
	q.Set(name, value)
	return "/wallboard?" + q.Encode()
}

// boardEntry is one leaderboard in the cache.
type boardEntry struct {
	board cdr.Board
	at    time.Time
}

// boardCache keeps the leaderboards by view and order.
type boardCache struct {
	mu      sync.Mutex
	entries map[string]boardEntry
}

// get returns a leaderboard that is younger than boardTTL, or makes it.
//
//   - key: the view and the order.
//   - now: the time now.
//   - make: makes the leaderboard.
func (c *boardCache) get(key string, now time.Time, make func() (cdr.Board, error)) (cdr.Board, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && now.Sub(e.at) < boardTTL {
		return e.board, nil
	}
	b, err := make()
	if err != nil {
		return b, err
	}
	if c.entries == nil {
		c.entries = map[string]boardEntry{}
	}
	c.entries[key] = boardEntry{board: b, at: now}
	return b, nil
}

// leaderboard returns the leaderboard of the wallboard, or nil when
// the GUI has no queues or no call records in the database.
//
//   - q: the query of the wallboard: "board" (the view) and "rank".
func (s *Server) leaderboard(ctx context.Context, q url.Values) *leaderView {
	if s.deps.Queues == nil || !s.deps.History {
		return nil
	}
	v := &leaderView{View: q.Get("board"), Rank: q.Get("rank"), Views: boardViews, Ranks: cdr.Ranks, Query: q}
	if !slices.ContainsFunc(boardViews, func(b leaderPeriod) bool { return b.Key == v.View }) {
		v.View = boardViews[0].Key
	}
	if !slices.Contains(cdr.Ranks, v.Rank) {
		v.Rank = cdr.RankCalls
	}
	now := time.Now()
	b, err := s.boards.get(v.View+"/"+v.Rank, now, func() (cdr.Board, error) {
		from, days := cdr.Period(v.View, now)
		calls, err := s.deps.Store.QueueCalls(ctx, s.deps.Tenant, from, now.Add(time.Minute))
		if err != nil {
			return cdr.Board{}, err
		}
		in := cdr.BoardInput{Levels: map[string]time.Duration{}, Goals: map[string]module.TeamGoal{}, Days: days, Rank: v.Rank,
			Names: s.memberNames(ctx)}
		for _, qu := range s.deps.Queues.Queues() {
			if qu.Seconds > 0 {
				in.Levels[qu.Name] = time.Duration(qu.Seconds) * time.Second
			}
			if qu.Goal != nil {
				in.Goals[qu.Name] = *qu.Goal
			}
		}
		return cdr.Leaderboard(calls, in), nil
	})
	if err != nil {
		s.deps.Log.Error("web: leaderboard", "err", err)
		return nil
	}
	v.Board = b
	return v
}

// memberNames returns the names of the extensions by queue member: the
// SIP user and the number, each as "sip:" and the user.
func (s *Server) memberNames(ctx context.Context) map[string]string {
	exts, err := s.deps.Store.ListExtensions(ctx, s.deps.Tenant)
	if err != nil {
		s.deps.Log.Warn("web: leaderboard names", "err", err)
	}
	out := make(map[string]string, 2*len(exts))
	for _, e := range exts {
		if strings.TrimSpace(e.Name) == "" {
			continue
		}
		for _, u := range []string{e.Number, e.SIPUser} {
			if u != "" {
				out["sip:"+u] = e.Name
			}
		}
	}
	return out
}
