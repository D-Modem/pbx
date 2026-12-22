package testline

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// load returns the app with an ID.
func load(t *testing.T, id string) module.App {
	t.Helper()
	m, err := module.Load(id, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m.(module.App)
}

// samples decodes the frames that the app sent.
func samples(t *testing.T, c *moduletest.MediaCall) []int16 {
	t.Helper()
	var s []int16
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		f, err := c.M.Out.ReadFrame(ctx)
		cancel()
		if err != nil {
			return s
		}
		for _, b := range f.Payload {
			s = append(s, g711.DecodeULaw(b))
		}
		f.Release()
	}
}

// level returns the RMS level of samples in dBm0.
func level(s []int16) float64 {
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	rms := math.Sqrt(sum / float64(len(s)))
	return 20 * math.Log10(rms*math.Sqrt2/tone.Amplitude(0))
}

// zeroCrossings returns the frequency of a sine from its zero
// crossings.
func frequency(s []int16) float64 {
	n := 0
	for i := 1; i < len(s); i++ {
		if (s[i-1] < 0) != (s[i] < 0) {
			n++
		}
	}
	return float64(n) / 2 / (float64(len(s)) / 8000)
}

func TestMilliwatt(t *testing.T) {
	for _, c := range []struct {
		args []string
		freq float64
	}{{[]string{"time=0.4"}, 1004}, {[]string{"digital", "time=0.4"}, 1000}} {
		call := moduletest.NewMediaCall()
		if err := load(t, "app.milliwatt").Run(context.Background(), call, c.args); err != nil {
			t.Fatal(err)
		}
		s := samples(t, call)
		if len(s) < 3000 || !call.Answered || call.Cause != causeNormal {
			t.Fatalf("%v: %d samples, answered %v, cause %d", c.args, len(s), call.Answered, call.Cause)
		}
		if l := level(s); math.Abs(l) > 0.2 {
			t.Errorf("%v: level %.2f dBm0, want 0", c.args, l)
		}
		if f := frequency(s); math.Abs(f-c.freq) > 15 {
			t.Errorf("%v: %.0f Hz, want %.0f", c.args, f, c.freq)
		}
	}
}

func TestTone(t *testing.T) {
	call := moduletest.NewMediaCall()
	if err := load(t, "app.tone").Run(context.Background(), call, []string{"2225", "level=-10", "time=0.2", "ring=0.05"}); err != nil {
		t.Fatal(err)
	}
	s := samples(t, call)
	if !call.Rang || !call.Answered || math.Abs(level(s)+10) > 0.3 || math.Abs(frequency(s)-2225) > 25 {
		t.Errorf("rang %v, answered %v, level %.1f, %.0f Hz", call.Rang, call.Answered, level(s), frequency(s))
	}
	for _, bad := range [][]string{{}, {"9000"}, {"1+2+3"}, {"dial", "level=x"}, {"dial", "time=-1"}} {
		if err := load(t, "app.tone").Run(context.Background(), moduletest.NewMediaCall(), bad); err == nil {
			t.Errorf("no error for %v", bad)
		}
	}
	if q, _ := tone.Parse("quiet"); len(q.Freqs) != 0 {
		t.Error("quiet has a frequency")
	}
}

func TestRingingAndHangup(t *testing.T) {
	call := moduletest.NewMediaCall()
	if err := load(t, "app.ringing").Run(context.Background(), call, []string{"time=0.05"}); err != nil || !call.Rang || call.Answered || call.Cause != causeNoAnswer {
		t.Errorf("ringing: %v, rang %v, answered %v, cause %d", err, call.Rang, call.Answered, call.Cause)
	}
	for arg, want := range map[string]int{"busy": 17, "congestion": 34, "21": 21} {
		call := moduletest.NewMediaCall()
		if err := load(t, "app.hangup").Run(context.Background(), call, []string{arg}); err != nil || call.Cause != want {
			t.Errorf("hangup %s: %v, cause %d", arg, err, call.Cause)
		}
	}
	if load(t, "app.hangup").Run(context.Background(), moduletest.NewMediaCall(), []string{"loud"}) == nil {
		t.Error("no error for an unknown cause")
	}
}

// TestLoop connects a high side to a waiting low side and checks that
// data goes through bit-exact. A second low side gets busy, and a high
// side with no low side gets congestion.
func TestLoop(t *testing.T) {
	app := load(t, "app.loop")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	low, high := moduletest.NewMediaCall(), moduletest.NewMediaCall()
	lowDone := make(chan error, 1)
	go func() { lowDone <- app.Run(ctx, low, []string{"low"}) }()
	// Wait for the tone of the low side.
	if f, err := low.M.Out.ReadFrame(ctx); err != nil {
		t.Fatal(err)
	} else {
		f.Release()
	}
	other := moduletest.NewMediaCall()
	if app.Run(ctx, other, []string{"low"}); other.Cause != causeBusy {
		t.Errorf("second low side: cause %d, want busy", other.Cause)
	}
	highDone := make(chan error, 1)
	go func() { highDone <- app.Run(ctx, high, []string{"high"}) }()

	want := []byte{0x00, 0x55, 0xaa, 0xff}
	for {
		f := media.NewFrame(media.G711u20, len(want))
		copy(f.Payload, want)
		high.M.In.WriteFrame(ctx, f)
		got, err := low.M.Out.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		same := string(got.Payload) == string(want)
		got.Release()
		if same {
			break
		}
	}
	if low.Mode != media.ModeData || high.Mode != media.ModeData {
		t.Error("the loop is not in data mode")
	}
	cancel()
	<-lowDone
	<-highDone

	none := moduletest.NewMediaCall()
	if load(t, "app.loop").Run(context.Background(), none, []string{"high"}); none.Cause != causeCongestion {
		t.Errorf("high side alone: cause %d", none.Cause)
	}
}
