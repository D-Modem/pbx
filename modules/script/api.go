package script

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/D-Modem/pbx/media/asr"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// kind is the type of a parameter of a builtin.
type kind uint8

// The kinds of parameters.
const (
	kindString kind = iota
	kindInt
	kindBool
	kindMap // a dict (Starlark) or a table (Lua) of text, numbers and booleans
)

// String returns the name of the kind, for error messages.
func (k kind) String() string {
	return [...]string{"string", "int", "bool", "dict"}[k]
}

// param is a parameter of a builtin. A nil def makes it required.
type param struct {
	name string
	kind kind
	def  any // the default: a string, an int or a bool
}

// builtin is a function that a script can call. Both runtimes make
// their functions from the same table (builtins), so that a Starlark
// script and a Lua script have the same functions.
type builtin struct {
	name   string
	params []param
	// fn does the work. args has one value for each param, of the kind
	// of the param. The result is nil, a string, an int, a bool, a
	// []string or a map[string]any.
	fn func(s *session, args []any) (any, error)
	// event: the builtin works in an event script, which has no call.
	event bool
}

// errStopped tells a runtime that the script must stop: it went to
// another route, it hung up, or the call ended. session.stop has the
// reason.
var errStopped = errors.New("script: stopped")

// session is the state of one script on one call.
type session struct {
	ctx  context.Context
	call module.Call
	env  *env
	args []string // the route arguments after the file name

	p    *tone.Player
	keys *dtmf.Reader
	stop error // why the script stopped: a *module.Goto, errHungUp or the context error

	verified string // the last user whose PIN check_pin accepted on this call

	// event is the data of an event script, which has no call (call is
	// nil); nil on a call.
	event map[string]any
}

// id returns the call ID of the session, for the log; "event" for an
// event script.
func (s *session) id() string {
	if s.call == nil {
		return "event"
	}
	return s.call.ID()
}

// errHungUp is session.stop after hangup(). The app returns nil.
var errHungUp = errors.New("script: hung up")

// newSession makes the session of a call.
//
//   - ctx: the context of the app.
//   - call: the call.
//   - e: the environment of the app.
//   - args: the arguments for the script.
func newSession(ctx context.Context, call module.Call, e *env, args []string) *session {
	return &session{ctx: ctx, call: call, env: e, args: args}
}

// close stops the key reader.
func (s *session) close() {
	if s.keys != nil {
		s.keys.Stop()
	}
}

// result returns the result of the app: the Goto, nil after a hangup
// or a hangup by the caller, or err.
//
//   - err: the error of the runtime, or nil.
func (s *session) result(err error) error {
	if s.stop == nil && err != nil {
		s.stop = s.ctx.Err() // the runtime saw the end of the context
	}
	switch {
	case errors.Is(s.stop, errHungUp), errors.Is(s.stop, context.Canceled):
		return nil
	case s.stop != nil:
		return s.stop
	}
	return err
}

// check returns errStopped if the script must stop. Each builtin calls
// it first, so that a script that catches an error (Lua pcall) cannot
// go on with the call.
func (s *session) check() error {
	if s.stop == nil {
		if err := s.ctx.Err(); err != nil {
			s.stop = err
		}
	}
	if s.stop != nil {
		return errStopped
	}
	return nil
}

// fail records an error of the call, such as a hangup by the caller,
// and returns the error for the script.
func (s *session) fail(err error) error {
	if s.ctx.Err() != nil {
		s.stop = s.ctx.Err()
		return errStopped
	}
	return err
}

// media answers the call if necessary and returns its player and key
// reader.
func (s *session) media() (*tone.Player, *dtmf.Reader, error) {
	if s.p == nil {
		if err := s.call.Answer(s.ctx); err != nil {
			return nil, nil, s.fail(err)
		}
		s.p, s.keys = tone.NewPlayer(s.call.Media()), dtmf.NewReader(s.ctx, s.call.Media())
	}
	return s.p, s.keys, nil
}

// play plays a sound to the end.
func (s *session) play(src tone.Source, d time.Duration) error {
	p, _, err := s.media()
	if err != nil {
		return err
	}
	if err := p.Play(s.ctx, src, d); err != nil {
		return s.fail(err)
	}
	return nil
}

// seconds checks a time in seconds and returns it as a duration.
func seconds(name string, n, lo, hi int) (time.Duration, error) {
	if n < lo || n > hi {
		return 0, fmt.Errorf("%s=%d is not from %d to %d seconds", name, n, lo, hi)
	}
	return time.Duration(n) * time.Second, nil
}

// callerInfo returns the caller of the call for the "caller" global.
func (s *session) callerInfo() map[string]any {
	if s.call == nil {
		return s.event
	}
	c := s.call.Caller()
	client := ""
	if s.env.clients != nil {
		client, _ = s.env.clients.ClientOf(s.ctx, c.User)
	}
	return map[string]any{
		"id": c.User, "name": c.Name, "authenticated": c.Authenticated,
		"trunk": c.Trunk, "context": c.Context, "dialled": module.Dialled(s.ctx),
		"client": client,
	}
}

// builtins are the functions of the scripts. "jump" is the Goto of
// app.goto; "goto" is a keyword of Lua. docs/scripting.md lists
// them; keep the two in step.
var builtins = []builtin{
	{name: "answer", fn: func(s *session, _ []any) (any, error) {
		_, _, err := s.media()
		return nil, err
	}},
	{name: "ring", fn: func(s *session, _ []any) (any, error) {
		return nil, s.fail(s.call.Ring(s.ctx))
	}},
	{name: "hangup", params: []param{{"cause", kindInt, 16}}, fn: func(s *session, a []any) (any, error) {
		err := s.call.Hangup(s.ctx, a[0].(int))
		s.stop = errHungUp
		if err != nil {
			s.stop = err
		}
		return nil, errStopped
	}},
	{name: "say", params: []param{{"text", kindString, nil}}, fn: func(s *session, a []any) (any, error) {
		src, err := prompt.SpeakOrBeep(s.ctx, s.env.speaker, a[0].(string), s.env.log)
		if err != nil || src == nil {
			return nil, s.fail(err)
		}
		return nil, s.play(src, 0)
	}},
	{name: "play", params: []param{{"file", kindString, nil}}, fn: func(s *session, a []any) (any, error) {
		src, err := s.env.wav(a[0].(string))
		if err != nil {
			return nil, err
		}
		return nil, s.play(src, 0)
	}},
	{name: "tone", params: []param{{"name", kindString, nil}, {"seconds", kindInt, 5}}, fn: func(s *session, a []any) (any, error) {
		t, err := tone.Parse(a[0].(string))
		if err != nil {
			return nil, err
		}
		d, err := seconds("seconds", a[1].(int), 1, 600)
		if err != nil {
			return nil, err
		}
		return nil, s.play(t.Source(), d)
	}},
	{name: "sleep", params: []param{{"seconds", kindInt, nil}}, fn: func(s *session, a []any) (any, error) {
		d, err := seconds("seconds", a[0].(int), 0, 600)
		if err != nil {
			return nil, err
		}
		if s.p != nil {
			return nil, s.play(tone.Silence(d), 0) // keep the media going
		}
		select {
		case <-time.After(d):
			return nil, nil
		case <-s.ctx.Done():
			return nil, s.fail(s.ctx.Err())
		}
	}},
	{name: "ask", params: []param{{"text", kindString, ""}, {"max", kindInt, 1}, {"wait", kindInt, 5}}, fn: func(s *session, a []any) (any, error) {
		max := a[1].(int)
		if max < 1 || max > 30 {
			return nil, fmt.Errorf("max=%d is not from 1 to 30", max)
		}
		wait, err := seconds("wait", a[2].(int), 1, 60)
		if err != nil {
			return nil, err
		}
		p, keys, err := s.media()
		if err != nil {
			return nil, err
		}
		src, err := prompt.SpeakOrBeep(s.ctx, s.env.speaker, a[0].(string), s.env.log)
		if err != nil {
			return nil, s.fail(err)
		}
		e := prompt.Entry{Max: max, Wait: wait, Between: 3 * time.Second}
		if max > 1 {
			e.End = '#'
		}
		got, err := prompt.Ask(s.ctx, p, keys, src, e)
		if errors.Is(err, dtmf.ErrTimeout) {
			return got, nil
		}
		return got, s.fail(err)
	}},
	{name: "listen", params: []param{{"text", kindString, ""}, {"seconds", kindInt, 10}, {"silence", kindInt, 2}, {"lang", kindString, ""}}, fn: func(s *session, a []any) (any, error) {
		return s.listen(a[0].(string), a[1].(int), a[2].(int), a[3].(string))
	}},
	{name: "jump", params: []param{{"context", kindString, ""}, {"exten", kindString, ""}, {"fallback", kindString, ""}, {"login", kindString, ""}}, fn: func(s *session, a []any) (any, error) {
		g := &module.Goto{Context: a[0].(string), Exten: a[1].(string), Fallback: a[2].(string)}
		// A script can log the caller in only as a user whose PIN it
		// checked on this call, as app.auth does.
		if user := a[3].(string); user != "" {
			if user != s.verified {
				return nil, fmt.Errorf("jump: login=%q without a correct check_pin for that user", user)
			}
			g.Caller = &guard.Caller{Authenticated: true, User: user, Name: s.call.Caller().Name, Context: g.Context}
		}
		s.stop = g
		return nil, errStopped
	}},
	{name: "check_pin", params: []param{{"user", kindString, nil}, {"entry", kindString, nil}}, fn: func(s *session, a []any) (any, error) {
		if s.env.dir == nil {
			return false, errors.New("the host has no user directory")
		}
		user := a[0].(string)
		c, known := s.env.dir.Credentials(user)
		ok := known && s.env.pin.Check(user, c, a[1].(string), time.Now())
		if ok {
			s.verified = user
		}
		return ok, nil
	}},
	{name: "digits", event: true, params: []param{{"s", kindString, nil}}, fn: func(_ *session, a []any) (any, error) {
		return prompt.Digits(a[0].(string)), nil
	}},
	{name: "log", event: true, params: []param{{"message", kindString, nil}}, fn: func(s *session, a []any) (any, error) {
		s.env.log.Info("script: "+a[0].(string), "call", s.id())
		return nil, nil
	}},
	{name: "lookup", event: true, params: []param{{"source", kindString, nil}, {"key", kindString, nil}}, fn: func(s *session, a []any) (any, error) {
		if s.env.lookups == nil {
			return nil, module.ErrNoLookups
		}
		rec, err := s.env.lookups.Lookup(s.ctx, a[0].(string), a[1].(string))
		if err != nil || rec == nil {
			return nil, err
		}
		out := make(map[string]any, len(rec))
		for k, v := range rec {
			out[k] = v
		}
		return out, nil
	}},
	{name: "verify", params: []param{{"source", kindString, nil}, {"key", kindString, nil}, {"entry", kindString, nil}}, fn: func(s *session, a []any) (any, error) {
		if s.env.lookups == nil {
			return nil, module.ErrNoLookups
		}
		source, key := a[0].(string), a[1].(string)
		rec, err := s.env.lookups.Lookup(s.ctx, source, key)
		if err != nil {
			return nil, err
		}
		// A key with no record gets the same check and lockout, so
		// that the caller does not learn which keys exist.
		c := module.Credentials{PIN: rec["pin"], TOTP: rec["totp"]}
		return s.env.pin.Check("lookup:"+source+":"+key, c, a[2].(string), time.Now()), nil
	}},
	{name: "store", event: true, params: []param{{"source", kindString, nil}, {"record", kindMap, nil}}, fn: func(s *session, a []any) (any, error) {
		if s.env.lookups == nil {
			return nil, module.ErrNoLookups
		}
		rec := map[string]string{}
		for k, v := range a[1].(map[string]any) {
			rec[k] = fmt.Sprint(v)
		}
		return nil, s.env.lookups.Store(s.ctx, a[0].(string), rec)
	}},
}

// call runs a builtin with arguments that the runtime converted. It
// fills in the defaults and checks the kinds.
//
//   - b: the builtin.
//   - pos: the positional arguments.
//   - named: the named arguments (Starlark only); nil for none.
func (s *session) callBuiltin(b *builtin, pos []any, named map[string]any) (any, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	if s.call == nil && !b.event {
		return nil, fmt.Errorf("%s: an event script has no call", b.name)
	}
	if len(pos) > len(b.params) {
		return nil, fmt.Errorf("%s: %d arguments, want at most %d", b.name, len(pos), len(b.params))
	}
	args := make([]any, len(b.params))
	for i, p := range b.params {
		v, ok := named[p.name]
		if i < len(pos) {
			if ok {
				return nil, fmt.Errorf("%s: %s given twice", b.name, p.name)
			}
			v, ok = pos[i], true
		}
		if !ok || v == nil {
			if p.def == nil {
				return nil, fmt.Errorf("%s: no %s", b.name, p.name)
			}
			v = p.def
		}
		if !kindOf(v, p.kind) {
			return nil, fmt.Errorf("%s: %s is a %T, want a %v", b.name, p.name, v, p.kind)
		}
		args[i] = v
		delete(named, p.name)
	}
	for k := range named {
		return nil, fmt.Errorf("%s: no parameter %s", b.name, k)
	}
	return b.fn(s, args)
}

// kindOf tells if v is of the kind k.
func kindOf(v any, k kind) bool {
	switch v.(type) {
	case string:
		return k == kindString
	case int:
		return k == kindInt
	case bool:
		return k == kindBool
	case map[string]any:
		return k == kindMap
	}
	return false
}

// listen says text, records the answer of the caller, and returns its
// words; "" if the caller said nothing. A key stops the recording.
//
//   - text: the question; "" plays a beep.
//   - secs: the longest answer in seconds.
//   - silence: the quiet time in seconds that ends the answer.
//   - lang: the language of the answer; "" for the default.
func (s *session) listen(text string, secs, silence int, lang string) (any, error) {
	max, err := seconds("seconds", secs, 1, 60)
	if err != nil {
		return nil, err
	}
	quiet, err := seconds("silence", silence, 1, 10)
	if err != nil {
		return nil, err
	}
	if s.env.asr == nil {
		return nil, module.ErrNoRecognizer
	}
	p, keys, err := s.media()
	if err != nil {
		return nil, err
	}
	src := tone.Beep.Source()
	if text != "" {
		if src, err = prompt.SpeakOrBeep(s.ctx, s.env.speaker, text, s.env.log); err != nil {
			return nil, s.fail(err)
		}
	}
	// A key during the question skips the answer.
	if k, err := prompt.PlayUntilKey(s.ctx, p, keys, src); err != nil || k != 0 {
		return "", s.fail(err)
	}
	det := &asr.Detector{Silence: quiet, NoInput: max}
	audio, _, err := prompt.Listen(s.ctx, keys, s.call.Media().Format().Codec, det, max)
	if err != nil {
		return nil, s.fail(err)
	}
	if audio == nil {
		return "", nil
	}
	words, err := s.env.asr.Recognize(s.ctx, audio, lang)
	if err != nil {
		s.env.log.Warn("script: speech recognition", "err", err)
		return "", s.fail(s.ctx.Err())
	}
	return words, nil
}
