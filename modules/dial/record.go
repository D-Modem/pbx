package dial

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/record"
	"github.com/D-Modem/pbx/module"
)

// startRecording makes the recorder of a bridge and adds its file to
// the call record. The file is
// <RecordDir>/<yyyy>/<mm>/<dd>/<yyyymmdd-hhmmss>-<from>-<to>-<id>.wav.
//
//   - near: the side of the incoming call.
//   - rate: the sample rate of the bridge.
//
// It returns nil if the file cannot be made; the call goes on with no
// recording.
func (a *App) startRecording(ctx context.Context, near *side, rate int) *record.Recorder {
	from := ""
	if c, ok := module.As[module.Call](near.leg); ok {
		from = c.Caller().User
	}
	now := time.Now()
	name := fmt.Sprintf("%s-%s-%s-%s.wav", now.Format("20060102-150405"),
		safeName(from), safeName(module.Dialled(ctx)), safeName(near.leg.ID()))
	path := filepath.Join(a.cfg.RecordDir, now.Format("2006"), now.Format("01"), now.Format("02"), name)
	r, err := record.Create(path, rate)
	if err != nil {
		a.log.Error("dial: no recording", "file", path, "err", err)
		return nil
	}
	module.NotesFrom(ctx).SetRecording(path)
	return r
}

// startSIPREC starts the recording session of a bridge at the
// recording server. It returns nil if the server does not answer; the
// call goes on with no recording.
//
//   - near: the side of the incoming call.
func (a *App) startSIPREC(ctx context.Context, near *side) module.RecordingSession {
	m := module.RecordingMeta{CallID: near.leg.ID(), To: module.Dialled(ctx), Start: time.Now()}
	if c, ok := module.As[module.Call](near.leg); ok {
		m.From, m.FromName = c.Caller().User, c.Caller().Name
	}
	s, err := a.recorder.RecordSession(ctx, m)
	if err != nil {
		if !errors.Is(err, module.ErrNoRecorder) {
			a.log.Error("dial: no SIPREC recording", "call", m.CallID, "err", err)
		}
		return nil
	}
	return s
}

// safeName keeps the letters, digits, "+" and "-" of a part of a file
// name, at most 32 of them. A caller ID or a call ID cannot move the
// file out of the folder.
func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '+', r == '-':
			return r
		}
		return -1
	}, s)
	if len(s) > 32 {
		s = s[:32]
	}
	if s == "" {
		s = "x"
	}
	return s
}
