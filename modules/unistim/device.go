package unistim

import (
	"time"

	"github.com/D-Modem/pbx/modules/internal/station"
	"github.com/D-Modem/pbx/protocol/unistim"
)

// tone is a call progress tone: one or two frequencies and a cadence.
type tone struct {
	f1, f2  uint16
	on, off time.Duration // off is 0 for a continuous tone
}

// The call progress tones (North American frequencies).
var (
	dialTone     = tone{350, 440, 0, 0}
	ringbackTone = tone{440, 480, 2 * time.Second, 4 * time.Second}
	busyTone     = tone{480, 620, 500 * time.Millisecond, 500 * time.Millisecond}
	reorderTone  = tone{480, 620, 250 * time.Millisecond, 250 * time.Millisecond}
)

// play plays a tone on the audio output, and stops the tone before
// it. A cadence turns the tone on and off with a timer until the next
// tone or stopTone.
//
//   - t: the tone.
func (p *phone) play(t tone) {
	p.mu.Lock()
	p.toneGen++
	gen := p.toneGen
	p.mu.Unlock()
	p.cadence(t, gen, true)
}

// cadence plays one step of a tone, and starts the timer of the next
// step. It does nothing after the tone stopped.
//
//   - t: the tone.
//   - gen: the tone generation of the tone.
//   - on: true turns the tone on, false turns it off.
func (p *phone) cadence(t tone, gen int, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.toneGen != gen {
		return
	}
	next := t.on
	if on {
		p.send(unistim.Tone(t.f1, t.f2))
	} else {
		next = t.off
		p.send(unistim.Tone(0, 0))
	}
	if t.off > 0 {
		time.AfterFunc(next, func() { p.cadence(t, gen, !on) })
	}
}

// stopTone stops the tone.
func (p *phone) stopTone() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.toneGen++
	p.send(unistim.Tone(0, 0))
}

// lineLabel returns the label of a line of the phone.
//
//   - l: the line.
func (p *phone) lineLabel(l station.Line) string {
	if l.Instance >= 1 && int(l.Instance) <= len(p.cfg.Lines) {
		return p.cfg.Lines[l.Instance-1].label()
	}
	return p.cfg.Lines[0].label()
}

// favIcon sets the icon of the key of a line.
//
//   - l: the line.
//   - icon: the icon.
func (p *phone) favIcon(l station.Line, icon byte) {
	if l.Instance >= 1 && int(l.Instance) <= len(p.cfg.Lines) {
		p.send(unistim.FavIcon(int(l.Instance-1), icon))
	}
}

// party returns the text of a party: the name and the number.
//
//   - pt: the party.
func party(pt station.Party) string {
	if pt.Name != "" && pt.Name != pt.Number {
		return pt.Name + " " + pt.Number
	}
	return pt.Number
}

// endKey is the soft key that ends the call.
func (p *phone) endKey() { p.st.EndKey() }

// DialTone shows the phone off hook and plays the dial tone.
func (p *phone) DialTone(l station.Line) {
	p.audio()
	p.mu.Lock()
	p.dialing, p.dialled = true, ""
	p.mu.Unlock()
	p.play(dialTone)
	p.favIcon(l, unistim.IconOffHook)
	p.screen([3]string{p.lineLabel(l), "Number:", ""}, [unistim.SoftKeys]string{"Redial", "Dial", "Bksp", "End"},
		[unistim.SoftKeys]func(){func() { p.st.Redial(l.Instance) }, p.st.Send, p.backspace, p.endKey})
}

// backspace removes the last digit from the display and the number.
func (p *phone) backspace() {
	p.mu.Lock()
	if p.dialing && p.dialled != "" {
		p.dialled = p.dialled[:len(p.dialled)-1]
		p.send(unistim.Text(p.numberLine(), "Number: "+p.dialled, false))
	}
	p.mu.Unlock()
	p.st.Backspace()
}

// Digits stops the dial tone after the first digit.
func (p *phone) Digits(station.Line) { p.stopTone() }

// Proceed shows the number of a call that the phone makes.
func (p *phone) Proceed(l station.Line, _, to station.Party) {
	p.mu.Lock()
	p.dialing = false
	p.mu.Unlock()
	p.screen([3]string{"Calling " + party(to), p.lineLabel(l), ""}, [unistim.SoftKeys]string{3: "End"},
		[unistim.SoftKeys]func(){3: p.endKey})
}

// RingOut plays the ringback tone while the far end rings.
func (p *phone) RingOut(station.Line) { p.play(ringbackTone) }

// Connected shows that the call connected, and stops the tones.
func (p *phone) Connected(l station.Line) {
	p.stopTone()
	p.send(unistim.Text(0, "Connected", false))
}

// RingIn rings the phone and shows the caller.
func (p *phone) RingIn(l station.Line, from, to station.Party) {
	p.mu.Lock()
	p.ringing = true
	p.mu.Unlock()
	p.send(unistim.Ring(byte(p.cfg.Ring), 3), unistim.Lamp(unistim.LampBarBlink))
	p.screen([3]string{"Call from " + party(from), "To " + p.lineLabel(l), ""},
		[unistim.SoftKeys]string{"Answer", 3: "Reject"},
		[unistim.SoftKeys]func(){func() { p.audio(); p.st.AnswerKey() }, 3: p.endKey})
}

// Answered stops the ring when the phone answers.
func (p *phone) Answered(l station.Line) {
	p.mu.Lock()
	p.ringing = false
	p.mu.Unlock()
	p.send(unistim.NoRing())
	p.setMWI()
	p.favIcon(l, unistim.IconOffHook)
	p.screen([3]string{"Connected", p.lineLabel(l), ""}, [unistim.SoftKeys]string{3: "End"},
		[unistim.SoftKeys]func(){3: p.endKey})
}

// Dead shows that the call ended while the phone is off hook, with a
// tone.
func (p *phone) Dead(_ station.Line, t station.Tone) {
	text := "Call ended"
	switch t {
	case station.BusyTone:
		text = "Busy"
		p.play(busyTone)
	case station.ReorderTone:
		text = "No route"
		p.play(reorderTone)
	default:
		p.stopTone()
	}
	p.mu.Lock()
	p.dialing = false
	p.mu.Unlock()
	p.screen([3]string{text}, [unistim.SoftKeys]string{3: "End"}, [unistim.SoftKeys]func(){3: p.endKey})
}

// Idle returns the phone to on hook with no call.
func (p *phone) Idle(l station.Line) {
	p.stopTone()
	p.mu.Lock()
	p.dialing, p.ringing, p.muted, p.out = false, false, false, 0
	p.send(unistim.NoRing(), unistim.Mute(false), unistim.Lamp(unistim.LampMuteOff),
		unistim.Lamp(unistim.LampSpeakerOff), unistim.Lamp(unistim.LampHeadsetOff))
	ready := p.ready
	p.mu.Unlock()
	if ready {
		p.mainPage()
	}
}
