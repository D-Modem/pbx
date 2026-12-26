// Package tty is the app.tty module: a relay between a text caller and
// the text messages of a phone. The caller is a TTY (TDD) or a phone
// with real-time text (RTT, T.140). The caller types; D-PBX decodes the
// Baudot tones, or takes the text, and sends it to the phone of a user
// as SIP MESSAGE. The user replies to the message; D-PBX sends the
// reply to the caller as Baudot tones or as real-time text. Thus a
// hearing user with a usual SIP phone can talk with a deaf caller in
// text.
package tty

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/baudot"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.tty", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// Config is the configuration of app.tty.
type Config struct {
	// Idle is the seconds with no typing after which the text of the
	// caller goes to the phone; default 3. A line end sends it at once.
	Idle int `json:"idle"`
	// MaxWait is the seconds that D-PBX waits for the TTY caller to
	// stop typing before it sends a reply; default 10. Then the reply
	// interrupts.
	MaxWait int `json:"max_wait"`
}

// The texts of the relay. A TTY has only uppercase letters.
const (
	textHello      = "TTY call from %s. Reply to this message to type to the caller."
	textBye        = "The TTY call ended."
	textConnected  = "CONNECTED TO %s. GA"
	textNoPhone    = "SORRY, %s CANNOT TAKE TEXT NOW. SK"
	maxLine        = 200 // the most characters in one message to the phone
	echoGuard      = 300 * time.Millisecond
	carrierPoll    = 100 * time.Millisecond
	carrierHold    = 300 * time.Millisecond
	replyQueue     = 16
	typedQueue     = 64
	causeNormal    = 16
	causeRejected  = 21
	causeNoService = 63
)

// App is the TTY relay.
type App struct {
	cfg     Config
	log     *slog.Logger
	texts   module.Texter
	inboxes module.Inboxes
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Provision reads the configuration, and checks that the host sends
// and takes text messages.
func (a *App) Provision(host module.Host) error {
	if err := host.Decode(&a.cfg); err != nil {
		return fmt.Errorf("app.tty: %w", err)
	}
	if a.cfg.Idle <= 0 {
		a.cfg.Idle = 3
	}
	if a.cfg.MaxWait <= 0 {
		a.cfg.MaxWait = 10
	}
	a.log = host.Logger()
	var ok1, ok2 bool
	a.texts, ok1 = host.(module.Texter)
	a.inboxes, ok2 = host.(module.Inboxes)
	if !ok1 || !ok2 {
		return errors.New("app.tty: the host has no text messages")
	}
	return nil
}

// Run relays a TTY call to the phone of a user until the caller hangs
// up.
//
//   - args: args[0] is the phone, for example "sip:201", or
//     "sip:201@acme" for a user of a tenant.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 || !strings.HasPrefix(args[0], "sip:") {
		return errors.Join(errors.New("app.tty: the argument must be a phone, for example sip:201"), call.Hangup(ctx, causeRejected))
	}
	target := args[0]
	user := strings.TrimPrefix(target, "sip:")
	caller := call.Caller().User
	if caller == "" {
		caller = "an unknown number"
	}
	rc, rtt := module.As[module.RTTCall](call)
	if rtt && rc.RTTOffered() {
		rc.AcceptRTT() // an error answers with no text: the caller is a TTY
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	r := &relay{app: a, call: call, target: target, user: user, caller: caller,
		replies: make(chan string, replyQueue), typed: make(chan []byte, typedQueue)}
	if rtt && rc.RTTMedia() != nil {
		r.term = &rttTerm{text: rc.RTTMedia()}
	} else {
		r.term = &ttyTerm{call: call, enc: baudot.NewEncoder(), play: tone.NewPlayer(call.Media())}
	}
	return r.run(ctx)
}

// terminal is the side of the caller: a TTY with Baudot tones, or a
// phone with real-time text.
type terminal interface {
	// listen sends the characters of the caller to typed until the
	// call ends. A line end is CR LF or LF.
	listen(ctx context.Context, typed chan<- []byte)
	// say sends a text to the caller, and a line end after it.
	say(ctx context.Context, text string)
	// typing tells if the caller types now: a TTY line is half duplex.
	typing() bool
}

// relay is the state of one TTY call.
type relay struct {
	app                  *App
	call                 module.Call
	target, user, caller string
	addr                 string // the inbox of the call: the sender of the messages to the phone

	term    terminal
	replies chan string // the texts of the user to the caller
	typed   chan []byte // the characters of the caller
}

// run opens the inbox, tells the user, and relays until the caller
// hangs up.
func (r *relay) run(ctx context.Context) error {
	var b [4]byte
	rand.Read(b[:])
	r.addr = "tty-" + hex.EncodeToString(b[:])
	closeInbox, err := r.app.inboxes.OpenInbox(r.addr, r.take)
	if err != nil {
		return errors.Join(err, r.call.Hangup(ctx, causeNoService))
	}
	defer closeInbox()

	if err := r.send(ctx, fmt.Sprintf(textHello, r.caller)); err != nil {
		r.app.log.Warn("app.tty: the phone does not take text", "target", r.target, "err", err)
		r.term.say(ctx, fmt.Sprintf(textNoPhone, r.user))
		return r.call.Hangup(ctx, causeNormal)
	}
	r.app.log.Info("app.tty: relay", "caller", r.caller, "target", r.target, "inbox", r.addr)
	r.term.say(ctx, fmt.Sprintf(textConnected, r.user))

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.term.listen(ctx, r.typed)
	}()
	idle := time.NewTimer(time.Hour)
	idle.Stop()
	var line []byte
	flush := func() {
		if text := cleanLine(line); text != "" {
			if err := r.send(ctx, text); err != nil {
				r.app.log.Warn("app.tty: message to the phone", "target", r.target, "err", err)
			}
		}
		line = line[:0]
	}
	for {
		select {
		case <-done:
			flush()
			if err := r.send(context.WithoutCancel(ctx), textBye); err != nil {
				r.app.log.Warn("app.tty: message to the phone", "target", r.target, "err", err)
			}
			return nil
		case b := <-r.typed:
			line = appendTyped(line, b)
			if strings.ContainsAny(string(b), "\r\n") || len(line) >= maxLine {
				flush()
				idle.Stop()
			} else {
				idle.Reset(time.Duration(r.app.cfg.Idle) * time.Second)
			}
		case <-idle.C:
			flush()
		case text := <-r.replies:
			r.waitTurn(ctx)
			r.term.say(ctx, text)
		}
	}
}

// take gets a message to the inbox. Only the user of the relay can
// type to the caller; D-PBX drops other messages.
func (r *relay) take(t module.Text) {
	if t.From != r.user {
		r.app.log.Warn("app.tty: message from another user dropped", "inbox", r.addr, "from", t.From)
		return
	}
	select {
	case r.replies <- t.Body:
	default:
		r.app.log.Warn("app.tty: too many replies; one dropped", "inbox", r.addr)
	}
}

// send sends a text to the phone of the user.
func (r *relay) send(ctx context.Context, text string) error {
	return r.app.texts.SendText(ctx, r.target, module.Text{
		From: r.addr, Name: "TTY " + r.caller, To: r.user, Body: text,
	})
}

// waitTurn waits until the caller stops typing, for at most MaxWait:
// a TTY line is half duplex.
func (r *relay) waitTurn(ctx context.Context) {
	limit := time.Now().Add(time.Duration(r.app.cfg.MaxWait) * time.Second)
	for r.term.typing() && time.Now().Before(limit) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(carrierPoll):
		}
	}
}

// ttyTerm is a TTY caller: Baudot tones in the audio of the call.
type ttyTerm struct {
	call module.Call
	enc  *baudot.Encoder
	play *tone.Player

	carrier atomic.Int64 // the last time (UnixNano) that the caller sent a TTY tone
	quiet   atomic.Int64 // the decoder skips the audio until this time (UnixNano): the echo of a reply
}

// typing tells if the caller sent a TTY tone in the last 300 ms. A
// frame with no tone, or no frame, ends it.
func (r *ttyTerm) typing() bool {
	return time.Since(time.Unix(0, r.carrier.Load())) < carrierHold
}

// say sends text to the TTY as Baudot tones, in real time. The decoder
// skips the audio of the caller meanwhile, so that the echo of the
// line does not come back as typing.
func (r *ttyTerm) say(ctx context.Context, text string) {
	sound := r.enc.Encode(text)
	r.quiet.Store(time.Now().Add(time.Duration(len(sound))*time.Second/baudot.Rate + echoGuard).UnixNano())
	_ = r.play.Play(ctx, &samples{s: sound}, 0)
}

// listen decodes the audio of the caller until the call ends, and
// sends the characters to typed.
func (r *ttyTerm) listen(ctx context.Context, typed chan<- []byte) {
	ep := r.call.Media()
	decode := g711.DecodeULaw
	if ep.Format().Codec == media.CodecPCMA {
		decode = g711.DecodeALaw
	}
	dec := baudot.NewDecoder()
	pcm := make([]int16, 0, 320)
	var out []byte
	for {
		f, err := ep.ReadFrame(ctx)
		if err != nil {
			return
		}
		if f.Event || time.Now().UnixNano() < r.quiet.Load() {
			f.Release()
			continue
		}
		pcm = pcm[:0]
		for _, b := range f.Payload {
			pcm = append(pcm, decode(b))
		}
		f.Release()
		out = dec.Write(pcm, out[:0])
		if dec.Carrier() {
			r.carrier.Store(time.Now().UnixNano())
		}
		if len(out) > 0 {
			select {
			case typed <- append([]byte(nil), out...):
			case <-ctx.Done():
				return
			}
		}
	}
}

// rttTerm is a caller with real-time text (T.140). It types and reads
// at the same time, so it never waits for its turn.
type rttTerm struct {
	text media.TextEndpoint
}

// typing is always false: real-time text is full duplex.
func (*rttTerm) typing() bool { return false }

// say sends a text and a line end.
func (r *rttTerm) say(ctx context.Context, text string) {
	r.text.WriteText(ctx, text+string(media.TextNewLine))
}

// listen reads the text of the caller until the call ends, and sends
// it to typed. The line end of T.140 becomes LF.
func (r *rttTerm) listen(ctx context.Context, typed chan<- []byte) {
	for {
		t, err := r.text.ReadText(ctx)
		if err != nil {
			return
		}
		t = strings.ReplaceAll(t, string(media.TextNewLine), "\n")
		select {
		case typed <- []byte(t):
		case <-ctx.Done():
			return
		}
	}
}

// appendTyped adds characters of the caller to the line that waits. An
// erase character removes the last character of the line.
func appendTyped(line, typed []byte) []byte {
	for len(typed) > 0 {
		if typed[0] != media.TextErase {
			line = append(line, typed[0])
			typed = typed[1:]
			continue
		}
		typed = typed[1:]
		if len(line) > 0 {
			_, n := utf8.DecodeLastRune(line)
			line = line[:len(line)-n]
		}
	}
	return line
}

// cleanLine makes a message of the characters of the caller: a line
// end and a bell become a space, and the spaces at the ends go.
func cleanLine(line []byte) string {
	s := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\a' {
			return ' '
		}
		return r
	}, string(line))
	return strings.Join(strings.Fields(s), " ")
}

// samples is a tone.Source of the samples of one text.
type samples struct{ s []int16 }

// Read copies the next samples to p.
func (s *samples) Read(p []int16) int {
	n := copy(p, s.s)
	s.s = s.s[n:]
	return n
}
