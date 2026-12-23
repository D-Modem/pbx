package iax

import (
	"context"
	"errors"
	"strings"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/iax"
)

// leg is an outgoing IAX2 call.
type leg struct{ line }

// Hangup sends HANGUP.
func (l *leg) Hangup(_ context.Context, cause int) error {
	l.hangup(iax.CmdHangup, cause)
	return nil
}

// rejectError is a REJECT or a REGREJ of the far end.
type rejectError struct{ cause string }

// Error returns the cause text of the far end.
func (e *rejectError) Error() string { return "iax: rejected: " + e.cause }

// More errors of calls.
var (
	errNoCallNo = errors.New("iax: no free call number")
	errNoMD5    = errors.New("iax: the far end does not offer MD5 authentication")
	errNoFormat = errors.New("iax: no common codec")
)

// Dial makes a call and returns when the far end answers.
//
//   - target: "iax:user" for a registered phone, or
//     "iax:number@trunk" for a trunk.
//   - opts: the options of the leg.
func (c *Channel) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	dest, ok := strings.CutPrefix(target, "iax:")
	if !ok || dest == "" {
		return nil, &module.DialError{Cause: 28, Text: "invalid target " + target}
	}
	number, trunkName, viaTrunk := strings.Cut(dest, "@")
	var t *trunk
	var to Binding
	if viaTrunk {
		if t = c.trunks[trunkName]; t == nil {
			return nil, &module.DialError{Cause: 3, Text: "no trunk " + trunkName}
		}
		if !t.addr.IsValid() {
			a, err := resolve(t.cfg.Host)
			if err != nil {
				return nil, &module.DialError{Cause: 38, Text: err.Error()}
			}
			t.addr = a
		}
		to.Addr = t.addr
	} else {
		if to, ok = c.reg.get(number); !ok {
			return nil, &module.DialError{Cause: 20, Text: number + " is not registered"}
		}
	}

	prefer := c.prefer
	if opts.Mode == media.ModeData {
		prefer = []media.Codec{media.CodecPCMU, media.CodecPCMA}
	}
	if len(opts.Formats) > 0 {
		prefer = nil
		for _, f := range opts.Formats {
			if iax.FormatOf(f.Codec) != 0 {
				prefer = append(prefer, f.Codec)
			}
		}
	}
	if len(prefer) == 0 {
		return nil, &module.DialError{Cause: 58, Text: errNoFormat.Error()}
	}
	p, ok := c.newCall(to.Addr)
	if !ok {
		return nil, &module.DialError{Cause: 34, Text: errNoCallNo.Error()}
	}
	l := &leg{line{p: p}}
	from := opts.From
	if from == "" {
		from = opts.Caller.User
	}
	ies := iax.IEs{}.AddU16(iax.IEVersion, 2).AddStr(iax.IECalledNumber, number).
		AddFormats(iax.IEFormat, iax.FormatOf(prefer[0])).AddFormats(iax.IECapability, iax.Formats(prefer))
	if t != nil {
		ies = ies.AddStr(iax.IEUsername, t.cfg.User)
		if t.cfg.FromUser != "" {
			from = t.cfg.FromUser
		}
	}
	if from != "" {
		ies = ies.AddStr(iax.IECallingNumber, from)
	}
	if opts.Caller.Name != "" {
		ies = ies.AddStr(iax.IECallingName, opts.Caller.Name)
	}
	if opts.AutoAnswer {
		ies = append(ies, iax.IE{ID: iax.IEAutoAnswer})
	}
	p.sendIEs(iax.CmdNew, ies.AddStr(iax.IECallToken, ""))

	if err := c.waitAnswer(ctx, l, t, ies); err != nil {
		var de *module.DialError
		if !errors.As(err, &de) {
			de = &module.DialError{Cause: 18, Text: err.Error()}
			if ctx.Err() != nil {
				de.Cause = 16
			}
		}
		select {
		case <-p.done:
		default:
			go l.hangup(iax.CmdHangup, 16)
		}
		return nil, de
	}
	return l, nil
}

// waitAnswer waits for the answer of an outgoing call: it answers a call
// token and a challenge, and takes the format of ACCEPT.
//
//   - t: the trunk; nil for a phone.
//   - ies: the elements of the NEW, for a NEW again with a token.
func (c *Channel) waitAnswer(ctx context.Context, l *leg, t *trunk, ies iax.IEs) error {
	p := l.p
	for {
		var f iax.Full
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
			if p.err != nil {
				return p.err
			}
			return errEnded
		case f = <-p.in:
		}
		fi, _ := iax.ParseIEs(f.Data)
		switch {
		case f.Type == iax.TypeIAX && f.Sub == iax.CmdCallToken:
			p.restart(iax.CmdNew, ies.AddStr(iax.IECallToken, fi.Str(iax.IECallToken)))
		case f.Type == iax.TypeIAX && f.Sub == iax.CmdAuthReq:
			if t == nil || fi.Uint(iax.IEAuthMethods)&iax.AuthMD5 == 0 {
				return &module.DialError{Cause: 21, Text: errNoMD5.Error()}
			}
			p.sendIEs(iax.CmdAuthRep, iax.IEs{}.AddStr(iax.IEMD5Result, iax.MD5Result(fi.Str(iax.IEChallenge), t.cfg.Secret)))
		case f.Type == iax.TypeIAX && f.Sub == iax.CmdAccept:
			bit := fi.Formats(iax.IEFormat)
			if _, ok := iax.MediaFormat(bit); !ok {
				return &module.DialError{Cause: 58, Text: errNoFormat.Error()}
			}
			l.setFormat(bit)
		case f.Type == iax.TypeControl && f.Sub == iax.CtlAnswer:
			if l.Media() == nil {
				return &module.DialError{Cause: 111, Text: "iax: ANSWER before ACCEPT"}
			}
			go c.watchLeg(l)
			return nil
		case f.Type == iax.TypeControl && f.Sub == iax.CtlBusy:
			return &module.DialError{Cause: 17, Text: "busy"}
		case f.Type == iax.TypeControl && f.Sub == iax.CtlCongestion:
			return &module.DialError{Cause: 34, Text: "congestion"}
		case isHangup(f):
			p.end(nil)
			cause := int(fi.Uint(iax.IECauseCode))
			if cause == 0 {
				cause = 21
			}
			return &module.DialError{Cause: cause, Text: fi.Str(iax.IECause)}
		}
	}
}

// watchLeg ends an answered leg when the far end hangs up.
func (c *Channel) watchLeg(l *leg) {
	for {
		select {
		case <-l.p.done:
			return
		case f := <-l.p.in:
			if isHangup(f) {
				l.p.end(nil)
				return
			}
		}
	}
}

// LocalUser returns the user of a target that rings a local phone
// (module.LocalUsers): "iax:201" is user 201.
func (c *Channel) LocalUser(target string) (string, bool) {
	u, ok := strings.CutPrefix(target, "iax:")
	if !ok || u == "" || strings.Contains(u, "@") {
		return "", false
	}
	return u, true
}
