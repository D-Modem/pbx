package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// CallRow is one call record of the table pbx_cdr, for the call history
// of the GUI.
type CallRow struct {
	ID          int64
	CallID      string
	Started     time.Time
	Answered    time.Time // zero if the call was not answered
	Ended       time.Time // zero if not known
	Src, Dst    string
	Trunk       string // the name of the trunk; empty for none
	Peer        string // the target that answered; empty for none
	Disposition string
	Cause       int
	Mode        string
	Recording   string // the file of the recording; empty for none
	// MOS and PeerMOS are the estimated MOS of the two legs; 0 if not
	// known.
	MOS, PeerMOS float64
}

// CallFilter selects the rows of ListCalls. A zero field selects all.
type CallFilter struct {
	From, To    time.Time // started at or after From, and before To
	Number      string    // a part of src, dst or peer
	Disposition string    // for example "answered"
	Before      int64     // only rows with a smaller id, for the next page
	Limit       int       // the most rows; default 50
}

// callColumns are the columns that ListCalls reads, in the order of
// scanCall. "c." is the call record and "t." the trunk.
var callColumns = []string{
	"c.id", "c.call_id", "c.started", "c.answered", "c.ended", "c.src", "c.dst", "t.name", "c.peer",
	"c.disposition", "c.cause", "c.mode", "c.recording", "c.mos", "c.peer_mos",
}

// ListCalls returns the call records of a tenant that agree with the
// filter, the newest first. Paging uses the id and not OFFSET, because
// all databases agree on it and it stays fast on a large table.
//
//   - tenant: the tenant of the records.
//   - f: the filter.
func (s *Store) ListCalls(ctx context.Context, tenant int64, f CallFilter) ([]CallRow, error) {
	d := s.Dialect
	where := []string{"c.tenant_id = ?"}
	args := []any{tenant}
	add := func(cond string, v any) {
		where = append(where, cond)
		args = append(args, v)
	}
	if !f.From.IsZero() {
		add("c.started >= ?", f.From.UTC())
	}
	if !f.To.IsZero() {
		add("c.started < ?", f.To.UTC())
	}
	if f.Disposition != "" {
		add("c.disposition = ?", f.Disposition)
	}
	if f.Before > 0 {
		add("c.id < ?", f.Before)
	}
	if f.Number != "" {
		like := "%" + likeEscape(f.Number) + "%"
		where = append(where, `(c.src LIKE ? ESCAPE '!' OR c.dst LIKE ? ESCAPE '!' OR c.peer LIKE ? ESCAPE '!')`)
		args = append(args, like, like, like)
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	cols := make([]string, len(callColumns))
	for i, c := range callColumns {
		table, name, _ := strings.Cut(c, ".")
		cols[i] = table + "." + d.Quote(name)
	}
	q := "SELECT " + strings.Join(cols, ", ") + " FROM " + d.Quote("pbx_cdr") + " c LEFT JOIN " + d.Quote("pbx_trunks") +
		" t ON t.id = c.trunk_id WHERE " + strings.Join(where, " AND ") + " ORDER BY c.id DESC"
	rows, err := s.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// The query has no LIMIT, because the syntax is not the same in all
	// databases: the loop stops at the limit, and Close ends the query.
	var out []CallRow
	for len(out) < f.Limit && rows.Next() {
		r, err := scanCall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CallRecording returns the file of the recording of a call record.
//
//   - tenant: the tenant of the record.
//   - id: the id of the record.
//
// It returns ErrNotFound if the record does not exist or has no
// recording.
func (s *Store) CallRecording(ctx context.Context, tenant, id int64) (string, error) {
	var path sql.NullString
	err := s.QueryRow(ctx, "SELECT "+s.Dialect.Quote("recording")+" FROM "+s.Dialect.Quote("pbx_cdr")+" WHERE id = ? AND tenant_id = ?", id, tenant).Scan(&path)
	if err == sql.ErrNoRows || err == nil && path.String == "" {
		return "", ErrNotFound
	}
	return path.String, err
}

// scanCall reads one row of callColumns.
func scanCall(rows *sql.Rows) (CallRow, error) {
	var (
		r                      CallRow
		answered, ended        sql.NullTime
		trunk, peer, recording sql.NullString
		mos, peerMOS           sql.NullInt64
	)
	err := rows.Scan(&r.ID, &r.CallID, &r.Started, &answered, &ended, &r.Src, &r.Dst, &trunk, &peer,
		&r.Disposition, &r.Cause, &r.Mode, &recording, &mos, &peerMOS)
	r.Answered, r.Ended = answered.Time, ended.Time
	r.Trunk, r.Peer, r.Recording = trunk.String, peer.String, recording.String
	// The database keeps the MOS times 100.
	r.MOS, r.PeerMOS = float64(mos.Int64)/100, float64(peerMOS.Int64)/100
	return r, err
}

// likeEscape escapes the wildcards of LIKE in a user value, with "!" as
// the escape character. A backslash is not portable: MySQL also reads it
// as an escape in the string literal.
func likeEscape(s string) string {
	return strings.NewReplacer(`!`, `!!`, `%`, `!%`, `_`, `!_`).Replace(s)
}
