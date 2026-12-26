package cdr

import (
	"context"
	"database/sql"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
)

// Version is the lowest migration of the store that StoreSink needs.
const Version = 18

// storeColumns are the columns that StoreSink writes in pbx_cdr.
var storeColumns = []string{
	"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "trunk_id",
	"disposition", "cause", "mode", "bytes_in", "bytes_out", "context", "app", "peer", "recording",
	"rtp_received", "rtp_lost", "jitter_ms", "mos", "peer_rtp_received", "peer_rtp_lost", "peer_jitter_ms", "peer_mos",
	"account", "queue", "queue_result", "queue_wait",
	"modem_modulation", "modem_rx_rate", "modem_tx_rate", "modem_protocol", "modem_compression", "modem_handshake_ms", "modem_reason",
	"survey", "survey_score", "survey_member",
}

// StoreSink writes records to the table pbx_cdr.
type StoreSink struct {
	st     *store.Store
	tenant int64
	close  func() error // closes the store; nil leaves it open
	// stopReports stops the daily queue reports; nil if none run.
	stopReports func()

	mu       sync.Mutex
	trunks   map[string]int64 // trunk name to ID
	loadedAt time.Time
}

// NewStoreSink makes a sink for a store.
//
//   - tenant: the tenant of the records.
//   - closeStore: closes the store at Close; nil leaves it open.
func NewStoreSink(st *store.Store, tenant int64, closeStore func() error) *StoreSink {
	return &StoreSink{st: st, tenant: tenant, close: closeStore}
}

// Write inserts a batch in one transaction.
func (s *StoreSink) Write(ctx context.Context, recs []module.CallRecord) error {
	// Make all the values first: the trunk lookup must not run in the
	// transaction, because SQLite has only one connection.
	args := make([][]any, len(recs))
	for i, r := range recs {
		args[i] = s.args(ctx, r)
	}
	tx, err := s.st.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, s.insertSQL())
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, a := range args {
		if _, err := stmt.ExecContext(ctx, a...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// insertSQL returns the INSERT statement in the dialect of the store.
func (s *StoreSink) insertSQL() string {
	d := s.st.Dialect
	cols := make([]string, len(storeColumns))
	marks := make([]string, len(storeColumns))
	for i, c := range storeColumns {
		cols[i], marks[i] = d.Quote(c), "?"
	}
	return d.Rebind("INSERT INTO " + d.Quote("pbx_cdr") + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(marks, ", ") + ")")
}

// args returns the values of a record, in the order of storeColumns.
func (s *StoreSink) args(ctx context.Context, r module.CallRecord) []any {
	var trunk any
	if id, ok := s.trunkID(ctx, trunkOf(r)); ok {
		trunk = id
	}
	a := []any{
		s.tenant, r.ID, r.Started.UTC(), nullTime(r.Answered), r.Ended.UTC(), r.Src, r.Dst, trunk,
		r.Disposition, r.Cause, r.Mode, r.Modem.BytesIn, r.Modem.BytesOut,
		nullString(r.Context), nullString(r.App), nullString(r.Peer), nullString(r.Recording),
	}
	a = append(a, append(qualityArgs(r.Quality), qualityArgs(r.PeerQuality)...)...)
	a = append(a, nullString(r.Account), nullString(r.Queue), nullString(r.QueueResult))
	if r.Queue == "" {
		a = append(a, nil)
	} else {
		a = append(a, int64(r.QueueWait/time.Second))
	}
	a = append(a, modemArgs(r.Modem)...)
	return append(a, surveyArgs(r.Survey)...)
}

// surveyArgs returns the values of the survey columns: all NULL for a
// call with no survey, and a NULL score when no question has an answer.
func surveyArgs(s module.SurveyNote) []any {
	if !s.Known() {
		return []any{nil, nil, nil}
	}
	keys := make([]string, len(s.Scores))
	for i, v := range s.Scores {
		keys[i] = strconv.Itoa(v)
	}
	var score any
	if m, ok := s.Mean(); ok {
		score = int64(math.Round(m * 100))
	}
	return []any{strings.Join(keys, ","), score, nullString(s.Member)}
}

// modemArgs returns the values of the modem columns: all NULL for a
// call that is not a modem call.
func modemArgs(m module.ModemNote) []any {
	if !m.Known() {
		return []any{nil, nil, nil, nil, nil, nil, nil}
	}
	return []any{m.Modulation, int64(m.RxRate), int64(m.TxRate), nullString(m.Protocol), nullString(m.Compression),
		int64(m.Handshake / time.Millisecond), m.Reason}
}

// qualityArgs returns the values of the quality columns of one leg:
// all NULL if not known, and a NULL MOS for a data call.
func qualityArgs(q module.MediaQuality) []any {
	if !q.Known() {
		return []any{nil, nil, nil, nil}
	}
	var mos any
	if q.MOS > 0 {
		mos = int64(math.Round(q.MOS * 100))
	}
	return []any{int64(q.Received), q.Lost, int64(q.Jitter / time.Millisecond), mos}
}

// trunkOf returns the trunk of a call: the trunk of an incoming call,
// or the trunk in the peer target ("sip:number@trunk").
func trunkOf(r module.CallRecord) string {
	if r.Trunk != "" {
		return r.Trunk
	}
	if _, host, ok := strings.Cut(r.Peer, "@"); ok {
		return host
	}
	return ""
}

// trunkID returns the ID of a trunk by name. It reads the trunks
// again at most once a minute, when a name is not known.
func (s *StoreSink) trunkID(ctx context.Context, name string) (int64, bool) {
	if name == "" {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.trunks[name]; ok {
		return id, true
	}
	if time.Since(s.loadedAt) < time.Minute {
		return 0, false
	}
	s.loadedAt = time.Now()
	list, err := s.st.ListTrunks(ctx, s.tenant)
	if err != nil {
		return 0, false
	}
	s.trunks = make(map[string]int64, len(list))
	for _, t := range list {
		s.trunks[t.Name] = t.ID
	}
	id, ok := s.trunks[name]
	return id, ok
}

// Close closes the store, if the sink owns it.
func (s *StoreSink) Close() error {
	if s.stopReports != nil {
		s.stopReports()
	}
	if s.close == nil {
		return nil
	}
	return s.close()
}

// nullTime is NULL for the zero time.
func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t.UTC(), Valid: !t.IsZero()} }

// nullString is NULL for "".
func nullString(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }
