package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// QueueCall is one call of a call queue, for the queue reports.
type QueueCall struct {
	Queue  string        // the call queue
	Result string        // how the wait ended: answered, abandoned, timeout, full or callback
	Member string        // the member that answered, for example "sip:201"; empty if none
	Wait   time.Duration // the time from the start of the wait to its end
	// Talk is the time from the answer of the member to the end of the
	// call; 0 if no member answered.
	Talk time.Duration
}

// QueueCalls returns the queue calls of a tenant that started at or
// after from and before to.
func (s *Store) QueueCalls(ctx context.Context, tenant int64, from, to time.Time) ([]QueueCall, error) {
	d := s.Dialect
	cols := []string{"queue", "queue_result", "peer", "queue_wait", "answered", "ended"}
	for i, c := range cols {
		cols[i] = d.Quote(c)
	}
	q := "SELECT " + strings.Join(cols, ", ") + " FROM " + d.Quote("pbx_cdr") +
		" WHERE " + d.Quote("tenant_id") + " = ? AND " + d.Quote("queue") + " IS NOT NULL AND " +
		d.Quote("started") + " >= ? AND " + d.Quote("started") + " < ?"
	rows, err := s.Query(ctx, q, tenant, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QueueCall
	for rows.Next() {
		var (
			c               QueueCall
			result, peer    sql.NullString
			wait            sql.NullInt64
			answered, ended sql.NullTime
		)
		if err := rows.Scan(&c.Queue, &result, &peer, &wait, &answered, &ended); err != nil {
			return nil, err
		}
		c.Result, c.Wait = result.String, time.Duration(wait.Int64)*time.Second
		if c.Result == "answered" {
			c.Member = peer.String
			// The queue answers the caller at the start of the wait,
			// so the talk is the rest of the answered time.
			if answered.Valid && ended.Valid {
				c.Talk = max(ended.Time.Sub(answered.Time)-c.Wait, 0)
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
