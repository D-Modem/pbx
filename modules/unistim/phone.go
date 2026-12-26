package unistim

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/D-Modem/pbx/modules/internal/station"
	"github.com/D-Modem/pbx/protocol/unistim"
)

// errNoMAC tells that a new phone did not send its MAC address.
var errNoMAC = errors.New("unistim: no MAC address")

// phone is the session of one phone: the transport, the state of its
// display and its audio, and its station after the MAC address.
type phone struct {
	c        *Channel
	addr     netip.AddrPort
	log      *slog.Logger
	sess     *unistim.Session
	born     time.Time
	nextPing time.Time // only the tick goroutine uses it

	// Set once by the read goroutine at the MAC address, with p.mu.
	// The read goroutine reads them with no lock.
	cfg   *PhoneConfig // nil for a phone that is not configured
	st    *station.Station
	stop  context.CancelFunc
	local netip.Addr // the RTP address of D-PBX for the phone

	mu      sync.Mutex
	macAddr string // the MAC address; empty before the MAC event
	ready   bool   // the main page is on the display
	oneLine bool   // the display has one line of text (i2002)
	handset bool   // the handset is off hook
	out     byte   // the audio output; 0 for none
	muted   bool
	dialing bool   // the station waits for the digits
	dialled string // the digits on the display
	ringing bool   // a call rings the phone
	soft    [unistim.SoftKeys]func()
	toneGen int  // changes when a tone stops
	closed  bool // the session ended
}

// mac returns the MAC address; empty before the MAC event.
func (p *phone) mac() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.macAddr
}

// send sends requests to the phone. A full queue ends the session at
// the next tick, because the phone does not acknowledge.
//
//   - reqs: the requests.
func (p *phone) send(reqs ...[]byte) {
	if err := p.sess.Send(reqs...); err != nil {
		p.log.Debug("unistim: send", "err", err)
	}
}

// check sends the requests again when the phone does not acknowledge
// them, and pings the phone. It returns an error when the session
// ends.
//
//   - now: the time.
func (p *phone) check(now time.Time) error {
	if err := p.sess.Tick(now); err != nil {
		return err
	}
	if p.mac() == "" && now.Sub(p.born) > setupTime {
		return errNoMAC
	}
	if now.After(p.nextPing) {
		p.nextPing = now.Add(pingTime)
		p.send(unistim.Ping())
	}
	return nil
}

// close ends the station of the phone and stops its tones.
func (p *phone) close() {
	p.mu.Lock()
	p.closed = true
	p.toneGen++
	st, stop := p.st, p.stop
	p.mu.Unlock()
	if st != nil {
		stop()
		<-st.Done()
	}
}

// onEvent handles an event from the phone, in the read goroutine.
//
//   - ctx: the context of Receive.
//   - e: the event.
func (p *phone) onEvent(ctx context.Context, e unistim.Event) {
	switch e.Kind {
	case unistim.Resume:
		p.send(unistim.QueryMAC())
	case unistim.MAC:
		p.onMAC(ctx, e.MAC)
	case unistim.Model:
		p.mu.Lock()
		p.oneLine = e.Model == unistim.ModelI2002
		p.mu.Unlock()
	case unistim.Firmware:
		p.log.Info("unistim: connected", "mac", p.mac(), "firmware", e.Firmware)
		contrast := byte(8)
		if p.cfg != nil {
			contrast = byte(p.cfg.Contrast)
		}
		p.send(unistim.Init2(time.Now(), contrast)...)
		if p.cfg == nil {
			p.send(unistim.Title("D-PBX"), unistim.Text(0, "Phone is not configured", false),
				unistim.Text(1, "MAC "+p.mac(), false), unistim.Text(2, "", false))
			return
		}
		p.mu.Lock()
		p.ready = true
		p.mu.Unlock()
		p.mainPage()
		p.send(unistim.Arrow())
	case unistim.Key:
		if p.st != nil {
			p.onKey(e.Key)
		}
	case unistim.OffHook:
		if p.st != nil {
			p.onOffHook()
		}
	case unistim.OnHook:
		if p.st != nil {
			p.onOnHook()
		}
	}
}

// onMAC finds the configuration of the phone and starts its station.
// A phone that is not configured gets a message on its display.
//
//   - ctx: the context of Receive.
//   - mac: the MAC address.
func (p *phone) onMAC(ctx context.Context, mac string) {
	if p.mac() != "" {
		return
	}
	p.send(unistim.Init1(time.Now())...)
	cfg := p.c.byMAC[mac]
	var local netip.Addr
	if cfg != nil {
		local = p.c.localFor(p.addr)
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.macAddr, p.cfg, p.local = mac, cfg, local
	if cfg == nil {
		p.mu.Unlock()
		p.log.Warn("unistim: unknown phone", "mac", mac)
		return
	}
	p.st = station.New(p.c.stationConfig(p), p)
	sctx, cancel := context.WithCancel(ctx)
	p.stop = cancel
	st := p.st
	p.mu.Unlock()
	go st.Run(sctx)
	p.c.attach(p)
}

// onKey handles a key, in the read goroutine.
//
//   - k: the key code.
func (p *phone) onKey(k byte) {
	switch {
	case unistim.Digit(k) != 0:
		d := unistim.Digit(k)
		p.mu.Lock()
		show := p.dialing && d != '#'
		if show {
			p.dialled += string(d)
			p.send(unistim.Text(p.numberLine(), "Number: "+p.dialled, false))
		}
		p.mu.Unlock()
		p.st.Digit(d)
	case k >= unistim.KeySoft0 && k < unistim.KeySoft0+unistim.SoftKeys:
		p.mu.Lock()
		f := p.soft[k-unistim.KeySoft0]
		p.mu.Unlock()
		if f != nil {
			f()
		}
	case k == unistim.KeyRelease || k == unistim.KeyQuit:
		p.st.EndKey()
	case k == unistim.KeySpeaker:
		p.handsfree(unistim.Speaker)
	case k == unistim.KeyHeadset:
		p.handsfree(unistim.Headset)
	case k == unistim.KeyMute:
		p.mu.Lock()
		p.muted = !p.muted
		lamp := unistim.LampMuteOff
		if p.muted {
			lamp = unistim.LampMuteOn
		}
		p.send(unistim.Mute(p.muted), unistim.Lamp(lamp))
		p.mu.Unlock()
	case k >= unistim.KeyFav0 && k < unistim.KeyFav0+unistim.FavKeys:
		p.onFav(int(k - unistim.KeyFav0))
	}
}

// onFav handles a programmable key: a line or a speed dial.
//
//   - pos: the key, from 0.
func (p *phone) onFav(pos int) {
	switch n := len(p.cfg.Lines); {
	case pos < n:
		p.audio()
		p.st.OffHook(uint32(pos + 1))
	case pos < n+len(p.cfg.SpeedDials):
		p.audio()
		p.st.DialNumber(0, p.cfg.SpeedDials[pos-n].Number)
	}
}

// onOffHook handles the handset off hook: it answers a call that rings
// or gives the dial tone, or moves a call from the speaker to the
// handset.
func (p *phone) onOffHook() {
	p.mu.Lock()
	p.handset = true
	p.setOutput(unistim.Handset)
	p.mu.Unlock()
	p.st.OffHook(0)
}

// onOnHook handles the handset on hook: the call ends, except when the
// speaker or the headset has it.
func (p *phone) onOnHook() {
	p.mu.Lock()
	p.handset = false
	keep := p.out == unistim.Speaker || p.out == unistim.Headset
	p.mu.Unlock()
	if !keep {
		p.st.OnHook()
	}
}

// handsfree handles the speaker key or the headset key. With no
// call, the key goes off hook on that output; on the output of the
// call with the handset down, it ends the call; else it moves the
// call to that output.
//
//   - out: unistim.Speaker or unistim.Headset.
func (p *phone) handsfree(out byte) {
	p.mu.Lock()
	switch {
	case p.out == out && !p.handset:
		p.mu.Unlock()
		p.st.OnHook()
	case p.out == 0 || p.ringing:
		p.setOutput(out)
		p.mu.Unlock()
		p.st.OffHook(0)
	default:
		p.setOutput(out)
		p.mu.Unlock()
	}
}

// audio selects the speaker for a call that starts with a key while
// the handset is down.
func (p *phone) audio() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.out == 0 {
		p.setOutput(unistim.Speaker)
	}
}

// setOutput selects the audio output and its lamps. The caller holds
// p.mu.
//
//   - out: the output.
func (p *phone) setOutput(out byte) {
	p.out = out
	spk, hs := unistim.LampSpeakerOff, unistim.LampHeadsetOff
	switch out {
	case unistim.Speaker:
		spk = unistim.LampSpeakerOn
	case unistim.Headset:
		hs = unistim.LampHeadsetOn
	}
	p.send(unistim.Output(out, unistim.VolumeNormal, p.muted), unistim.Lamp(spk), unistim.Lamp(hs))
}

// numberLine returns the display line of the dialled number. The caller
// holds p.mu.
func (p *phone) numberLine() int {
	if p.oneLine {
		return 0
	}
	return 1
}

// screen writes the display lines and the soft keys of a state of the
// phone. The i2002 shows only the first line.
//
//   - lines: the text of lines 0 to 2.
//   - labels: the labels of the soft keys.
//   - keys: the action of each soft key; nil for none.
func (p *phone) screen(lines [3]string, labels [unistim.SoftKeys]string, keys [unistim.SoftKeys]func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.soft = keys
	n := 3
	if p.oneLine {
		n = 1
	}
	reqs := make([][]byte, 0, 4)
	for i := range n {
		reqs = append(reqs, unistim.Text(i, lines[i], false))
	}
	p.send(append(reqs, unistim.Status(labels))...)
}

// mainPage shows the phone with no call: the title, the line, the
// labels of the keys and the message bar.
func (p *phone) mainPage() {
	l := p.cfg.Lines[0]
	p.send(unistim.Title(cmpOr(p.cfg.Title, "D-PBX")))
	p.screen([3]string{l.label() + " (" + l.User + ")", time.Now().Format("Mon 2 Jan"), ""},
		[unistim.SoftKeys]string{"Redial"}, [unistim.SoftKeys]func(){func() { p.audio(); p.st.Redial(1) }})
	reqs := make([][]byte, 0, unistim.FavKeys)
	for i := range unistim.FavKeys {
		switch n := len(p.cfg.Lines); {
		case i < n:
			reqs = append(reqs, unistim.Fav(i, p.cfg.Lines[i].label(), unistim.IconOnHook))
		case i < n+len(p.cfg.SpeedDials):
			s := p.cfg.SpeedDials[i-n]
			reqs = append(reqs, unistim.Fav(i, cmpOr(s.Label, s.Number), unistim.IconPhone))
		default:
			reqs = append(reqs, unistim.Fav(i, "", unistim.IconNone))
		}
	}
	p.send(append(reqs, unistim.Clock(time.Now()))...)
	p.setMWI()
}

// setMWI sets the message bar of the phone from the voicemail of its
// first line.
func (p *phone) setMWI() {
	lamp := unistim.LampBarOff
	if p.c.waiting(p.cfg.Lines[0].User) {
		lamp = unistim.LampBarOn
	}
	p.send(unistim.Lamp(lamp))
}
