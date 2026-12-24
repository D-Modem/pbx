package voicemail

import (
	"context"
	"time"

	"github.com/D-Modem/pbx/module"
)

// leave is app.voicemail. The caller hears the greeting of the box,
// then a beep, and leaves a message. Any key or the end of the call
// ends the message. The caller can press "#" during the greeting to
// skip it.
//
// With the "fax" setting, a caller that is a fax machine goes to the
// fax context with the number of the box, also during the greeting and
// the recording.
//
//   - args: the box (optional; the default is the dialled number).
func leave(a *app, s *session, args []string) error {
	box := module.Dialled(s.ctx)
	if len(args) > 0 && args[0] != "" {
		box = args[0]
	}
	if !a.vm.HasMailbox(box) {
		a.log.Info("voicemail: no box", "box", box)
		return s.call.Hangup(s.ctx, causeUnallocated)
	}
	if a.faxContext != "" {
		s.watchFax()
	}
	if err := s.start(); err != nil {
		return err
	}
	defer s.stop()
	toFax := func() error {
		a.log.Info("voicemail: the caller is a fax machine", "box", box, "context", a.faxContext)
		return &module.Goto{Context: a.faxContext, Exten: box}
	}

	// The greeting: the recorded one, or a spoken one.
	var k byte
	var err error
	if g := a.vm.Greeting(box); g != nil {
		k, err = s.play(g)
	} else {
		k, err = s.say("The person at extension " + spokenNumber(box) +
			" is not available. Please leave a message after the tone. When you are done, hang up or press any key.")
	}
	if s.faxHeard() {
		return toFax()
	}
	if err != nil {
		return nil // the caller hung up
	}
	_ = k // any key skips the rest of the greeting
	if err := s.beep(); err != nil {
		if s.faxHeard() {
			return toFax()
		}
		return nil
	}

	start := time.Now()
	s.watchSilence()
	samples, _, hungUp := s.record(a.maxMessage)
	if s.faxHeard() {
		return toFax()
	}
	samples = trimEnd(samples)
	if len(samples) < int(minMessage/time.Second*8000) && time.Since(start) < minMessage*2 {
		a.log.Info("voicemail: no message", "box", box)
		if !hungUp {
			s.say("No message was left. Goodbye.")
			return s.call.Hangup(s.ctx, causeNormal)
		}
		return nil
	}
	c := s.call.Caller()
	m := module.VoicemailMessage{From: c.User, FromName: clean(c.Name), Time: start}
	err = a.vm.Save(context.WithoutCancel(s.ctx), box, m, samples)
	if err == nil && a.events != nil {
		a.events.Event("voicemail.message", MessageEvent{Mailbox: box, From: m.From, FromName: m.FromName, Time: start, Seconds: len(samples) / 8000})
	}
	if hungUp {
		return err
	}
	if err != nil {
		a.log.Warn("voicemail: save", "box", box, "err", err)
		s.say("Sorry, the message could not be saved. Goodbye.")
	} else {
		s.say("Your message is saved. Goodbye.")
	}
	return s.call.Hangup(s.ctx, causeNormal)
}
