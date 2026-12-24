package dial

import (
	"context"

	"github.com/D-Modem/pbx/media/amd"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// screenMachine runs answering machine detection on a leg that
// answered. On a machine, it leaves the message of the options after
// the beep. It tells if a machine answered; the caller then hangs up.
//
//   - leg: the answered leg.
//   - o: the detection options.
//   - number: the number, for the log.
func (a *App) screenMachine(ctx context.Context, leg module.Leg, o amd.Options, number string) bool {
	res, why, err := amd.Detect(ctx, leg.Media(), o.Config)
	a.log.Info(a.info.ID+": answering machine detection", "number", number, "result", res, "reason", why, "err", err)
	if !o.IsMachine(res) {
		return false
	}
	if msg := a.machineMessage(ctx, o); msg != nil {
		if err := amd.LeaveMessage(ctx, leg.Media(), msg, o.Threshold); err != nil {
			a.log.Warn(a.info.ID+": message on the machine", "number", number, "err", err)
		}
	}
	return true
}

// machineMessage returns the message for a machine: the WAV file, or
// else the text. It returns nil for none, or if the file cannot be
// read.
func (a *App) machineMessage(ctx context.Context, o amd.Options) tone.Source {
	say := o.Message
	if o.Sound != "" {
		say = ""
	}
	src, err := a.intro(ctx, o.Sound, say)
	if err != nil {
		a.log.Warn(a.info.ID+": machine message", "file", o.Sound, "err", err)
		return nil
	}
	return src
}
