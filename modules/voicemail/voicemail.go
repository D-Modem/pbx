// Package voicemail has the voicemail apps:
//
//   - app.voicemail: the caller leaves a message in a box
//   - app.vmmain: the owner of a box listens to the messages and
//     records the greeting
//
// The boxes are in the voicemail store of the core (module.Voicemail).
// The prompts come from the text-to-speech engine of the core.
package voicemail

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/pin"
)

func init() {
	module.RegisterApp("app.voicemail", provision(leave))
	module.RegisterApp("app.vmmain", provision(listen))
}

// The Q.850 causes of the apps.
const (
	causeNormal       = 16
	causeUnallocated  = 1  // no such box
	causeRejected     = 21 // not the owner of the box
	minMessage        = 700 * time.Millisecond
	maxGreeting       = 60 * time.Second
	defaultMaxMessage = 3 * time.Minute
)

// app is what the voicemail apps take from the host.
type app struct {
	vm      module.Voicemail
	speaker module.Speaker
	log     *slog.Logger
	// dir and pin check the PIN of a notify call; dir is nil when the
	// host has no users.
	dir module.Directory
	pin *pin.Checker
	// maxMessage is the longest message.
	maxMessage time.Duration
	// faxContext is the context that a fax caller goes to; "" for no
	// fax detection.
	faxContext string
	// faxSilence is the silence after the beep that shows a fax sent by
	// hand; 0 for none.
	faxSilence time.Duration
	// events gets a "voicemail.message" event for each new message;
	// nil for none.
	events module.EventSink
}

// MessageEvent is the data of a "voicemail.message" event.
type MessageEvent struct {
	Mailbox  string    `json:"mailbox"`
	From     string    `json:"from"`
	FromName string    `json:"from_name,omitempty"`
	Time     time.Time `json:"time"`
	Seconds  int       `json:"seconds"` // the length of the message
}

// config is the configuration of app.voicemail.
type config struct {
	// Fax is the dialplan context of a caller that is a fax machine.
	// When app.voicemail hears the calling tone of a fax (CNG), or the
	// caller asks for T.38, the call goes to this context with the
	// number of the box. Empty: no fax detection.
	Fax string `json:"fax"`
	// FaxSilence is the seconds of silence after the beep that send the
	// call to Fax: a fax machine that a person started by hand sends no
	// calling tone, and waits for the answer tone of a fax. Default 5;
	// -1 turns it off.
	FaxSilence int `json:"fax_silence"`
}

// defaultFaxSilence is the default of config.FaxSilence.
const defaultFaxSilence = 5

// maxer is the optional interface of a store that limits the length of
// a message.
type maxer interface{ MaxDuration() time.Duration }

// provision makes the run function of an app.
func provision(run func(a *app, s *session, args []string) error) func(module.Host) (module.RunFunc, error) {
	return func(host module.Host) (module.RunFunc, error) {
		vm, ok := host.(module.Voicemail)
		if !ok {
			return nil, errors.New("voicemail: the host has no voicemail store")
		}
		sp, _ := host.(module.Speaker)
		dir, _ := host.(module.Directory)
		events, _ := host.(module.EventSink)
		var cfg config
		if err := host.Decode(&cfg); err != nil {
			return nil, err
		}
		a := &app{vm: vm, speaker: sp, log: host.Logger(), dir: dir, pin: &pin.Default, maxMessage: defaultMaxMessage, faxContext: cfg.Fax, events: events}
		switch {
		case cfg.Fax == "" || cfg.FaxSilence < 0:
		case cfg.FaxSilence == 0:
			a.faxSilence = defaultFaxSilence * time.Second
		default:
			a.faxSilence = time.Duration(cfg.FaxSilence) * time.Second
		}
		return func(ctx context.Context, call module.Call, args []string) error {
			if m, ok := a.vm.(maxer); ok {
				a.maxMessage = m.MaxDuration()
			}
			return run(a, &session{a: a, ctx: ctx, call: call}, args)
		}, nil
	}
}

// session is one call of an app.
type session struct {
	a    *app
	ctx  context.Context
	call module.Call
	p    *tone.Player
	keys *dtmf.Reader
	// Fax detection (watchFax): the watcher of the audio of the
	// caller, the flag of a fax, and the end of the work of the app.
	fax    *tone.FaxWatcher
	isFax  atomic.Bool
	cancel context.CancelFunc
	// The silence watch of the recording (watchSilence): the silence
	// to wait for, the silence so far, and if the caller made a sound.
	silenceMu sync.Mutex
	silence   time.Duration
	quiet     time.Duration
	sound     bool
}

// start answers the call and starts the player and the key reader.
// Call stop when the app returns.
func (s *session) start() error {
	if err := s.call.Answer(s.ctx); err != nil {
		return err
	}
	s.p = tone.NewPlayer(s.call.Media())
	s.keys = dtmf.NewReader(s.ctx, s.call.Media())
	s.setTap(nil)
	return nil
}

// stop stops the key reader and the fax detection.
func (s *session) stop() {
	if s.keys != nil {
		s.keys.Stop()
	}
	if s.cancel != nil {
		s.cancel()
	}
}

// watchFax turns on fax detection. A CNG tone from the caller, or a
// request of the caller to change to T.38, ends the work of the app:
// its prompts and its recording stop, and faxHeard is true. Call it
// before start.
func (s *session) watchFax() {
	s.ctx, s.cancel = context.WithCancel(s.ctx)
	s.fax = tone.NewFaxWatcher(0)
	r, ok := module.As[module.FaxRelay](s.call)
	if !ok {
		return
	}
	switches, ctx := r.T38Switches(), s.ctx
	go func() {
		select {
		case sw := <-switches:
			// Refuse: the fax continues on audio, which the fax
			// receiver takes.
			sw.Reply(module.T38Params{}, false)
			s.faxFound("T.38 request")
		case <-ctx.Done():
		}
	}()
}

// faxFound records a fax caller and stops the work of the app.
//
//   - why: what showed the fax, for the log.
func (s *session) faxFound(why string) {
	if s.isFax.CompareAndSwap(false, true) {
		s.a.log.Info("voicemail: fax caller", "by", why)
		s.cancel()
	}
}

// watchSilence starts the silence watch: if the caller makes no sound
// for the silence time of the app from now, the caller is a fax that a
// person started by hand. Call it before the recording.
func (s *session) watchSilence() {
	if s.fax == nil || s.a.faxSilence <= 0 {
		return
	}
	s.silenceMu.Lock()
	s.silence, s.quiet, s.sound = s.a.faxSilence, 0, false
	s.silenceMu.Unlock()
}

// feedSilence checks one frame for the silence watch. A frame of comfort
// noise is silence; a key press is a sound.
func (s *session) feedSilence(f *media.Frame) {
	s.silenceMu.Lock()
	defer s.silenceMu.Unlock()
	if s.silence <= 0 || s.sound {
		return
	}
	if f.Event || (!f.CN && tone.Level(f.Format.Codec, f.Payload) >= tone.SilenceLevel) {
		s.sound = true
		return
	}
	if f.CN {
		s.quiet += 20 * time.Millisecond // one packet of comfort noise
	} else {
		s.quiet += time.Duration(len(f.Payload)) * time.Second / 8000 // G.711: one byte for each sample
	}
	if s.quiet >= s.silence {
		s.silence = 0
		s.faxFound("silence after the beep")
	}
}

// faxHeard tells if the caller is a fax machine.
func (s *session) faxHeard() bool { return s.isFax.Load() }

// setTap sets the function that gets each frame of the caller, after
// the fax watcher.
//
//   - fn: the function; nil for none.
func (s *session) setTap(fn func(f *media.Frame)) {
	if s.fax == nil {
		s.keys.Tap(fn)
		return
	}
	s.keys.Tap(func(f *media.Frame) {
		if !f.CN && !f.Event && s.fax.Feed(f.Format.Codec, f.Payload) {
			s.faxFound("CNG tone")
		}
		s.feedSilence(f)
		if fn != nil {
			fn(f)
		}
	})
}

// speech returns the speech of a text, or a beep with no speech engine.
func (s *session) speech(text string) (tone.Source, error) {
	return prompt.SpeakOrBeep(s.ctx, s.a.speaker, text, s.a.log)
}

// say says a text. A key stops the speech; say returns the key, or 0.
func (s *session) say(text string) (byte, error) {
	src, err := s.speech(text)
	if err != nil {
		return 0, err
	}
	return prompt.PlayUntilKey(s.ctx, s.p, s.keys, src)
}

// ask says a text and waits for one key. It returns 0 after wait with
// no key.
func (s *session) ask(text string, wait time.Duration) (byte, error) {
	k, err := s.say(text)
	if err != nil || k != 0 {
		return k, err
	}
	k, err = s.keys.Next(s.ctx, wait)
	if errors.Is(err, dtmf.ErrTimeout) {
		return 0, nil
	}
	return k, err
}

// play plays samples. A key stops them; play returns the key, or 0.
func (s *session) play(samples []int16) (byte, error) {
	return prompt.PlayUntilKey(s.ctx, s.p, s.keys, tone.Samples(samples))
}

// beep plays the tone before a recording.
func (s *session) beep() error {
	return s.p.Play(s.ctx, tone.Concat(tone.Beep.Source(), tone.Silence(100*time.Millisecond)), 0)
}

// record records the caller until a key, the end of the call, or max.
// It returns the samples, and the key that ended the recording, or 0.
// A caller that hangs up keeps the recording: hungUp is then true.
func (s *session) record(max time.Duration) (samples []int16, key byte, hungUp bool) {
	var mu sync.Mutex
	limit := int(max / time.Second * 8000)
	decode := g711.DecodeULaw
	if s.call.Media().Format().Codec == media.CodecPCMA {
		decode = g711.DecodeALaw
	}
	full := make(chan struct{})
	var once sync.Once
	s.keys.Flush()
	s.setTap(func(f *media.Frame) {
		if f.CN {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, b := range f.Payload {
			if len(samples) >= limit {
				once.Do(func() { close(full) })
				return
			}
			samples = append(samples, decode(b))
		}
	})
	defer s.setTap(nil)

	// Wait for a key on a context that a full recording cancels.
	nctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	type result struct {
		k   byte
		err error
	}
	res := make(chan result, 1)
	go func() {
		k, err := s.keys.Next(nctx, max+time.Second)
		res <- result{k, err}
	}()
	var r result
	select {
	case r = <-res:
	case <-full:
		cancel()
		<-res // the key reader is free again
	}
	key = r.k
	hungUp = r.err != nil && !errors.Is(r.err, dtmf.ErrTimeout) && (s.ctx.Err() != nil || nctx.Err() == nil)
	s.setTap(nil)
	mu.Lock()
	defer mu.Unlock()
	return samples, key, hungUp
}

// spokenNumber returns a number for the speech engine, one digit at a
// time.
func spokenNumber(n string) string { return prompt.Digits(n) }

// plural returns "1 new message" or "2 new messages".
func plural(n int, what string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s message", what)
	}
	return fmt.Sprintf("%d %s messages", n, what)
}

// trimEnd removes the last 250 ms of a recording, which often holds the
// key press or the hang-up click.
func trimEnd(samples []int16) []int16 {
	return samples[:max(0, len(samples)-2000)]
}

// clean removes the characters that are not safe to speak.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 {
			return -1
		}
		return r
	}, s)
}
