// Package cdr keeps the call records (CDR) of D-PBX. The dialplan
// gives each record to a Writer, which writes it in the background to
// one or more sinks: a CSV file and the database.
package cdr

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/module"
)

// Config is the "cdr" object of the configuration file.
type Config struct {
	// CSV is a file that gets one line for each call. Empty: no file.
	CSV string `json:"csv"`
	// Database writes the records to the table pbx_cdr of the store.
	// It needs a "store" at migration 12 or later.
	Database bool `json:"database"`
	// Queue is the number of records that can wait for the sinks;
	// default 1024. When the queue is full, new records are lost and
	// the log tells it.
	Queue int `json:"queue"`
	// QueueReport sends the queue report of the day before by email,
	// each day. It needs Database; nil for none.
	QueueReport *ReportConfig `json:"queue_report"`
}

// Sink is where a Writer writes records.
type Sink interface {
	// Write writes a batch of records, the oldest first.
	Write(ctx context.Context, recs []module.CallRecord) error
	// Close frees the sink.
	Close() error
}

// maxBatch is the most records that one Write gets.
const maxBatch = 100

// Writer writes call records to its sinks in the background. It is a
// module.CallRecorder.
type Writer struct {
	q       chan module.CallRecord
	sinks   []Sink
	log     *slog.Logger
	dropped atomic.Int64
	once    sync.Once
	done    chan struct{}
}

// New starts a writer.
//
//   - queue: the size of the queue; 0 is 1024.
//   - sinks: where the records go.
func New(log *slog.Logger, queue int, sinks ...Sink) *Writer {
	if queue <= 0 {
		queue = 1024
	}
	w := &Writer{q: make(chan module.CallRecord, queue), sinks: sinks, log: log, done: make(chan struct{})}
	go w.run()
	return w
}

// RecordCall puts a record in the queue. It does not block: when the
// queue is full, the record is lost.
func (w *Writer) RecordCall(r module.CallRecord) {
	select {
	case w.q <- r:
	default:
		if n := w.dropped.Add(1); n == 1 || n%100 == 0 {
			w.log.Warn("cdr: the queue is full; call records are lost", "lost", n)
		}
	}
}

// Dropped returns the number of records that were lost.
func (w *Writer) Dropped() int64 { return w.dropped.Load() }

// run writes batches until Close.
func (w *Writer) run() {
	defer close(w.done)
	batch := make([]module.CallRecord, 0, maxBatch)
	for r := range w.q {
		batch = append(batch[:0], r)
		// Take the records that already wait, so that a busy server
		// writes many records in one transaction.
	more:
		for len(batch) < maxBatch {
			select {
			case r, ok := <-w.q:
				if !ok {
					break more
				}
				batch = append(batch, r)
			default:
				break more
			}
		}
		w.write(batch)
	}
}

// write gives a batch to each sink. A sink that fails gets one more
// try after a short time; then the batch is lost for that sink.
func (w *Writer) write(batch []module.CallRecord) {
	for _, s := range w.sinks {
		for try := 0; try < 2; try++ {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			err := s.Write(ctx, batch)
			cancel()
			if err == nil {
				break
			}
			w.log.Error("cdr: write failed", "records", len(batch), "try", try+1, "err", err)
			time.Sleep(time.Second)
		}
	}
}

// Close writes the records in the queue and closes the sinks. Call
// it after the last RecordCall.
func (w *Writer) Close() error {
	w.once.Do(func() { close(w.q) })
	<-w.done
	var errs []error
	for _, s := range w.sinks {
		errs = append(errs, s.Close())
	}
	return errors.Join(errs...)
}
