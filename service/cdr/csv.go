package cdr

import (
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/D-Modem/pbx/module"
)

// csvHeader is the first line of a new CSV file.
var csvHeader = []string{
	"call_id", "started", "answered", "ended", "duration", "billsec", "src", "dst",
	"context", "app", "peer", "trunk", "disposition", "cause", "mode", "recording",
	"mos", "jitter_ms", "loss_pct", "peer_mos", "peer_jitter_ms", "peer_loss_pct",
	"account", "queue", "queue_result", "queue_wait",
}

// CSVSink appends records to a CSV file, one line for each call. The
// times are RFC 3339 in UTC; the durations are whole seconds.
type CSVSink struct {
	f *os.File
	w *csv.Writer
}

// OpenCSV opens or makes a CSV file. A new file gets a header line.
//
//   - path: the file.
func OpenCSV(path string) (*CSVSink, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, err
	}
	s := &CSVSink{f: f, w: csv.NewWriter(f)}
	if st, err := f.Stat(); err == nil && st.Size() == 0 {
		s.w.Write(csvHeader)
	}
	return s, nil
}

// Write appends a batch and flushes it to the file.
func (s *CSVSink) Write(_ context.Context, recs []module.CallRecord) error {
	for _, r := range recs {
		s.w.Write(csvRow(r))
	}
	s.w.Flush()
	if err := s.w.Error(); err != nil {
		return fmt.Errorf("cdr: %s: %w", s.f.Name(), err)
	}
	return nil
}

// Close closes the file.
func (s *CSVSink) Close() error { return s.f.Close() }

// csvRow returns the fields of a record, in the order of csvHeader.
func csvRow(r module.CallRecord) []string {
	row := []string{
		r.ID, stamp(r.Started), stamp(r.Answered), stamp(r.Ended),
		secs(r.Duration()), secs(r.Billable()), r.Src, r.Dst,
		r.Context, r.App, r.Peer, r.Trunk, r.Disposition, strconv.Itoa(r.Cause), r.Mode, r.Recording,
	}
	row = append(row, append(qualityFields(r.Quality), qualityFields(r.PeerQuality)...)...)
	wait := ""
	if r.Queue != "" {
		wait = secs(r.QueueWait)
	}
	return append(row, r.Account, r.Queue, r.QueueResult, wait)
}

// qualityFields returns the CSV fields of the quality of one leg: MOS
// with two decimals, jitter in ms and loss in percent. A field that is
// not known is "".
func qualityFields(q module.MediaQuality) []string {
	if !q.Known() {
		return []string{"", "", ""}
	}
	mos := ""
	if q.MOS > 0 {
		mos = strconv.FormatFloat(q.MOS, 'f', 2, 64)
	}
	return []string{mos, strconv.FormatInt(int64(q.Jitter/time.Millisecond), 10), strconv.FormatFloat(q.LossPercent(), 'f', 1, 64)}
}

// stamp formats a time; the zero time is "".
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// secs formats a duration as whole seconds, rounded.
func secs(d time.Duration) string {
	return strconv.FormatInt(int64(d.Round(time.Second)/time.Second), 10)
}
