package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// AnalyticsVersion is the migration that adds the call analytics
// columns of the call records.
const AnalyticsVersion = 19

// PendingAnalysis is a call record with a transcript and no analysis.
type PendingAnalysis struct {
	ID              int64
	CallID          string
	Src, Dst, Peer  string
	Queue           string // the call queue; empty if none
	Recording       string
	Transcript      string
	Started         time.Time
	Answered, Ended time.Time // zero if not known
}

// Analysis is the analysis of one call record. A nil pointer is not
// known.
type Analysis struct {
	State string // "done", "failed" or "skipped"
	// Sentiment, CallerSentiment and AgentSentiment are from -100
	// (negative) to 100 (positive).
	Sentiment, CallerSentiment, AgentSentiment *int
	// The speech times of the recording, in ms.
	TalkCaller, TalkAgent, Silence, LongestSilence, Overtalk *int64
	Keywords                                                 map[string]int // the rules that matched, by name
	Topics                                                   []string
}

// PendingAnalyses returns the call records of a tenant that have a
// transcript and no analysis, the oldest first.
//
//   - since: only the calls that started at this time or later.
//   - limit: the most rows.
func (s *Store) PendingAnalyses(ctx context.Context, tenant int64, since time.Time, limit int) ([]PendingAnalysis, error) {
	d := s.Dialect
	c := func(name string) string { return d.Quote(name) }
	cols := []string{c("id"), c("call_id"), c("src"), c("dst"), c("peer"), c("queue"), c("recording"), c("transcript"), c("started"), c("answered"), c("ended")}
	q := "SELECT " + strings.Join(cols, ", ") + " FROM " + c("pbx_cdr") + " WHERE " + c("tenant_id") + " = ? AND " +
		c("started") + " >= ? AND " + c("transcript_state") + " = 'done' AND " + c("analytics_state") + " IS NULL ORDER BY " + c("id")
	rows, err := s.Query(ctx, q, tenant, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingAnalysis
	for len(out) < limit && rows.Next() {
		var (
			p                            PendingAnalysis
			peer, queue, rec, transcript sql.NullString
			answered, ended              sql.NullTime
		)
		if err := rows.Scan(&p.ID, &p.CallID, &p.Src, &p.Dst, &peer, &queue, &rec, &transcript, &p.Started, &answered, &ended); err != nil {
			return nil, err
		}
		p.Peer, p.Queue, p.Recording, p.Transcript = peer.String, queue.String, rec.String, transcript.String
		p.Answered, p.Ended = answered.Time, ended.Time
		out = append(out, p)
	}
	return out, rows.Err()
}

// analysisColumns are the columns of an analysis, in the order of
// Analysis.args.
var analysisColumns = []string{"analytics_state", "sentiment", "caller_sentiment", "agent_sentiment", "talk_caller_ms", "talk_agent_ms",
	"silence_ms", "longest_silence_ms", "overtalk_ms", "keywords", "topics"}

// args returns the values of the analysis columns.
func (a Analysis) args() []any {
	var kw any
	if len(a.Keywords) > 0 {
		b, _ := json.Marshal(a.Keywords)
		kw = string(b)
	}
	return []any{a.State, nullInt(a.Sentiment), nullInt(a.CallerSentiment), nullInt(a.AgentSentiment),
		nullInt64(a.TalkCaller), nullInt64(a.TalkAgent), nullInt64(a.Silence), nullInt64(a.LongestSilence), nullInt64(a.Overtalk),
		kw, nullText(strings.Join(a.Topics, "\n"))}
}

// nullInt returns the value of a pointer, or nil.
func nullInt(p *int) any {
	if p == nil {
		return nil
	}
	return int64(*p)
}

// nullInt64 returns the value of a pointer, or nil.
func nullInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// SetAnalysis stores the analysis of a call record.
func (s *Store) SetAnalysis(ctx context.Context, id int64, a Analysis) error {
	d := s.Dialect
	set := make([]string, len(analysisColumns))
	for i, c := range analysisColumns {
		set[i] = d.Quote(c) + " = ?"
	}
	q := "UPDATE " + d.Quote("pbx_cdr") + " SET " + strings.Join(set, ", ") + " WHERE " + d.Quote("id") + " = ?"
	_, err := s.Exec(ctx, q, append(a.args(), id)...)
	return err
}

// AnalyzedCall is one call record with an analysis, for the reports.
type AnalyzedCall struct {
	ID       int64
	CallID   string
	Started  time.Time
	Src, Dst string
	Peer     string // the target that answered, for example "sip:201"
	Queue    string
	Summary  string
	Score    int // the survey score times 100; 0 for none
	Analysis
}

// AnalyzedCalls returns the analyzed call records of a tenant that
// started at or after from and before to, the newest first.
func (s *Store) AnalyzedCalls(ctx context.Context, tenant int64, from, to time.Time) ([]AnalyzedCall, error) {
	d := s.Dialect
	cols := append([]string{"id", "call_id", "started", "src", "dst", "peer", "queue", "summary", "survey_score"}, analysisColumns...)
	for i, c := range cols {
		cols[i] = d.Quote(c)
	}
	q := "SELECT " + strings.Join(cols, ", ") + " FROM " + d.Quote("pbx_cdr") + " WHERE " + d.Quote("tenant_id") + " = ? AND " +
		d.Quote("analytics_state") + " = 'done' AND " + d.Quote("started") + " >= ? AND " + d.Quote("started") + " < ? ORDER BY " + d.Quote("id") + " DESC"
	rows, err := s.Query(ctx, q, tenant, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AnalyzedCall
	for rows.Next() {
		var (
			c                                       AnalyzedCall
			peer, queue, summary, kw, topics, state sql.NullString
			score, sent, csent, asent               sql.NullInt64
			talkC, talkA, sil, longest, over        sql.NullInt64
		)
		if err := rows.Scan(&c.ID, &c.CallID, &c.Started, &c.Src, &c.Dst, &peer, &queue, &summary, &score,
			&state, &sent, &csent, &asent, &talkC, &talkA, &sil, &longest, &over, &kw, &topics); err != nil {
			return nil, err
		}
		c.Peer, c.Queue, c.Summary, c.Score, c.State = peer.String, queue.String, summary.String, int(score.Int64), state.String
		c.Sentiment, c.CallerSentiment, c.AgentSentiment = intPtr(sent), intPtr(csent), intPtr(asent)
		c.TalkCaller, c.TalkAgent, c.Silence, c.LongestSilence, c.Overtalk = int64Ptr(talkC), int64Ptr(talkA), int64Ptr(sil), int64Ptr(longest), int64Ptr(over)
		if kw.Valid {
			json.Unmarshal([]byte(kw.String), &c.Keywords)
		}
		if topics.String != "" {
			c.Topics = strings.Split(topics.String, "\n")
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// intPtr returns a pointer to a valid value, or nil.
func intPtr(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

// int64Ptr returns a pointer to a valid value, or nil.
func int64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}
