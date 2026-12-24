// Package amd tells a person from an answering machine on a call that
// D-PBX made (answering machine detection). It measures the energy of
// the audio after the answer, in the same way as the classic detectors
// of call centers: a person says a short word, for example "Hello?",
// and then waits; a machine plays a long greeting with many words.
//
// Detector holds the rules and works on samples, so that tests can give
// it synthetic audio. Detect reads the audio of a leg. WaitGreetingEnd
// waits for the end of a greeting and its beep, before a message.
package amd

import (
	"context"
	"errors"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
)

// Result is what Detect found.
type Result string

// The results of Detect.
const (
	Human   Result = "human"   // a person answered
	Machine Result = "machine" // an answering machine or voicemail answered
	NotSure Result = "notsure" // the analysis time ended with no decision
)

// Config holds the rules, in milliseconds. The zero value of a field
// selects its default, which is the default of the common call center
// detectors.
type Config struct {
	// InitialSilence is the longest silence before the first word.
	// More silence is a machine. Default 2500.
	InitialSilence int `json:"initial_silence"`
	// Greeting is the longest greeting of a person. A longer greeting
	// is a machine. Default 1500.
	Greeting int `json:"greeting"`
	// AfterGreeting is the silence after the greeting that shows a
	// person, who waits for an answer. Default 800.
	AfterGreeting int `json:"after_greeting"`
	// Total is the longest analysis. Then the result is NotSure.
	// Default 5000.
	Total int `json:"total"`
	// MinWord is the shortest sound that is a word. Default 100.
	MinWord int `json:"min_word"`
	// BetweenWords is the shortest silence between two words.
	// Default 50.
	BetweenWords int `json:"between_words"`
	// MaxWords is the most words of a person. More words are a
	// machine. Default 3.
	MaxWords int `json:"max_words"`
	// Threshold is the mean amplitude (of 32767) under which the audio
	// is silence. Default 256.
	Threshold int `json:"threshold"`
}

// rules is a Config with the defaults set, as durations.
type rules struct {
	initialSilence, greeting, afterGreeting, total, minWord, betweenWords time.Duration
	maxWords, threshold                                                   int
}

// rules returns the rules of the configuration, with the defaults set.
func (c Config) rules() rules {
	ms := func(v, def int) time.Duration {
		if v <= 0 {
			v = def
		}
		return time.Duration(v) * time.Millisecond
	}
	r := rules{
		initialSilence: ms(c.InitialSilence, 2500), greeting: ms(c.Greeting, 1500),
		afterGreeting: ms(c.AfterGreeting, 800), total: ms(c.Total, 5000),
		minWord: ms(c.MinWord, 100), betweenWords: ms(c.BetweenWords, 50),
		maxWords: c.MaxWords, threshold: c.Threshold,
	}
	if r.maxWords <= 0 {
		r.maxWords = 3
	}
	if r.threshold <= 0 {
		r.threshold = 256
	}
	return r
}

// Detector applies the rules to audio, one piece at a time. Make it
// with NewDetector. It is not safe for concurrent use.
type Detector struct {
	cfg     rules
	elapsed time.Duration // all the audio so far
	silence time.Duration // the silence that runs now
	voice   time.Duration // the sound that runs now
	speech  time.Duration // all the sound since the first word
	inWord  bool
	words   int
	result  Result
	reason  string
}

// NewDetector returns a detector with the rules of cfg.
func NewDetector(cfg Config) *Detector { return &Detector{cfg: cfg.rules()} }

// Result returns the result and its reason, or "" while the analysis
// runs.
func (d *Detector) Result() (Result, string) { return d.result, d.reason }

// Feed gives the detector the next piece of audio, usually one frame.
// It returns the result when the analysis ends, else "".
//
//   - pcm: 16-bit linear samples at 8000 samples per second.
func (d *Detector) Feed(pcm []int16) Result {
	if d.result != "" || len(pcm) == 0 {
		return d.result
	}
	return d.feed(len(pcm), Energy(pcm) >= d.cfg.threshold)
}

// FeedSilence gives the detector a piece of silence, for example a
// comfort noise frame.
//
//   - n: the number of samples.
func (d *Detector) FeedSilence(n int) Result {
	if d.result != "" || n <= 0 {
		return d.result
	}
	return d.feed(n, false)
}

// feed applies the rules to n samples that are sound or silence.
func (d *Detector) feed(n int, sound bool) Result {
	dur := time.Duration(n) * time.Second / 8000
	d.elapsed += dur
	if sound {
		d.silence = 0
		d.voice += dur
		if d.words > 0 || d.voice >= d.cfg.minWord {
			d.speech += dur
		}
		if !d.inWord && d.voice >= d.cfg.minWord {
			d.inWord = true
			d.words++
			d.speech += d.voice - dur // the start of the word counts too
			if d.words > d.cfg.maxWords {
				return d.end(Machine, "too many words")
			}
		}
		if d.speech >= d.cfg.greeting {
			return d.end(Machine, "long greeting")
		}
	} else {
		d.silence += dur
		if d.silence >= d.cfg.betweenWords {
			d.voice, d.inWord = 0, false
		}
		if d.words == 0 && d.silence >= d.cfg.initialSilence {
			return d.end(Machine, "long silence at the start")
		}
		if d.words > 0 && d.silence >= d.cfg.afterGreeting {
			return d.end(Human, "short greeting, then silence")
		}
	}
	if d.elapsed >= d.cfg.total {
		return d.end(NotSure, "no decision in the analysis time")
	}
	return ""
}

// end sets the result.
func (d *Detector) end(r Result, reason string) Result {
	d.result, d.reason = r, reason
	return r
}

// Energy returns the mean absolute amplitude of samples.
func Energy(pcm []int16) int {
	if len(pcm) == 0 {
		return 0
	}
	var sum int
	for _, s := range pcm {
		if s < 0 {
			sum -= int(s)
		} else {
			sum += int(s)
		}
	}
	return sum / len(pcm)
}

// Detect reads the audio of a call that answered, and tells if a
// person or a machine answered. A telephone event (a key) shows a
// person. It returns NotSure and the error if the audio ends.
//
//   - ep: the media of the answered leg, in G.711.
//   - cfg: the rules.
func Detect(ctx context.Context, ep media.Endpoint, cfg Config) (Result, string, error) {
	d := NewDetector(cfg)
	ctx, cancel := context.WithTimeout(ctx, d.cfg.total+time.Second)
	defer cancel()
	law := ep.Format().Codec
	var pcm []int16
	for {
		f, err := ep.ReadFrame(ctx)
		if err != nil {
			if ctx.Err() != nil && ctx.Err() == context.DeadlineExceeded {
				return NotSure, "no audio in the analysis time", nil
			}
			return NotSure, "the audio ended", err
		}
		var r Result
		switch {
		case f.Event:
			r = d.end(Human, "a key")
		case f.CN:
			r = d.FeedSilence(ep.Format().Samples())
		default:
			r = d.Feed(decode(&pcm, f.Payload, law))
		}
		f.Release()
		if r != "" {
			res, reason := d.Result()
			return res, reason, nil
		}
	}
}

// WaitGreetingEnd waits until the greeting of a machine and its beep
// end: a silence of the given length after the last sound. Then a
// message goes on the tape. It returns at the latest after max.
//
//   - ep: the media of the leg.
//   - silence: the silence that ends the greeting, for example 1 s.
//   - max: the longest wait, for example 30 s.
//   - threshold: the silence threshold; 0 for the default.
func WaitGreetingEnd(ctx context.Context, ep media.Endpoint, silence, max time.Duration, threshold int) error {
	if threshold <= 0 {
		threshold = 256
	}
	ctx, cancel := context.WithTimeout(ctx, max)
	defer cancel()
	law := ep.Format().Codec
	var (
		pcm   []int16
		quiet time.Duration
	)
	for quiet < silence {
		f, err := ep.ReadFrame(ctx)
		if err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return nil // the longest wait: leave the message now
			}
			return err
		}
		n := len(f.Payload)
		switch {
		case f.Event:
		case f.CN || Energy(decode(&pcm, f.Payload, law)) < threshold:
			if f.CN {
				n = ep.Format().Samples()
			}
			quiet += time.Duration(n) * time.Second / 8000
		default:
			quiet = 0
		}
		f.Release()
	}
	return nil
}

// decode decodes a G.711 payload into the buffer, and returns the
// samples.
func decode(buf *[]int16, payload []byte, law media.Codec) []int16 {
	*buf = g711.DecodeTo((*buf)[:0], payload, law)
	return *buf
}

// Options are the settings of answering machine detection in the
// configuration of an app: the rules, and what to do on a machine.
type Options struct {
	Config
	// Message is a text to say on a machine, after its beep; empty for
	// none.
	Message string `json:"message"`
	// Sound is a WAV file to play on a machine in place of Message.
	Sound string `json:"sound"`
	// NotSure is what a NotSure result counts as: "human" (the
	// default) or "machine".
	NotSure string `json:"notsure"`
}

// Validate checks the options.
func (o Options) Validate() error {
	if o.NotSure != "" && o.NotSure != string(Human) && o.NotSure != string(Machine) {
		return errors.New("amd: notsure must be \"human\" or \"machine\"")
	}
	return nil
}

// IsMachine tells if a result counts as a machine.
func (o Options) IsMachine(r Result) bool {
	return r == Machine || (r == NotSure && o.NotSure == string(Machine))
}

// LeaveMessage waits for the end of the greeting of a machine and its
// beep, and then plays a message on the tape.
//
//   - ep: the media of the leg.
//   - msg: the message.
//   - threshold: the silence threshold; 0 for the default.
func LeaveMessage(ctx context.Context, ep media.Endpoint, msg tone.Source, threshold int) error {
	if err := WaitGreetingEnd(ctx, ep, time.Second, 30*time.Second, threshold); err != nil {
		return err
	}
	return tone.NewPlayer(ep).Play(ctx, msg, 0)
}
