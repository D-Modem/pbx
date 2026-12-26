package r2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MF is the register path of a channel: the multifrequency tones that
// it sends, and the tones of the other side.
type MF interface {
	// Send starts a tone (1 to 15), or stops the tone (0).
	Send(tone int)
	// Heard gives each change of the tone of the other side: a tone,
	// or 0 when it stops.
	Heard() <-chan int
}

// Timers are the times of the register signals.
type Timers struct {
	// Step is the longest wait for the other side in one step of the
	// compelled cycle; default 15 s.
	Step time.Duration
	// Digit is the time with no next digit after which the called
	// side takes the number as complete; default 4 s.
	Digit time.Duration
	// Pulse is the length of a backward pulse; default 150 ms.
	Pulse time.Duration
}

// defaults sets the default times.
func (t Timers) defaults() Timers {
	if t.Step <= 0 {
		t.Step = 15 * time.Second
	}
	if t.Digit <= 0 {
		t.Digit = 4 * time.Second
	}
	if t.Pulse <= 0 {
		t.Pulse = 150 * time.Millisecond
	}
	return t
}

// ErrTimeout tells that the other side did not send a signal in time.
var ErrTimeout = errors.New("r2: no register signal in time")

// ProtocolError tells that a signal was not valid in its place.
type ProtocolError struct {
	Group string // the group of the signal: "A", "B", "C", "I" or "II"
	Tone  int
}

// Error describes the signal.
func (e *ProtocolError) Error() string {
	return fmt.Sprintf("r2: signal %s-%d not expected", e.Group, e.Tone)
}

// Result is the end of the register phase: a group B signal.
type Result int

// The results.
const (
	Accept         Result = iota // the line is free, with charge
	AcceptNoCharge               // the line is free, with no charge
	Busy
	Congestion
	Unallocated
	OutOfOrder
	SpecialInfo
	NumberChanged
)

// String gives the name of a result.
func (r Result) String() string {
	return [...]string{"accept", "accept with no charge", "busy", "congestion", "unallocated number",
		"out of order", "special information tone", "number changed"}[r]
}

// Cause gives the Q.850 cause of a result: 16 for the accepts.
func (r Result) Cause() int {
	return [...]int{16, 16, 17, 34, 1, 27, 1, 22}[r]
}

// tone gives the group B tone of a result. When the variant does not
// have it, it gives the tone of congestion, or of busy.
//
//   - b: the group B of the variant.
func (r Result) tone(b GroupB) int {
	t := [...]int{b.AcceptCharge, b.AcceptNoCharge, b.Busy, b.Congestion, b.Unallocated,
		b.OutOfOrder, b.SpecialInfo, b.NumberChanged}[r]
	switch {
	case t != 0:
		return t
	case r == AcceptNoCharge:
		return b.AcceptCharge
	case b.Congestion != 0:
		return b.Congestion
	}
	return b.Busy
}

// resultOf gives the result of a group B tone. The order solves the
// tones that a variant uses two times.
//
//   - b: the group B of the variant.
//   - tone: the tone.
func resultOf(b GroupB, tone int) (Result, bool) {
	for _, r := range []Result{Accept, AcceptNoCharge, Busy, Congestion, Unallocated, OutOfOrder, SpecialInfo, NumberChanged} {
		t := [...]int{b.AcceptCharge, b.AcceptNoCharge, b.Busy, b.Congestion, b.Unallocated,
			b.OutOfOrder, b.SpecialInfo, b.NumberChanged}[r]
		if t != 0 && t == tone {
			return r, true
		}
	}
	return 0, false
}

// digitTone gives the group I tone of a digit: 1 to 9, and 10 for 0.
//
//   - d: the digit.
func digitTone(d byte) int {
	if d == '0' {
		return 10
	}
	return int(d - '0')
}

// toneDigit gives the digit of a group I tone, and 0 for a tone that
// is not a digit.
//
//   - t: the tone.
func toneDigit(t int) byte {
	switch {
	case t == 10:
		return '0'
	case t >= 1 && t <= 9:
		return byte('0' + t)
	}
	return 0
}

// link is the register path with the timers.
type link struct {
	mf MF
	t  Timers
}

// wait waits for a tone change of the other side.
//
//   - ctx: ends the wait.
//   - d: the longest wait.
//
// It returns ErrTimeout after d.
func (l link) wait(ctx context.Context, d time.Duration) (int, error) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case t := <-l.mf.Heard():
		return t, nil
	case <-timer.C:
		return 0, ErrTimeout
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// waitOn waits for a tone of the other side.
//
//   - ctx: ends the wait.
//   - d: the longest wait.
func (l link) waitOn(ctx context.Context, d time.Duration) (int, error) {
	for {
		t, err := l.wait(ctx, d)
		if err != nil || t != 0 {
			return t, err
		}
	}
}

// waitOff waits until the other side stops its tone.
//
//   - ctx: ends the wait.
func (l link) waitOff(ctx context.Context) error {
	for {
		t, err := l.wait(ctx, l.t.Step)
		if err != nil || t == 0 {
			return err
		}
	}
}

// Call is the address and the caller of a call.
type Call struct {
	DNIS          string // the called number, digits only
	ANI           string // the calling number, digits only; "" for none
	ANIRestricted bool   // do not show the calling number
	Category      Category
}

// Dial runs the register phase of an outgoing call: it sends the
// address and the category, and returns the group B signal. Call it
// after the seize acknowledgement.
//
//   - ctx: ends the call.
//   - v: the variant.
//   - mf: the register path.
//   - c: the call.
//   - t: the times; zero values are the defaults.
func Dial(ctx context.Context, v *Variant, mf MF, c Call, t Timers) (Result, error) {
	l := link{mf: mf, t: t.defaults()}
	defer mf.Send(0)
	if c.DNIS == "" || strings.Trim(c.DNIS, "0123456789") != "" {
		return 0, fmt.Errorf("r2: the called number %q must have digits only", c.DNIS)
	}
	f := &forward{v: v, c: c, group: "A"}
	tone := f.nextDNIS()
	for {
		mf.Send(tone)
		b, err := l.waitOn(ctx, l.t.Step)
		if err != nil {
			return 0, err
		}
		mf.Send(0)
		if err := l.waitOff(ctx); err != nil {
			return 0, err
		}
		var done bool
		var r Result
		tone, r, done, err = f.answer(b)
		if done || err != nil {
			return r, err
		}
	}
}

// forward is the state of the calling side.
type forward struct {
	v       *Variant
	c       Call
	group   string // the group of the next backward signal: "A", "B" or "C"
	dnis    int    // the digits of the called number that it sent
	ani     int    // the digits of the calling number that it sent
	catSent bool
	aniDone bool
}

// nextDNIS gives the tone of the next digit of the called number, the
// end of the number, or 0 (send nothing) when the variant has no end
// signal.
func (f *forward) nextDNIS() int {
	if f.dnis < len(f.c.DNIS) {
		f.dnis++
		return digitTone(f.c.DNIS[f.dnis-1])
	}
	return f.v.I.NoMoreDNIS
}

// nextANI gives the tone of the next digit of the calling number, or
// its end.
func (f *forward) nextANI() int {
	switch {
	case f.c.ANIRestricted && f.v.I.ANIRestricted != 0:
		f.aniDone = true
		return f.v.I.ANIRestricted
	case f.ani < len(f.c.ANI):
		f.ani++
		return digitTone(f.c.ANI[f.ani-1])
	}
	f.aniDone = true
	return f.v.I.NoMoreANI
}

// category gives the tone of the category.
func (f *forward) category() int {
	f.catSent = true
	return f.v.ToneOf(f.c.Category)
}

// answer finds the next forward tone after a backward signal.
//
//   - b: the backward tone.
//
// It returns the tone (0 for none), and done with the result at the
// end of the register phase.
func (f *forward) answer(b int) (int, Result, bool, error) {
	a, c := f.v.A, f.v.C
	switch f.group {
	case "B":
		r, ok := resultOf(f.v.B, b)
		if !ok {
			return 0, 0, true, &ProtocolError{Group: "B", Tone: b}
		}
		return 0, r, true, nil
	case "C":
		switch b {
		case c.NextANI:
			return f.nextANI(), 0, false, nil
		case c.ChangeToGII:
			f.group = "B"
			return f.category(), 0, false, nil
		case c.NextDNISToGA:
			f.group = "A"
			return f.nextDNIS(), 0, false, nil
		case c.Congestion:
			return 0, Congestion, true, nil
		}
		return 0, 0, true, &ProtocolError{Group: "C", Tone: b}
	}
	switch {
	case b == a.Category && !f.catSent:
		return f.category(), 0, false, nil
	case b == a.CategoryToGC && b != 0:
		f.group = "C"
		return f.category(), 0, false, nil
	case b == a.NextANI && f.catSent && !f.aniDone:
		return f.nextANI(), 0, false, nil
	case b == a.NextDNIS:
		return f.nextDNIS(), 0, false, nil
	case b == a.NextANI && f.catSent:
		return f.v.I.NoMoreANI, 0, false, nil
	case b == a.ChangeToGII:
		f.group = "B"
		return f.category(), 0, false, nil
	case b == a.AddressCharge && b != 0:
		return 0, Accept, true, nil
	case b == a.Congestion:
		return 0, Congestion, true, nil
	case b == a.AllDNISAgain && b != 0:
		f.dnis = 0
		return f.nextDNIS(), 0, false, nil
	}
	for k, t := range []int{a.DNISMinus1, a.DNISMinus2, a.DNISMinus3} {
		if t != 0 && b == t {
			// The last digit sent is dnis-1; minus n asks for the
			// digit n places before it.
			f.dnis = max(f.dnis-k-2, 0)
			return f.nextDNIS(), 0, false, nil
		}
	}
	return 0, 0, true, &ProtocolError{Group: "A", Tone: b}
}

// Options are the limits of an incoming call.
type Options struct {
	// MaxDNIS is the most digits of the called number; 0 for no limit.
	MaxDNIS int
	// MaxANI is the most digits of the calling number to ask for; 0
	// asks for no calling number.
	MaxANI int
	// Complete tells if the called number is complete, for example
	// from the dialplan; nil for none.
	Complete func(dnis string) bool
}

// Offer is an incoming call after the register phase, before its
// group B signal. The calling side sends its category tone until
// Finish.
type Offer struct {
	Call
	l   link
	v   *Variant
	tag int // the last tone of the calling side
}

// Receive runs the register phase of an incoming call until the
// called number, the calling number and the category are known. Call
// it after the seize acknowledgement; then call Finish.
//
//   - ctx: ends the call.
//   - v: the variant.
//   - mf: the register path.
//   - o: the limits.
//   - t: the times; zero values are the defaults.
func Receive(ctx context.Context, v *Variant, mf MF, o Options, t Timers) (*Offer, error) {
	l := link{mf: mf, t: t.defaults()}
	b := &backward{v: v, o: o, group: "A", expect: "DNIS"}
	f, err := l.waitOn(ctx, l.t.Step)
	for {
		if err != nil {
			mf.Send(0)
			return nil, err
		}
		next, final, perr := b.take(f)
		if perr != nil {
			mf.Send(0)
			return nil, perr
		}
		if final {
			return &Offer{Call: b.c, l: l, v: v, tag: f}, nil
		}
		// A compelled signal: send it until the calling side stops.
		mf.Send(next)
		err = l.waitOff(ctx)
		mf.Send(0)
		if err != nil {
			return nil, err
		}
		wait := l.t.Step
		if b.expect == "DNIS" || b.expect == "ANI" {
			wait = l.t.Digit
		}
		f, err = l.waitOn(ctx, wait)
		for errors.Is(err, ErrTimeout) && (b.expect == "DNIS" || b.expect == "ANI") {
			// The calling side has no more digits and no end signal:
			// send the next request as a pulse.
			pulse, ok := b.timeout()
			if !ok {
				break
			}
			mf.Send(pulse)
			time.Sleep(l.t.Pulse)
			mf.Send(0)
			f, err = l.waitOn(ctx, l.t.Step)
		}
	}
}

// Finish sends the group B signal of an offer, and waits until the
// calling side stops its tone.
//
//   - ctx: ends the wait.
//   - r: the result.
func (o *Offer) Finish(ctx context.Context, r Result) error {
	o.l.mf.Send(r.tone(o.v.B))
	err := o.l.waitOff(ctx)
	o.l.mf.Send(0)
	return err
}

// backward is the state of the called side.
type backward struct {
	v       *Variant
	o       Options
	c       Call
	group   string // the group of the next backward signal: "A" or "C"
	expect  string // the next forward signal: "DNIS", "category", "ANI" or "II"
	dnisEnd bool
	catDone bool
}

// take reads a forward tone, and gives the next backward tone. final
// tells that the tone is the group II category before group B.
//
//   - f: the forward tone.
func (b *backward) take(f int) (int, bool, error) {
	switch b.expect {
	case "DNIS":
		switch d := toneDigit(f); {
		case d != 0:
			b.c.DNIS += string(d)
		case f == b.v.I.NoMoreDNIS && f != 0:
			b.dnisEnd = true
		default:
			return 0, false, &ProtocolError{Group: "I", Tone: f}
		}
		if b.dnisEnd || (b.o.MaxDNIS > 0 && len(b.c.DNIS) >= b.o.MaxDNIS) ||
			(b.o.Complete != nil && b.o.Complete(b.c.DNIS)) {
			b.dnisEnd = true
			return b.afterDNIS(), false, nil
		}
		if b.v.ANIFirst && len(b.c.DNIS) == 1 && !b.catDone && b.o.MaxANI > 0 {
			return b.askCategory(), false, nil
		}
		return b.askDNIS(), false, nil
	case "category":
		b.c.Category = b.v.CategoryOf(f)
		b.catDone = true
		b.expect = "ANI"
		return b.askANI(), false, nil
	case "ANI":
		switch d := toneDigit(f); {
		case d != 0:
			b.c.ANI += string(d)
			if len(b.c.ANI) < b.o.MaxANI {
				return b.askANI(), false, nil
			}
		case f == b.v.I.NoMoreANI:
		case f == b.v.I.ANIRestricted:
			b.c.ANIRestricted = true
		default:
			return 0, false, &ProtocolError{Group: "I", Tone: f}
		}
		return b.afterANI(), false, nil
	}
	// The group II category before group B.
	b.c.Category = b.v.CategoryOf(f)
	return 0, true, nil
}

// timeout gives the pulse to send when the calling side sends no next
// digit, and false when it must send one.
func (b *backward) timeout() (int, bool) {
	switch {
	case b.expect == "DNIS" && b.c.DNIS != "":
		b.dnisEnd = true
		return b.afterDNIS(), true
	case b.expect == "ANI":
		return b.afterANI(), true
	}
	return 0, false
}

// afterDNIS gives the request after the end of the called number: the
// category, or the change to group II.
func (b *backward) afterDNIS() int {
	if !b.catDone && b.o.MaxANI > 0 {
		return b.askCategory()
	}
	return b.askGII()
}

// afterANI gives the request after the end of the calling number.
func (b *backward) afterANI() int {
	if b.dnisEnd {
		return b.askGII()
	}
	return b.askDNIS()
}

// askDNIS gives the request of the next digit of the called number.
func (b *backward) askDNIS() int {
	b.expect = "DNIS"
	if b.group == "C" {
		b.group = "A"
		return b.v.C.NextDNISToGA
	}
	return b.v.A.NextDNIS
}

// askCategory gives the request of the category: group A, or the
// change to group C of Mexico.
func (b *backward) askCategory() int {
	b.expect = "category"
	if b.v.A.Category != 0 {
		return b.v.A.Category
	}
	b.group = "C"
	return b.v.A.CategoryToGC
}

// askANI gives the request of the next digit of the calling number.
func (b *backward) askANI() int {
	b.expect = "ANI"
	if b.group == "C" {
		return b.v.C.NextANI
	}
	return b.v.A.NextANI
}

// askGII gives the change to group II, after which the calling side
// sends its category and the called side sends group B.
func (b *backward) askGII() int {
	b.expect = "II"
	if b.group == "C" {
		return b.v.C.ChangeToGII
	}
	return b.v.A.ChangeToGII
}
