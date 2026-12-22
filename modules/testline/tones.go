package testline

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// testTone is the 1004 Hz test tone at 0 dBm0. 1004 Hz is not a
// divisor of 8000 Hz, so the tone tests all codes of the codec, not
// only 8 of them.
var testTone = tone.Tone{Freqs: []float64{1004}, Level: 0}

// The digital milliwatt of G.711 table 5 and 6: 8 bytes that repeat
// make 1000 Hz at 0 dBm0, with no rounding error.
var (
	milliwattULaw = []byte{0x1e, 0x0b, 0x0b, 0x1e, 0x9e, 0x8b, 0x8b, 0x9e}
	milliwattALaw = []byte{0x34, 0x21, 0x21, 0x34, 0xb4, 0xa1, 0xa1, 0xb4}
)

// runMilliwatt is app.milliwatt. It answers and sends 1004 Hz at 0
// dBm0.
//
//   - args: "102" sends 9 s of tone and 1 s of silence, as a 102 type
//     milliwatt line. "digital" sends the digital milliwatt of G.711
//     (1000 Hz) in place of 1004 Hz. "time=" is the longest time in
//     seconds (default 600).
func runMilliwatt(ctx context.Context, call module.Call, args []string) error {
	pos, opts := parseOptions(args)
	d, err := opts.seconds("time", maxTime)
	if err != nil {
		return err
	}
	t := testTone
	digital := false
	for _, a := range pos {
		switch a {
		case "102":
			t.On, t.Off = 9*time.Second, time.Second
		case "digital":
			digital = true
		default:
			return fmt.Errorf("app.milliwatt: unknown argument %q", a)
		}
	}
	if !digital {
		return play(ctx, call, t.Source(), d)
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	if err := sendPattern(ctx, call.Media(), d); err != nil && ctx.Err() == nil {
		return err
	}
	return call.Hangup(ctx, causeNormal)
}

// sendPattern sends the digital milliwatt bytes of the codec of the
// call, at real time, for d.
func sendPattern(ctx context.Context, ep media.Endpoint, d time.Duration) error {
	f := ep.Format()
	pattern := milliwattULaw
	if f.Codec == media.CodecPCMA {
		pattern = milliwattALaw
	}
	n := f.Samples()
	tick := time.NewTicker(f.Ptime)
	defer tick.Stop()
	end := time.Now().Add(d)
	for i := 0; time.Now().Before(end); i++ {
		fr := media.NewFrame(f, n)
		for k := range fr.Payload {
			fr.Payload[k] = pattern[k%len(pattern)] // n is a multiple of 8
		}
		fr.Seq, fr.Timestamp = uint16(i), uint32(i*n)
		if err := ep.WriteFrame(ctx, fr); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return nil
}

// namedTones are the tones that app.tone knows by name.
var namedTones = map[string]tone.Tone{
	"dial":     tone.Dial,
	"ringback": tone.Ringback,
	"busy":     tone.Busy,
	"reorder":  tone.Reorder,
	"test":     testTone,
	"quiet":    {},                                   // silence: a quiet termination (100 type)
	"ans":      {Freqs: []float64{2100}, Level: -12}, // V.25 answer tone, with no phase reversals
	"bell":     {Freqs: []float64{2225}, Level: -12}, // the answer tone of Bell 103 and Bell 212A
}

// parseTone reads a tone: a name of namedTones, or frequencies joined
// with "+", for example "350+440".
func parseTone(s string) (tone.Tone, error) {
	if t, ok := namedTones[s]; ok {
		return t, nil
	}
	t := tone.Tone{Level: -13}
	for f := range strings.SplitSeq(s, "+") {
		v, err := strconv.ParseFloat(f, 64)
		if err != nil || v <= 0 || v >= 4000 {
			return tone.Tone{}, fmt.Errorf("app.tone: %q is not a tone name or a frequency below 4000 Hz", s)
		}
		t.Freqs = append(t.Freqs, v)
	}
	if len(t.Freqs) > 2 {
		return tone.Tone{}, errors.New("app.tone: more than two frequencies")
	}
	return t, nil
}

// runTone is app.tone. It answers and sends a tone, then hangs up.
//
//   - args: args[0] is the tone (parseTone). Options: "level=" in
//     dBm0, "on=" and "off=" for a cadence in seconds, "time=" for the
//     longest time in seconds (default 600), and "ring=" for the
//     seconds of ringing before the answer (answer supervision test).
func runTone(ctx context.Context, call module.Call, args []string) error {
	pos, opts := parseOptions(args)
	if len(pos) == 0 {
		return errors.New("app.tone: no tone")
	}
	t, err := parseTone(pos[0])
	if err != nil {
		return err
	}
	if v, ok := opts["level"]; ok {
		if t.Level, err = strconv.ParseFloat(v, 64); err != nil || t.Level > 3 {
			return fmt.Errorf("app.tone: level=%q is not a level of +3 dBm0 or less", v)
		}
	}
	var d, ring time.Duration
	for _, o := range []struct {
		key string
		v   *time.Duration
		def time.Duration
	}{{"on", &t.On, t.On}, {"off", &t.Off, t.Off}, {"time", &d, maxTime}, {"ring", &ring, 0}} {
		if *o.v, err = opts.seconds(o.key, o.def); err != nil {
			return fmt.Errorf("app.tone: %w", err)
		}
	}
	if ring > 0 {
		call.Ring(ctx)
		if !wait(ctx, ring) {
			return nil
		}
	}
	return play(ctx, call, t.Source(), d)
}

// runRinging is app.ringing. The caller hears ringing, and the call is
// not answered.
//
//   - args: "time=" is the time in seconds before the hangup with cause
//     19, no answer (default 300).
func runRinging(ctx context.Context, call module.Call, args []string) error {
	_, opts := parseOptions(args)
	d, err := opts.seconds("time", 5*time.Minute)
	if err != nil {
		return fmt.Errorf("app.ringing: %w", err)
	}
	call.Ring(ctx)
	if !wait(ctx, d) {
		return nil
	}
	return call.Hangup(ctx, causeNoAnswer)
}

// hangupCauses are the names that app.hangup knows.
var hangupCauses = map[string]int{
	"busy":       causeBusy,
	"congestion": causeCongestion,
	"reorder":    causeCongestion,
	"noanswer":   causeNoAnswer,
}

// runHangup is app.hangup. It rejects the call before the answer, so
// that the phone plays its own tone. SIP sends 486 for busy and 503 for
// congestion.
//
//   - args: args[0] is a name of hangupCauses or a Q.850 cause number
//     (default 16).
func runHangup(ctx context.Context, call module.Call, args []string) error {
	cause := causeNormal
	if len(args) > 0 {
		c, ok := hangupCauses[args[0]]
		if !ok {
			n, err := strconv.Atoi(args[0])
			if err != nil || n < 1 || n > 127 {
				return fmt.Errorf("app.hangup: %q is not a cause", args[0])
			}
			c = n
		}
		cause = c
	}
	return call.Hangup(ctx, cause)
}
