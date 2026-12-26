package r2

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// end is one side of a register path in memory.
type end struct {
	mu    sync.Mutex
	tone  int
	heard chan int
	peer  *end
	log   *[]int // the tones of this side, for the test; nil for none
}

// pair makes the two sides of a register path.
func pair() (*end, *end) {
	a, b := &end{heard: make(chan int, 64)}, &end{heard: make(chan int, 64)}
	a.peer, b.peer = b, a
	return a, b
}

// Send changes the tone, and tells the other side.
func (e *end) Send(t int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t == e.tone {
		return
	}
	e.tone = t
	if e.log != nil && t != 0 {
		*e.log = append(*e.log, t)
	}
	e.peer.heard <- t
}

// Heard gives the tones of the other side.
func (e *end) Heard() <-chan int { return e.heard }

// fast are short times for the tests.
var fast = Timers{Step: time.Second, Digit: 100 * time.Millisecond, Pulse: 10 * time.Millisecond}

// run makes a call between a calling side and a called side.
//
//   - v: the variant.
//   - c: the call.
//   - o: the limits of the called side.
//   - r: the group B signal of the called side.
func run(t *testing.T, v *Variant, c Call, o Options, r Result) (Result, *Offer, []int, []int) {
	t.Helper()
	fw, bw := pair()
	var flog, blog []int
	fw.log, bw.log = &flog, &blog
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type res struct {
		r   Result
		err error
	}
	done := make(chan res, 1)
	go func() {
		got, err := Dial(ctx, v, fw, c, fast)
		done <- res{got, err}
	}()
	offer, err := Receive(ctx, v, bw, o, fast)
	if err != nil {
		t.Fatalf("%s: receive: %v", v.Name, err)
	}
	if err := offer.Finish(ctx, r); err != nil {
		t.Fatalf("%s: finish: %v", v.Name, err)
	}
	d := <-done
	if d.err != nil {
		t.Fatalf("%s: dial: %v", v.Name, d.err)
	}
	return d.r, offer, flog, blog
}

// TestVariants makes a call with each variant: the called number,
// the calling number and the category arrive, and the result returns.
func TestVariants(t *testing.T) {
	for _, name := range Names() {
		v, _ := Lookup(name)
		c := Call{DNIS: "5551234", ANI: "4321", Category: CategoryNational}
		for _, o := range []Options{{MaxDNIS: 7, MaxANI: 10}, {MaxANI: 10}, {}} {
			r, offer, _, _ := run(t, v, c, o, Busy)
			wantANI := c.ANI
			if o.MaxANI == 0 {
				wantANI = ""
			}
			if r != Busy {
				t.Errorf("%s %+v: result %v", name, o, r)
			}
			if offer.DNIS != c.DNIS || offer.ANI != wantANI || offer.Category != CategoryNational {
				t.Errorf("%s %+v: offer %+v", name, o, offer.Call)
			}
		}
	}
}

// TestITUSequence checks the signals of an ITU call.
func TestITUSequence(t *testing.T) {
	v, _ := Lookup("ITU")
	r, offer, f, b := run(t, v, Call{DNIS: "12", ANI: "9", Category: CategoryPayPhone}, Options{MaxDNIS: 2, MaxANI: 4}, AcceptNoCharge)
	// DNIS 1, 2; category (II-1: no pay phone in ITU); ANI 9, end 15;
	// category again for group B.
	wantF := []int{1, 2, 1, 9, 15, 1}
	// A-1 next digit; A-5 category; A-5 ANI two times; A-3 change to
	// group II; B-7 free with no charge.
	wantB := []int{1, 5, 5, 5, 3, 7}
	if r != AcceptNoCharge || offer.ANI != "9" || !equal(f, wantF) || !equal(b, wantB) {
		t.Errorf("result %v %+v\nforward %v want %v\nbackward %v want %v", r, offer.Call, f, wantF, b, wantB)
	}
}

// TestMexico checks the group C of Mexico and the end of the number by
// time.
func TestMexico(t *testing.T) {
	v, _ := Lookup("MX")
	_, offer, f, b := run(t, v, Call{DNIS: "12", ANI: "34"}, Options{MaxANI: 10}, Accept)
	wantF := []int{1, 2, 1, 3, 4, 15, 1}
	wantB := []int{1, 1, 6, 1, 1, 1, 3, 1}
	if offer.DNIS != "12" || offer.ANI != "34" || !equal(f, wantF) || !equal(b, wantB) {
		t.Errorf("%+v\nforward %v want %v\nbackward %v want %v", offer.Call, f, wantF, b, wantB)
	}
}

// TestChinaANIFirst checks that China asks for the calling number
// after the first digit.
func TestChinaANIFirst(t *testing.T) {
	v, _ := Lookup("CN")
	_, _, f, _ := run(t, v, Call{DNIS: "12", ANI: "3"}, Options{MaxDNIS: 2, MaxANI: 5}, Accept)
	want := []int{1, 1, 3, 15, 2, 1}
	if !equal(f, want) {
		t.Errorf("forward %v want %v", f, want)
	}
}

// TestRestricted sends a calling number that must not show.
func TestRestricted(t *testing.T) {
	v, _ := Lookup("ITU")
	_, offer, _, _ := run(t, v, Call{DNIS: "1", ANI: "55", ANIRestricted: true}, Options{MaxDNIS: 1, MaxANI: 5}, Accept)
	if !offer.ANIRestricted || offer.ANI != "" {
		t.Errorf("%+v", offer.Call)
	}
}

// TestRepeat answers "send the last digit but one again".
func TestRepeat(t *testing.T) {
	v, _ := Lookup("ITU")
	f := &forward{v: v, c: Call{DNIS: "123"}, group: "A"}
	f.nextDNIS()
	f.nextDNIS()
	f.nextDNIS()
	if tone, _, _, _ := f.answer(v.A.DNISMinus1); tone != 2 {
		t.Errorf("minus 1 gave %d", tone)
	}
	if tone, _, _, _ := f.answer(v.A.NextDNIS); tone != 3 {
		t.Errorf("next gave %d", tone)
	}
	if _, _, done, err := f.answer(13); !done || err == nil {
		t.Error("no error for A-13")
	}
}

// TestTimeout checks a calling side that sends nothing.
func TestTimeout(t *testing.T) {
	_, bw := pair()
	v, _ := Lookup("ITU")
	if _, err := Receive(context.Background(), v, bw, Options{}, Timers{Step: 50 * time.Millisecond}); !errors.Is(err, ErrTimeout) {
		t.Errorf("got %v", err)
	}
}

// TestHelpers checks the line bits, the categories and the causes.
func TestHelpers(t *testing.T) {
	itu, _ := Lookup("")
	cn, _ := Lookup("CN")
	if itu.Bits(LineSeize) != 0b0001 || itu.Bits(LineAnswer) != 0b0101 || cn.Bits(LineIdle) != 0b1011 || AB(0b1101) != LineSeizeAck {
		t.Error("line bits")
	}
	if itu.ToneOf(CategoryCollect) != 1 || itu.CategoryOf(7) != CategoryInternational {
		t.Error("categories")
	}
	if Busy.Cause() != 17 || Accept.String() != "accept" {
		t.Error("results")
	}
	if _, ok := Lookup("XX"); ok {
		t.Error("unknown variant")
	}
}

// equal tells if two slices are equal.
func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
