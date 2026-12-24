package cdr

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
	_ "github.com/D-Modem/pbx/system/store/sqlite"
)

// sample returns an answered trunk call of 60 seconds.
func sample(id string) module.CallRecord {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	return module.CallRecord{
		ID: id, Src: "201", Dst: "15551234567", Context: "local", App: "app.dial",
		Peer: "sip:15551234567@pstn", Mode: "voice", Disposition: module.DispAnswered, Cause: 16,
		Started: t0, Answered: t0.Add(5 * time.Second), Ended: t0.Add(65 * time.Second),
		Quality: module.MediaQuality{Received: 2990, Lost: 10, Jitter: 4 * time.Millisecond, MOS: 4.3712},
		Account: "sales", Queue: "support", QueueResult: module.QueueAnswered, QueueWait: 42 * time.Second,
	}
}

// TestCSV writes two batches to a CSV file and reads them back.
func TestCSV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cdr.csv")
	for i := range 2 {
		s, err := OpenCSV(path)
		if err != nil {
			t.Fatal(err)
		}
		w := New(slog.New(slog.DiscardHandler), 0, s)
		w.RecordCall(sample(fmt.Sprint("c", i)))
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := os.Open(path)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0][0] != "call_id" {
		t.Fatalf("rows: %q", rows)
	}
	r := rows[1]
	if r[0] != "c0" || r[1] != "2026-12-23T10:00:00Z" || r[4] != "65" || r[5] != "60" || r[12] != "answered" {
		t.Fatalf("row: %q", r)
	}
	// The quality: the caller leg is known, the peer leg is not.
	if q := r[16:22]; q[0] != "4.37" || q[1] != "4" || q[2] != "0.3" || q[3] != "" {
		t.Fatalf("quality: %q", q)
	}
	if len(r) != 26 || r[22] != "sales" || r[23] != "support" || r[24] != "answered" || r[25] != "42" {
		t.Fatalf("account and queue: %q", r[22:])
	}
}

// TestStore writes records to SQLite and finds the trunk of a peer.
func TestStore(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, _ := st.Tenant(ctx, "default", true)
	trunk, err := st.AddTrunk(ctx, tenant, store.Trunk{Name: "pstn", Host: "sip.example.net", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	w := New(slog.New(slog.DiscardHandler), 0, NewStoreSink(st, tenant, nil))
	unanswered := sample("c2")
	unanswered.Answered, unanswered.Peer, unanswered.Disposition, unanswered.Cause = time.Time{}, "", module.DispBusy, 17
	w.RecordCall(sample("c1"))
	w.RecordCall(unanswered)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var (
		id    int64
		peer  string
		disp  string
		count int
	)
	if err := st.QueryRow(ctx, `SELECT trunk_id, peer, disposition FROM pbx_cdr WHERE call_id = ?`, "c1").Scan(&id, &peer, &disp); err != nil {
		t.Fatal(err)
	}
	if id != trunk || peer != "sip:15551234567@pstn" || disp != "answered" {
		t.Fatalf("c1: trunk %d peer %q disp %q", id, peer, disp)
	}
	var mos, jitter, lost int64
	if err := st.QueryRow(ctx, `SELECT mos, jitter_ms, rtp_lost FROM pbx_cdr WHERE call_id = ? AND peer_mos IS NULL`, "c1").Scan(&mos, &jitter, &lost); err != nil || mos != 437 || jitter != 4 || lost != 10 {
		t.Fatalf("c1 quality: mos %d jitter %d lost %d %v", mos, jitter, lost, err)
	}
	var account string
	var queue string
	var qwait int64
	if err := st.QueryRow(ctx, `SELECT account, queue, queue_wait FROM pbx_cdr WHERE call_id = ?`, "c1").Scan(&account, &queue, &qwait); err != nil || account != "sales" || queue != "support" || qwait != 42 {
		t.Fatalf("c1 account %q queue %q wait %d %v", account, queue, qwait, err)
	}
	if err := st.QueryRow(ctx, `SELECT COUNT(*) FROM pbx_cdr WHERE answered IS NULL AND trunk_id IS NULL AND cause = 17`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("c2: %d %v", count, err)
	}
}

// failSink fails a number of times, then keeps the records.
type failSink struct {
	mu    sync.Mutex
	fails int
	got   []module.CallRecord
}

func (s *failSink) Write(_ context.Context, recs []module.CallRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fails > 0 {
		s.fails--
		return errors.New("down")
	}
	s.got = append(s.got, recs...)
	return nil
}

func (s *failSink) Close() error { return nil }

// TestRetryAndQueue checks one retry of a failed write, and that a full
// queue drops records and does not block.
func TestRetryAndQueue(t *testing.T) {
	s := &failSink{fails: 1}
	w := New(slog.New(slog.DiscardHandler), 0, s)
	w.RecordCall(sample("a"))
	w.Close()
	if len(s.got) != 1 {
		t.Fatalf("after a retry: %d records", len(s.got))
	}

	block := make(chan struct{})
	slow := &blockSink{block: block}
	w = New(slog.New(slog.DiscardHandler), 2, slow)
	for range 10 {
		w.RecordCall(sample("b")) // must not block
	}
	close(block)
	w.Close()
	if w.Dropped() == 0 {
		t.Fatal("no records dropped from a full queue")
	}
}

// blockSink waits until block closes.
type blockSink struct{ block chan struct{} }

func (s *blockSink) Write(context.Context, []module.CallRecord) error { <-s.block; return nil }
func (s *blockSink) Close() error                                     { return nil }

// BenchmarkRecordCall measures the cost of a record for the channel:
// the queue only.
func BenchmarkRecordCall(b *testing.B) {
	w := New(slog.New(slog.DiscardHandler), 1<<20, &failSink{})
	r := sample("x")
	b.ReportAllocs()
	for b.Loop() {
		w.RecordCall(r)
	}
	b.StopTimer()
	w.Close()
}

// BenchmarkStore measures inserts into SQLite, in batches of 100.
func BenchmarkStore(b *testing.B) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite", "file:"+b.Name()+"?mode=memory&cache=shared")
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	st.Migrate(ctx, store.Migrations)
	tenant, _ := st.Tenant(ctx, "default", true)
	s := NewStoreSink(st, tenant, nil)
	batch := make([]module.CallRecord, maxBatch)
	for i := range batch {
		batch[i] = sample("x")
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := s.Write(ctx, batch); err != nil {
			b.Fatal(err)
		}
	}
}
