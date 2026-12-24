package features

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/module"
)

// defaultTraceFile is the file of the traces when the configuration
// gives none.
const defaultTraceFile = "/var/spool/dpbx/trace.jsonl"

// TraceConfig is the configuration of app.trace.
type TraceConfig struct {
	// File gets one JSON line for each trace. Default
	// /var/spool/dpbx/trace.jsonl.
	File string `json:"file"`
	// Notify are the targets that get a text message for each trace,
	// for example ["sip:200"] for the phone of security.
	Notify []string `json:"notify"`
}

// Trace is one line of the trace file.
type Trace struct {
	Time   time.Time `json:"time"`    // when the user traced the call
	User   string    `json:"user"`    // the user that traced the call
	CallID string    `json:"call_id"` // the call ID of the traced call
	From   string    `json:"from"`    // the user or the caller ID of the traced call
	Trunk  string    `json:"trunk,omitempty"`
	Dialed string    `json:"dialed"` // the number that the caller dialled
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
}

// traceApp is app.trace with its configuration.
type traceApp struct {
	calls   module.CallHistory
	texter  module.Texter  // nil: no text messages
	speaker module.Speaker // nil: a tone only
	cfg     TraceConfig
	log     *slog.Logger
	mu      sync.Mutex // one write to the file at a time
}

// provisionTrace makes the run function of app.trace.
func provisionTrace(host module.Host) (module.RunFunc, error) {
	ct, ok := host.(module.CallHistory)
	if !ok {
		return nil, errors.New("app.trace: the host keeps no last calls")
	}
	a := &traceApp{calls: ct, log: host.Logger()}
	if err := host.Decode(&a.cfg); err != nil {
		return nil, fmt.Errorf("app.trace: %w", err)
	}
	if a.cfg.File == "" {
		a.cfg.File = defaultTraceFile
	}
	a.texter, _ = host.(module.Texter)
	a.speaker, _ = host.(module.Speaker)
	return a.run, nil
}

// run is app.trace. It marks the last call that the caller answered
// as a malicious call: it writes the call to the trace file and the
// log, sends a text message to the Notify targets, and tells the
// caller the result. Only a caller that logged in can trace.
//
//   - args: none.
func (a *traceApp) run(ctx context.Context, call module.Call, _ []string) error {
	caller := call.Caller()
	if !caller.Authenticated || caller.Trunk != "" {
		return call.Hangup(ctx, causeNotAllowed)
	}
	rec, ok := a.calls.LastAnswered(caller.User)
	if !ok {
		s := &settings{speaker: a.speaker, log: a.log}
		return s.confirm(ctx, call, "There is no call to trace.")
	}
	t := Trace{
		Time: time.Now(), User: caller.User, CallID: rec.ID, From: rec.Src,
		Trunk: rec.Trunk, Dialed: rec.Dst, Start: rec.Started, End: rec.Ended,
	}
	a.log.Warn("trace: malicious call", "user", t.User, "from", t.From, "trunk", t.Trunk,
		"dialed", t.Dialed, "call_id", t.CallID, "start", t.Start)
	if err := a.write(t); err != nil {
		a.log.Error("trace: write", "file", a.cfg.File, "err", err)
	}
	a.notify(context.WithoutCancel(ctx), t)
	s := &settings{speaker: a.speaker, log: a.log}
	return s.confirm(ctx, call, "The call from "+prompt.Digits(t.From)+" is traced.")
}

// write adds a trace to the end of the trace file.
func (a *traceApp) write(t Trace) error {
	line, err := json.Marshal(t)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(a.cfg.File), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(a.cfg.File, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

// notify sends a text message about a trace to each Notify target. An
// error goes to the log only.
func (a *traceApp) notify(ctx context.Context, t Trace) {
	if a.texter == nil || len(a.cfg.Notify) == 0 {
		return
	}
	body := fmt.Sprintf("Malicious call trace: user %s, call from %s at %s.",
		t.User, t.From, t.Start.Format("2006-01-02 15:04:05"))
	if t.Trunk != "" {
		body = fmt.Sprintf("Malicious call trace: user %s, call from %s on trunk %s at %s.",
			t.User, t.From, t.Trunk, t.Start.Format("2006-01-02 15:04:05"))
	}
	for _, target := range a.cfg.Notify {
		msg := module.Text{From: "trace", To: target, Body: body}
		if err := a.texter.SendText(ctx, target, msg); err != nil {
			a.log.Warn("trace: text message", "target", target, "err", err)
		}
	}
}
