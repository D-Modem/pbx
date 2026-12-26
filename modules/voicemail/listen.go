package voicemail

import (
	"fmt"
	"time"

	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/module"
)

// The keys of app.vmmain, as in most voicemail systems.
const (
	keyPrevious = '4'
	keyRepeat   = '5'
	keyNext     = '6'
	keyDelete   = '7'
	keySave     = '9'
	keyGreeting = '0'
	keyQuit     = '#'
)

// menuWait is how long app.vmmain waits for a key after a menu.
const menuWait = 8 * time.Second

// listen is app.vmmain. The owner of a box listens to its messages.
// Only a caller that logged in as the box user can open the box; a
// caller from elsewhere uses app.auth first.
//
// Keys: 4 previous, 5 repeat, 6 next, 7 delete, 9 save, 0 record the
// greeting, # hang up. A message counts as heard after it is played.
//
//   - args: the box (optional; the default is the user of the caller),
//     or "notify" for a notify call (unlock).
func listen(a *app, s *session, args []string) error {
	if len(args) > 0 && args[0] == argNotify {
		return unlock(a, s, module.Dialled(s.ctx))
	}
	c := s.call.Caller()
	box := c.User
	if len(args) > 0 && args[0] != "" {
		box = args[0]
	}
	if !c.Authenticated || c.Trunk != "" || c.User != box {
		a.log.Info("voicemail: box refused", "box", box, "user", c.User)
		return s.call.Hangup(s.ctx, causeRejected)
	}
	if !a.vm.HasMailbox(box) {
		return s.call.Hangup(s.ctx, causeUnallocated)
	}
	if err := s.start(); err != nil {
		return err
	}
	return s.openBox(box)
}

// openBox runs the menu of an open box, then says goodbye and hangs
// up. The call is answered.
func (s *session) openBox(box string) error {
	defer s.stop()
	err := s.mailbox(box)
	if err != nil && s.ctx.Err() == nil {
		s.a.log.Warn("voicemail: mailbox", "box", box, "err", err)
	}
	if s.ctx.Err() != nil {
		return nil // the caller hung up
	}
	s.say("Goodbye.")
	return s.call.Hangup(s.ctx, causeNormal)
}

// argNotify is the argument of app.vmmain on the route of a notify
// call.
const argNotify = "notify"

// The texts of a notify call.
const (
	textNotify   = "This is the voicemail of box %s. You have %s. To listen, enter your PIN, then press pound."
	textBadPIN   = "That PIN is not correct."
	textNotFound = "This box has no PIN. Call your voicemail from your phone. Goodbye."
)

// unlock is app.vmmain on a notify call (service/voicemail Notify): the
// call is not from the phone of the box user, so the user keys the PIN
// of the box user first. Three wrong PINs end the call. The lockout of
// the PIN check is the same as for app.auth.
//
//   - box: the box, which is the dialled number of the notify call.
func unlock(a *app, s *session, box string) error {
	if !a.vm.HasMailbox(box) {
		return s.call.Hangup(s.ctx, causeUnallocated)
	}
	if err := s.start(); err != nil {
		return err
	}
	var creds module.Credentials
	known := false
	if a.dir != nil {
		creds, known = a.dir.Credentials(box)
	}
	if !known || (creds.PIN == "" && creds.TOTP == "") {
		defer s.stop()
		a.log.Warn("voicemail: notify: the box user has no PIN", "box", box)
		s.say(textNotFound)
		return s.call.Hangup(s.ctx, causeRejected)
	}
	n, _ := a.vm.Counts(box)
	text := fmt.Sprintf(textNotify, spokenNumber(box), plural(n, "new"))
	for range 3 {
		src, err := s.speech(text)
		if err != nil {
			s.stop()
			return nil
		}
		entry, err := prompt.Ask(s.ctx, s.p, s.keys, src, prompt.Entry{Max: 32, End: '#', Wait: 10 * time.Second, Between: 5 * time.Second})
		if s.ctx.Err() != nil {
			s.stop()
			return nil // the user hung up
		}
		if err == nil && a.pin.Check(box, creds, entry, time.Now()) {
			a.log.Info("voicemail: notify: box opened", "box", box)
			return s.openBox(box)
		}
		text = textBadPIN + " " + fmt.Sprintf(textNotify, spokenNumber(box), plural(n, "new"))
	}
	defer s.stop()
	a.log.Info("voicemail: notify: wrong PIN", "box", box)
	s.say("Goodbye.")
	return s.call.Hangup(s.ctx, causeRejected)
}

// mailbox runs the menu of a box until the caller quits.
func (s *session) mailbox(box string) error {
	ms, err := s.a.vm.Messages(box)
	if err != nil {
		return err
	}
	n, o := countNew(ms)
	// An ADSI phone also shows the counts on its display.
	if sc, ok := module.As[module.Screen](s.call); ok {
		sc.ShowText(s.ctx, []string{"Voicemail " + box, fmt.Sprintf("%d new, %d old", n, o)})
	}
	intro := fmt.Sprintf("You have %s and %s.", plural(n, "new"), plural(o, "old"))
	if _, err := s.say(intro); err != nil {
		return err
	}

	i, idle := 0, 0
	play := len(ms) > 0 // play message i before its menu
	for idle < 3 {
		var k byte
		if i < len(ms) && play {
			if k, err = s.playMessage(box, i, ms); err != nil {
				return err
			}
			ms[i].New = false
		}
		play = false
		if k == 0 {
			text := "Press 5 to repeat, 7 to delete, 9 to save, 4 for the previous message, 6 for the next message, 0 to record your greeting, or pound to hang up."
			if i >= len(ms) {
				text = "No more messages. Press 4 for the previous message, 0 to record your greeting, or pound to hang up."
			}
			if k, err = s.ask(text, menuWait); err != nil {
				return err
			}
		}
		switch k {
		case 0:
			idle++
		case keyQuit:
			return nil
		case keyRepeat:
			play = i < len(ms)
		case keyPrevious:
			if i > 0 {
				i--
				play = true
			}
		case keyNext, keySave:
			if i < len(ms) {
				i++
				play = i < len(ms)
			}
		case keyDelete:
			if i < len(ms) {
				if err := s.a.vm.Delete(box, ms[i].ID); err != nil {
					return err
				}
				ms = append(ms[:i], ms[i+1:]...)
				if _, err := s.say("Message deleted."); err != nil {
					return err
				}
				play = i < len(ms)
			}
		case keyGreeting:
			if err := s.greeting(box); err != nil {
				return err
			}
		}
		if k != 0 {
			idle = 0
		}
	}
	return nil
}

// countNew counts the new and the old messages.
func countNew(ms []module.VoicemailMessage) (n, o int) {
	for _, m := range ms {
		if m.New {
			n++
		} else {
			o++
		}
	}
	return n, o
}

// playMessage says who left message i and when, plays it, and marks it
// heard. It returns a key that stopped it, or 0.
func (s *session) playMessage(box string, i int, ms []module.VoicemailMessage) (byte, error) {
	m := ms[i]
	kind := "Old"
	if m.New {
		kind = "New"
	}
	from := "an unknown caller"
	if m.From != "" {
		from = spokenNumber(m.From)
		if m.FromName != "" {
			from = m.FromName + ", " + from
		}
	}
	head := fmt.Sprintf("%s message %d, from %s, received %s.", kind, i+1, from, m.Time.Local().Format("Monday, January 2, at 3:04 PM"))
	k, err := s.say(head)
	if err != nil || k != 0 {
		return k, err
	}
	audio, err := s.a.vm.Audio(box, m.ID)
	if err != nil {
		return 0, err
	}
	k, err = s.play(audio)
	if err != nil {
		return 0, err
	}
	if m.New {
		if err := s.a.vm.MarkOld(box, m.ID); err != nil {
			return 0, err
		}
	}
	return k, nil
}

// greeting records a new greeting. The caller can listen to it, keep
// it, record it again, or go back to the spoken greeting.
func (s *session) greeting(box string) error {
	for {
		if _, err := s.say("Record your greeting after the tone. Press any key when you are done."); err != nil {
			return err
		}
		if err := s.beep(); err != nil {
			return err
		}
		g, _, hungUp := s.record(maxGreeting)
		if hungUp {
			return s.ctx.Err()
		}
		g = trimEnd(g)
		for {
			k, err := s.ask("Press 1 to keep this greeting, 2 to listen to it, 3 to record it again, or star to use the standard greeting.", menuWait)
			if err != nil {
				return err
			}
			switch k {
			case '1':
				if err := s.a.vm.SetGreeting(box, g); err != nil {
					return err
				}
				_, err := s.say("Your greeting is saved.")
				return err
			case '2':
				if _, err := s.play(g); err != nil {
					return err
				}
				continue
			case '3':
			case '*':
				if err := s.a.vm.SetGreeting(box, nil); err != nil {
					return err
				}
				_, err := s.say("The standard greeting is on.")
				return err
			default:
				return nil // no change
			}
			break // record again
		}
	}
}
