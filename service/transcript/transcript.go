// Package transcript makes a transcript of each call recording with the
// AI servers, and a short summary with the language model. The worker
// reads the call records with a recording from the database, and writes
// the transcript and the summary back to the same record. The call
// history shows them.
package transcript

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/service/ai"
	"github.com/D-Modem/pbx/system/store"
)

// DefaultPrompt is the instruction to the language model.
const DefaultPrompt = "You write the summary of a phone call for a call history. " +
	"Use at most three short sentences. Give the reason for the call, the decisions and the next steps. " +
	"Use only facts from the transcript. If the transcript has no useful speech, write: No conversation."

// Config is the "transcripts" object of the configuration file.
type Config struct {
	// NoSummary makes only the transcripts. With no llm_model in the
	// "ai" object, the worker writes no summaries.
	NoSummary bool `json:"no_summary"`
	// Prompt is the instruction to the language model; default
	// DefaultPrompt.
	Prompt string `json:"prompt"`
	// Language is the language of the calls, for example "en"; empty
	// lets the server find it.
	Language string `json:"language"`
	// MinSeconds: a call with a shorter talk time gets no transcript;
	// default 5.
	MinSeconds int `json:"min_seconds"`
	// Days: the worker does not do recordings that are older; default
	// 7.
	Days int `json:"days"`
	// Interval is the time in seconds between two looks at the
	// database; default 30.
	Interval int `json:"interval"`
}

// The states of a transcript in the database.
const (
	StateDone    = "done"    // the transcript, and the summary if any, are there
	StateFailed  = "failed"  // the file or the server gave an error that a new try does not repair
	StateSkipped = "skipped" // the call is too short or has no speech
)

// Store is the part of the database that the worker uses.
type Store interface {
	PendingRecordings(ctx context.Context, tenant int64, since time.Time, limit int) ([]store.PendingRecording, error)
	SetTranscript(ctx context.Context, id int64, state, transcript, summary string) error
}

// Engine is the part of the AI pool that the worker uses.
type Engine interface {
	TranscribeSegments(ctx context.Context, wavFile []byte, lang string) ([]ai.Segment, error)
	Chat(ctx context.Context, system, user string) (string, error)
}

// Result is the event of one transcript ("call.transcript").
type Result struct {
	ID      int64  `json:"id"` // the id of the call record
	CallID  string `json:"call_id"`
	State   string `json:"state"`
	Summary string `json:"summary,omitempty"`
}

// Worker makes the transcripts in the background.
type Worker struct {
	cfg       Config
	st        Store
	tenant    int64
	engine    Engine
	summaries bool
	dir       string // the folder of the recordings
	events    func(kind string, data any)
	log       *slog.Logger
	now       func() time.Time
}

// New makes a worker.
//
//   - cfg: the configuration.
//   - st, tenant: the database and the tenant of the call records.
//   - pool: the AI servers.
//   - dir: the folder of the recordings. The worker reads only files
//     in it, so that a changed database cannot send other files to
//     the AI servers.
//   - events: gets a "call.transcript" event for each record; nil for
//     none.
func New(cfg Config, st Store, tenant int64, pool *ai.Pool, dir string, events func(string, any), log *slog.Logger) (*Worker, error) {
	if pool == nil {
		return nil, errors.New(`transcripts: they need the "ai" object`)
	}
	if dir == "" {
		return nil, errors.New("transcripts: no folder of the recordings")
	}
	w := newWorker(cfg, st, tenant, pool, dir, events, log)
	w.summaries = !cfg.NoSummary && pool.Config().LLMModel != ""
	if !cfg.NoSummary && !w.summaries {
		log.Info("transcripts: no summaries; set llm_model in the \"ai\" object")
	}
	return w, nil
}

// newWorker sets the defaults of the configuration.
func newWorker(cfg Config, st Store, tenant int64, e Engine, dir string, events func(string, any), log *slog.Logger) *Worker {
	if cfg.Prompt == "" {
		cfg.Prompt = DefaultPrompt
	}
	if cfg.MinSeconds <= 0 {
		cfg.MinSeconds = 5
	}
	if cfg.Days <= 0 {
		cfg.Days = 7
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 30
	}
	return &Worker{cfg: cfg, st: st, tenant: tenant, engine: e, summaries: !cfg.NoSummary, dir: dir, events: events, log: log, now: time.Now}
}

// batch is the most records of one look at the database.
const batch = 20

// Run makes the transcripts until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(time.Duration(w.cfg.Interval) * time.Second)
	defer t.Stop()
	for {
		// Do the records that wait. A full batch tells that more wait.
		for w.Once(ctx) == batch && ctx.Err() == nil {
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Once does the records that wait, at most one batch, and returns the
// number that it did. When no AI server is up, it stops, and the next
// look tries again.
func (w *Worker) Once(ctx context.Context) int {
	since := w.now().AddDate(0, 0, -w.cfg.Days)
	recs, err := w.st.PendingRecordings(ctx, w.tenant, since, batch)
	if err != nil {
		w.log.Error("transcripts: read the call records", "err", err)
		return 0
	}
	for i, r := range recs {
		state, text, summary, err := w.make(ctx, r)
		if errors.Is(err, ai.ErrNoServer) || ctx.Err() != nil {
			w.log.Warn("transcripts: no AI server; the next look tries again", "err", err)
			return i
		}
		if err != nil {
			w.log.Error("transcripts: the transcript failed", "id", r.ID, "call_id", r.CallID, "err", err)
		}
		if err := w.st.SetTranscript(ctx, r.ID, state, text, summary); err != nil {
			w.log.Error("transcripts: write the transcript", "id", r.ID, "err", err)
			return i
		}
		if w.events != nil {
			w.events("call.transcript", Result{ID: r.ID, CallID: r.CallID, State: state, Summary: summary})
		}
	}
	return len(recs)
}

// make makes the transcript and the summary of one record. A summary
// that fails does not stop the transcript.
func (w *Worker) make(ctx context.Context, r store.PendingRecording) (state, text, summary string, err error) {
	if !r.Answered.IsZero() && !r.Ended.IsZero() && r.Ended.Sub(r.Answered) < time.Duration(w.cfg.MinSeconds)*time.Second {
		return StateSkipped, "", "", nil
	}
	if !Inside(w.dir, r.Recording) {
		return StateFailed, "", "", fmt.Errorf("the recording %q is not in the folder of the recordings", r.Recording)
	}
	f, err := os.Open(r.Recording)
	if err != nil {
		return StateFailed, "", "", err
	}
	chans, rate, err := wav.DecodeChannels(f)
	f.Close()
	if err != nil {
		return StateFailed, "", "", err
	}
	// The left channel is the caller and the right channel the other
	// side (see the call recording of app.dial).
	names := []string{r.Src, cmp.Or(strings.TrimPrefix(r.Peer, "sip:"), r.Dst)}
	var lines []line
	for c, samples := range chans {
		if quiet(samples, rate) {
			continue // no request for a channel with no speech
		}
		var buf bytes.Buffer
		if err := wav.Encode(&buf, samples, rate); err != nil {
			return StateFailed, "", "", err
		}
		segs, err := w.engine.TranscribeSegments(ctx, buf.Bytes(), w.cfg.Language)
		if err != nil {
			return StateFailed, "", "", err
		}
		for _, s := range segs {
			if t := strings.Join(strings.Fields(s.Text), " "); t != "" {
				lines = append(lines, line{at: s.Start, who: names[min(c, 1)], text: t})
			}
		}
	}
	if len(lines) == 0 {
		return StateSkipped, "", "", nil
	}
	text = format(lines)
	if w.summaries {
		if summary, err = w.engine.Chat(ctx, w.cfg.Prompt, text); err != nil {
			if errors.Is(err, ai.ErrNoServer) {
				return "", "", "", err // try all again on the next look
			}
			w.log.Warn("transcripts: the summary failed", "id", r.ID, "err", err)
			summary = ""
		}
	}
	return StateDone, text, summary, nil
}

// line is one part of the conversation.
type line struct {
	at   float64 // seconds from the start of the recording
	who  string
	text string
}

// format puts the parts of the two sides in the order of time, one line
// for each part: "[01:05] 201: Hello."
func format(lines []line) string {
	slices.SortStableFunc(lines, func(a, b line) int {
		switch {
		case a.at < b.at:
			return -1
		case a.at > b.at:
			return 1
		}
		return 0
	})
	var b strings.Builder
	for _, l := range lines {
		s := int(l.at)
		fmt.Fprintf(&b, "[%02d:%02d] %s: %s\n", s/60, s%60, l.who, l.text)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// quietLevel is the RMS level under which a channel has no speech: about
// -50 dBFS.
const quietLevel = 100

// quiet tells if a channel has no speech: the RMS level of each second
// is under quietLevel.
//
//   - rate: the samples in one second.
func quiet(samples []int16, rate int) bool {
	sec := max(rate, 1)
	for i := 0; i < len(samples); i += sec {
		var sum float64
		part := samples[i:min(i+sec, len(samples))]
		for _, v := range part {
			sum += float64(v) * float64(v)
		}
		if math.Sqrt(sum/float64(len(part))) >= quietLevel {
			return false
		}
	}
	return true
}

// Inside tells if a file is in a folder or below it, so that a changed
// database cannot send other files to the AI servers.
func Inside(dir, path string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && filepath.IsAbs(path) && rel != "." && filepath.IsLocal(rel)
}
