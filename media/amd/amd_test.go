package amd

import (
	"context"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// part is a piece of synthetic audio: speech-like sound or line noise.
type part struct {
	d     time.Duration
	sound bool
}

// synth makes 8 kHz audio from parts. Sound is a 300 Hz tone with a
// moving level, like a voice; silence is line noise far under the
// threshold.
func synth(seed uint64, parts ...part) []int16 {
	r := rand.New(rand.NewPCG(seed, 1))
	var out []int16
	for _, p := range parts {
		n := int(p.d * 8000 / time.Second)
		for i := range n {
			v := float64(r.IntN(121) - 60) // noise of about -55 dBov
			if p.sound {
				level := 4000 + 3000*math.Sin(float64(i)/400)
				v += level * math.Sin(2*math.Pi*300*float64(i)/8000)
			}
			out = append(out, int16(v))
		}
	}
	return out
}

// words makes a greeting of n words, each of length w, with gap
// silence between them.
func words(n int, w, gap time.Duration) []part {
	var ps []part
	for i := range n {
		if i > 0 {
			ps = append(ps, part{gap, false})
		}
		ps = append(ps, part{w, true})
	}
	return ps
}

// run feeds audio in frames of 20 ms and returns the result.
func run(pcm []int16) (Result, string) {
	d := NewDetector(Config{})
	for i := 0; i < len(pcm); i += 160 {
		if r := d.Feed(pcm[i:min(i+160, len(pcm))]); r != "" {
			break
		}
	}
	return d.Result()
}

// TestDetector checks the rules with synthetic people and machines.
func TestDetector(t *testing.T) {
	cases := []struct {
		name  string
		audio []part
		want  Result
	}{
		{"hello", []part{{300 * time.Millisecond, false}, {500 * time.Millisecond, true}, {2 * time.Second, false}}, Human},
		{"hello, this is Sam", append([]part{{200 * time.Millisecond, false}}, append(words(2, 350*time.Millisecond, 150*time.Millisecond), part{2 * time.Second, false})...), Human},
		{"a person who waits to speak", []part{{1500 * time.Millisecond, false}, {400 * time.Millisecond, true}, {time.Second, false}}, Human},
		{"long greeting", append([]part{{200 * time.Millisecond, false}}, part{4 * time.Second, true}), Machine},
		{"greeting with many words", append([]part{{200 * time.Millisecond, false}}, words(8, 250*time.Millisecond, 120*time.Millisecond)...), Machine},
		{"silent line", []part{{4 * time.Second, false}}, Machine},
		{"clicks only", []part{{100 * time.Millisecond, false}, {40 * time.Millisecond, true}, {3 * time.Second, false}}, Machine},
	}
	for _, c := range cases {
		for seed := range uint64(5) {
			if got, why := run(synth(seed, c.audio...)); got != c.want {
				t.Errorf("%s (seed %d): %s (%s), want %s", c.name, seed, got, why, c.want)
			}
		}
	}
	// Words with short pauses and no end in the analysis time.
	d := NewDetector(Config{Greeting: 3600000, MaxWords: 100})
	for _, s := range [][]int16{synth(1, words(30, 100*time.Millisecond, 100*time.Millisecond)...)} {
		for i := 0; i < len(s); i += 160 {
			d.Feed(s[i:min(i+160, len(s))])
		}
	}
	if r, _ := d.Result(); r != NotSure {
		t.Fatalf("no decision: %s, want %s", r, NotSure)
	}
}

// encode makes G.711 frames of 20 ms from audio, and writes them to a
// pipe in a goroutine.
func encode(t *testing.T, pcm []int16) *media.Pipe {
	t.Helper()
	p := media.NewPipe(media.G711u20, 1024)
	go func() {
		for i := 0; i+160 <= len(pcm); i += 160 {
			f := media.NewFrame(media.G711u20, 160)
			g711.EncodeTo(f.Payload, pcm[i:i+160], media.CodecPCMU)
			if p.WriteFrame(context.Background(), f) != nil {
				return
			}
		}
	}()
	return p
}

// TestDetect checks Detect and WaitGreetingEnd on G.711 frames.
func TestDetect(t *testing.T) {
	ctx := context.Background()
	if r, why, err := Detect(ctx, encode(t, synth(1, part{300 * time.Millisecond, false}, part{500 * time.Millisecond, true}, part{2 * time.Second, false})), Config{}); err != nil || r != Human {
		t.Fatalf("person: %s (%s), %v", r, why, err)
	}
	// A machine: a greeting, a beep, then the tape records.
	audio := synth(2, part{200 * time.Millisecond, false}, part{3 * time.Second, true}, part{300 * time.Millisecond, false}, part{500 * time.Millisecond, true}, part{3 * time.Second, false})
	p := encode(t, audio)
	if r, why, err := Detect(ctx, p, Config{}); err != nil || r != Machine {
		t.Fatalf("machine: %s (%s), %v", r, why, err)
	}
	start := time.Now()
	if err := WaitGreetingEnd(ctx, p, time.Second, 10*time.Second, 0); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the wait for the end of the greeting is too long")
	}
}

// BenchmarkFeed measures the analysis of one 20 ms frame.
func BenchmarkFeed(b *testing.B) {
	pcm := synth(1, part{20 * time.Millisecond, true})
	d := NewDetector(Config{Greeting: 1 << 40, MaxWords: 1 << 30, Total: 1 << 40})
	b.ReportAllocs()
	for b.Loop() {
		d.Feed(pcm)
	}
}
