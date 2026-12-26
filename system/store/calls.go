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
	// Summary is the summary of the transcript, and TranscriptState
	// is its state: "", "done", "failed" or "skipped". ListCalls reads
	// them only with CallFilter.Transcripts.
	Summary, TranscriptState string
}

// CallFilter selects the rows of ListCalls. A zero field selects all.
type CallFilter struct {
	From, To    time.Time // started at or after From, and before To
	Number      string    // a part of src, dst or peer
	User        string    // only the calls of this user: src or dst is the user, or peer is "sip:" and the user
	Disposition string    // for example "answered"
	ID          int64     // only the row with this id
	Before      int64     // only rows with a smaller id, for the next page
	Limit       int       // the most rows; default 50
	Transcripts bool      // read the summaries; the database must be at TranscriptVersion
}

// TranscriptVersion is the migration that adds the transcripts of the
// call records.
const TranscriptVersion = 14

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
	if f.User != "" {
		where = append(where, userCond)
		args = append(args, f.User, f.User, "sip:"+f.User)
	}
	if f.Before > 0 {
		add("c.id < ?", f.Before)
	}
	if f.ID > 0 {
		add("c.id = ?", f.ID)
	}
	if f.Number != "" {
		like := "%" + likeEscape(f.Number) + "%"
		where = append(where, `(c.src LIKE ? ESCAPE '!' OR c.dst LIKE ? ESCAPE '!' OR c.peer LIKE ? ESCAPE '!')`)
		args = append(args, like, like, like)
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	columns := callColumns
	if f.Transcripts {
		columns = append(columns[:len(columns):len(columns)], transcriptColumns...)
	}
	cols := make([]string, len(columns))
	for i, c := range columns {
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
		r, err := scanCall(rows, f.Transcripts)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// userCond selects the calls of one user: the arguments are the user,
// the user, and "sip:" and the user.
const userCond = "(c.src = ? OR c.dst = ? OR c.peer = ?)"

// CallRecording returns the file of the recording of a call record.
//
//   - tenant: the tenant of the record.
//   - id: the id of the record.
//   - user: only a call of this user, as CallFilter.User; "" for all.
//
// It returns ErrNotFound if the record does not exist, is not a call of
// the user, or has no recording.
func (s *Store) CallRecording(ctx context.Context, tenant, id int64, user string) (string, error) {
	q := "SELECT c." + s.Dialect.Quote("recording") + " FROM " + s.Dialect.Quote("pbx_cdr") + " c WHERE c.id = ? AND c.tenant_id = ?"
	args := []any{id, tenant}
	if user != "" {
		q += " AND " + userCond
		args = append(args, user, user, "sip:"+user)
	}
	var path sql.NullString
	err := s.QueryRow(ctx, q, args...).Scan(&path)
	if err == sql.ErrNoRows || err == nil && path.String == "" {
		return "", ErrNotFound
	}
	return path.String, err
}

// transcriptColumns are the columns after callColumns with
// CallFilter.Transcripts.
var transcriptColumns = []string{"c.summary", "c.transcript_state"}

// CallTranscript returns the transcript and the summary of a call
// record.
//
//   - tenant: the tenant of the record.
//   - id: the id of the record.
//   - user: only a call of this user, as CallFilter.User; "" for all.
//
// It returns ErrNotFound if the record does not exist, is not a call of
// the user, or has no transcript.
func (s *Store) CallTranscript(ctx context.Context, tenant, id int64, user string) (transcript, summary string, err error) {
	d := s.Dialect
	q := "SELECT c." + d.Quote("transcript") + ", c." + d.Quote("summary") + " FROM " + d.Quote("pbx_cdr") + " c WHERE c.id = ? AND c.tenant_id = ?"
	args := []any{id, tenant}
	if user != "" {
		q += " AND " + userCond
		args = append(args, user, user, "sip:"+user)
	}
	var t, sum sql.NullString
	err = s.QueryRow(ctx, q, args...).Scan(&t, &sum)
	if err == sql.ErrNoRows || err == nil && t.String == "" {
		return "", "", ErrNotFound
	}
	return t.String, sum.String, err
}

// PendingRecording is a call record with a recording and no transcript.
type PendingRecording struct {
	ID              int64
	CallID          string
	Src, Dst, Peer  string
	Recording       string
	Answered, Ended time.Time // zero if not known
}

// PendingRecordings returns the call records of a tenant that have a
// recording and no transcript state, the oldest first.
//
//   - since: only the calls that started at this time or later.
//   - limit: the most rows.
func (s *Store) PendingRecordings(ctx context.Context, tenant int64, since time.Time, limit int) ([]PendingRecording, error) {
	d := s.Dialect
	c := func(name string) string { return d.Quote(name) }
	q := "SELECT " + strings.Join([]string{c("id"), c("call_id"), c("src"), c("dst"), c("peer"), c("recording"), c("answered"), c("ended")}, ", ") +
		" FROM " + c("pbx_cdr") + " WHERE " + c("tenant_id") + " = ? AND " + c("started") + " >= ? AND " +
		c("recording") + " IS NOT NULL AND " + c("transcript_state") + " IS NULL ORDER BY " + c("id")
	rows, err := s.Query(ctx, q, tenant, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingRecording
	for len(out) < limit && rows.Next() {
		var (
			p               PendingRecording
			peer            sql.NullString
			answered, ended sql.NullTime
		)
		if err := rows.Scan(&p.ID, &p.CallID, &p.Src, &p.Dst, &peer, &p.Recording, &answered, &ended); err != nil {
			return nil, err
		}
		p.Peer, p.Answered, p.Ended = peer.String, answered.Time, ended.Time
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetTranscript stores the transcript, the summary and the state of a
// call record.
//
//   - state: "done", "failed" or "skipped".
func (s *Store) SetTranscript(ctx context.Context, id int64, state, transcript, summary string) error {
	d := s.Dialect
	q := "UPDATE " + d.Quote("pbx_cdr") + " SET " + d.Quote("transcript_state") + " = ?, " + d.Quote("transcript") + " = ?, " +
		d.Quote("summary") + " = ? WHERE " + d.Quote("id") + " = ?"
	_, err := s.Exec(ctx, q, state, nullText(transcript), nullText(summary), id)
	return err
}

// nullText is NULL for an empty string.
func nullText(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }

// scanCall reads one row of callColumns, and of transcriptColumns when
// transcripts is true.
func scanCall(rows *sql.Rows, transcripts bool) (CallRow, error) {
	var (
		r                      CallRow
		answered, ended        sql.NullTime
		trunk, peer, recording sql.NullString
		mos, peerMOS           sql.NullInt64
		summary, state         sql.NullString
	)
	dest := []any{&r.ID, &r.CallID, &r.Started, &answered, &ended, &r.Src, &r.Dst, &trunk, &peer,
		&r.Disposition, &r.Cause, &r.Mode, &recording, &mos, &peerMOS}
	if transcripts {
		dest = append(dest, &summary, &state)
	}
	err := rows.Scan(dest...)
	r.Answered, r.Ended = answered.Time, ended.Time
	r.Trunk, r.Peer, r.Recording = trunk.String, peer.String, recording.String
	r.Summary, r.TranscriptState = summary.String, state.String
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
