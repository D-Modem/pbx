package modem

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/D-Modem/dmodem-go/pump"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// DialBack is the configuration of dial-back security. When the modems
// connect, the caller logs in with a user name and a password. The PBX
// then hangs up and calls back the stored number of the user. The data
// side starts on the callback, not on the first call.
type DialBack struct {
	// Users are fixed users, by user name.
	Users map[string]DialBackUser `json:"users"`
	// Clients lets the clients of the BBS log in with their passwords.
	// The callback goes to the first number of the client that Numbers
	// allows. It needs the "store" object of the server.
	Clients bool `json:"clients"`
	// Target is the dial target of the callback. "{number}" is the
	// number. The default is "{number}" (the routes of the outgoing
	// calls).
	Target string `json:"target"`
	// Caller is the user that makes the callback, for the toll fraud
	// policy. The default is "dialback".
	Caller string `json:"caller"`
	// From is the caller ID of the callback. Empty: no caller ID.
	From string `json:"from"`
	// Numbers are the prefixes of the numbers that a callback can dial,
	// for example ["1", "+1"]. Empty: all numbers.
	Numbers []string `json:"numbers"`
	// Delay is the time in seconds from the hangup to the callback, so
	// that the line of the caller is free. The default is 5.
	Delay int `json:"delay"`
	// Ring is the time in seconds that the callback rings. The default
	// is 45.
	Ring int `json:"ring"`
	// Tries is the number of callbacks when a callback is not answered.
	// The default is 2.
	Tries int `json:"tries"`
	// Timeout is the time in seconds for the log-in. The default is 60.
	Timeout int `json:"timeout"`
}

// DialBackUser is a fixed user of dial-back.
type DialBackUser struct {
	Password string `json:"password"`
	Number   string `json:"number"` // the number of the callback
}

// The limits of the log-in.
const (
	loginTries  = 3  // wrong passwords before the PBX hangs up
	loginMaxLen = 64 // the longest user name or password
)

// withDefaults returns the configuration with the default values set.
func (d DialBack) withDefaults() DialBack {
	if d.Target == "" {
		d.Target = "{number}"
	}
	if d.Caller == "" {
		d.Caller = "dialback"
	}
	for _, v := range []struct {
		p   *int
		def int
	}{{&d.Delay, 5}, {&d.Ring, 45}, {&d.Tries, 2}, {&d.Timeout, 60}} {
		if *v.p <= 0 {
			*v.p = v.def
		}
	}
	return d
}

// allowed tells if a callback can dial a number: it must start with
// one of the prefixes of Numbers, if there are prefixes.
//
//   - number: the number of the callback.
func (d *DialBack) allowed(number string) bool {
	if number == "" {
		return false
	}
	if len(d.Numbers) == 0 {
		return true
	}
	for _, p := range d.Numbers {
		if strings.HasPrefix(number, p) {
			return true
		}
	}
	return false
}

// checkDialBack checks the dial-back configuration of a call.
//
//   - d: the configuration; nil means no dial-back.
func (a *App) checkDialBack(d *DialBack) error {
	switch {
	case d == nil:
		return errors.New("app.modem: dialback=yes needs the \"dial_back\" object")
	case len(d.Users) == 0 && !d.Clients:
		return errors.New("app.modem: dial_back needs users or clients")
	case a.sw == nil:
		return errors.New("app.modem: dial_back needs the switch to make the callback")
	case !strings.Contains(d.withDefaults().Target, "{number}"):
		return errors.New("app.modem: the dial_back target has no {number}")
	}
	return nil
}

// callBack is a callback that a log-in asked for.
type callBack struct {
	user, number string
}

// callBack returns the callback that the log-in asked for, or nil.
func (s *session) callBack() *callBack {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.back
}

// login asks for the user name and the password on the line. When
// they are correct, it tells the caller about the callback and hangs
// up. Else it hangs up after loginTries tries or the timeout.
//
//   - line: the data of the modem.
func (s *session) login(ctx context.Context, line io.ReadWriter) {
	d := s.cfg.DialBack.withDefaults()
	// At the timeout, the hangup makes the read of the line fail.
	t := time.AfterFunc(time.Duration(d.Timeout)*time.Second, s.m.Hangup)
	defer t.Stop()
	defer s.m.Hangup()
	say := func(text string) error {
		_, err := io.WriteString(line, text)
		return err
	}
	if say("\r\nD-PBX dial-back\r\n") != nil {
		return
	}
	for try := 0; try < loginTries; try++ {
		if say("\r\nUser: ") != nil {
			return
		}
		user, err := readLine(line, true)
		if err != nil {
			return
		}
		if say("Password: ") != nil {
			return
		}
		password, err := readLine(line, false)
		if err != nil {
			return
		}
		number, ok := s.app.checkLogin(ctx, &d, user, password)
		if !ok {
			s.log.Info("app.modem: dial-back log-in failed", "user", user)
			// The delay makes guesses slow.
			time.Sleep(time.Second)
			if say("\r\nLogin incorrect\r\n") != nil {
				return
			}
			continue
		}
		s.log.Info("app.modem: dial-back log-in", "user", user, "number", number)
		s.mu.Lock()
		s.back = &callBack{user: user, number: number}
		s.mu.Unlock()
		say(fmt.Sprintf("\r\nOK. Hang up now. The PBX calls %s in %d seconds.\r\n", mask(number), d.Delay))
		s.drain()
		return
	}
	say("\r\nToo many tries\r\n")
	s.drain()
}

// drain waits until the modem sent the data that waits in it, for at
// most 5 seconds.
func (s *session) drain() {
	for end := time.Now().Add(5 * time.Second); s.m.Pending() > 0 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	// The last characters are still in the modulator.
	time.Sleep(200 * time.Millisecond)
}

// mask returns a number with all digits but the last four hidden, so
// that the caller can check the number and a listener cannot read it.
//
//   - number: the number of the callback.
func mask(number string) string {
	if len(number) <= 4 {
		return number
	}
	return strings.Repeat("*", len(number)-4) + number[len(number)-4:]
}

// readLine reads one line that the caller keys, up to a carriage
// return. Backspace and delete remove the last character. Other control
// characters are ignored.
//
//   - rw: the line.
//   - echo: true sends each character back; false sends nothing (a
//     password).
func readLine(rw io.ReadWriter, echo bool) (string, error) {
	var b []byte
	c := make([]byte, 1)
	for {
		if _, err := rw.Read(c); err != nil {
			return "", err
		}
		switch ch := c[0] & 0x7f; {
		case ch == '\r':
			_, err := io.WriteString(rw, "\r\n")
			return string(b), err
		case ch == '\b' || ch == 0x7f:
			if len(b) > 0 {
				b = b[:len(b)-1]
				if echo {
					io.WriteString(rw, "\b \b")
				}
			}
		case ch < ' ' || len(b) >= loginMaxLen:
			// A line feed after the carriage return, or too long.
		default:
			b = append(b, ch)
			if echo {
				rw.Write([]byte{ch})
			}
		}
	}
}

// checkLogin checks a user name and a password against the fixed users,
// then against the clients. It returns the number of the callback.
//
//   - d: the dial-back configuration.
//   - user: the user name.
//   - password: the password.
func (a *App) checkLogin(ctx context.Context, d *DialBack, user, password string) (string, bool) {
	if u, ok := d.Users[user]; ok {
		if subtle.ConstantTimeCompare([]byte(u.Password), []byte(password)) == 1 && d.allowed(u.Number) {
			return u.Number, true
		}
		return "", false
	}
	if !d.Clients || a.logins == nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	numbers, err := a.logins.Login(ctx, user, password)
	if err != nil {
		if errors.Is(err, module.ErrNoLogins) {
			a.log.Warn("app.modem: dial-back", "err", err)
		}
		return "", false
	}
	for _, n := range numbers {
		if d.allowed(n) {
			return n, true
		}
	}
	a.log.Info("app.modem: dial-back: the client has no number that a callback can dial", "user", user)
	return "", false
}

// callBackRun makes the callback and runs the modem and the data side
// on it. It tries again when the callback fails.
//
//   - ctx: stops the callback (Close).
//   - cfg: the settings of the first call.
//   - mod: the fastest modulation.
//   - back: the user and the number.
func (a *App) callBackRun(ctx context.Context, cfg Config, mod pump.ID, back *callBack) {
	d := cfg.DialBack.withDefaults()
	cfg.DialBack = nil // the data side of the callback is the normal one
	target := strings.ReplaceAll(d.Target, "{number}", back.number)
	opts := module.DialOptions{
		Caller: guard.Caller{Authenticated: true, User: d.Caller}, From: d.From,
		Mode: media.ModeData, Formats: []media.Format{media.G711u20, media.G711a20},
	}
	log := a.log.With("user", back.user, "number", back.number)
	for try := 1; try <= d.Tries; try++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(d.Delay) * time.Second):
		}
		rctx, cancel := context.WithTimeout(ctx, time.Duration(d.Ring)*time.Second)
		leg, err := a.sw.Dial(rctx, target, opts)
		cancel()
		if err != nil {
			log.Info("app.modem: dial-back: the callback failed", "try", try, "err", err)
			continue
		}
		reason, err := a.callBackLeg(ctx, cfg, mod, back, leg)
		log.Info("app.modem: dial-back: the callback ended", "reason", reason, "err", err)
		return
	}
	log.Warn("app.modem: dial-back: no callback was answered", "tries", d.Tries)
}

// callBackLeg runs the modem and the data side on an answered
// callback, then hangs it up. It returns the reason of the end.
//
//   - ctx: stops the callback.
//   - cfg: the settings of the data side.
//   - mod: the fastest modulation.
//   - back: the user and the number.
//   - leg: the answered callback.
func (a *App) callBackLeg(ctx context.Context, cfg Config, mod pump.ID, back *callBack, leg module.Leg) (string, error) {
	defer leg.Hangup(context.WithoutCancel(ctx), causeNormal)
	ep := leg.Media()
	law, ok := lawOf(ep.Format())
	if !ok {
		return "", fmt.Errorf("app.modem: the callback codec %v is not G.711", ep.Format().Codec)
	}
	// The data side gets the user name as the caller ID: the number
	// is the number that the PBX called.
	s := a.newSession(cfg, leg.ID(), back.user, back.number)
	return s.run(ctx, ep, law, mod, true)
}
