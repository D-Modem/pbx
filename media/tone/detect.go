package tone

import (
	"math"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// modemFreqs are the tones that start a modem or fax call (in Hz):
//
//   - 2100: the answer tone of V.25 (ANS) and V.8 (ANSam, the same tone
//     with 15 Hz amplitude modulation), and the CED tone of fax.
//   - 2225: the answer tone of Bell 103 and Bell 212A.
//   - 1300: the calling tone of V.25.
//   - 1100: the calling tone of fax (CNG).
var modemFreqs = [...]float64{2100, 2225, 1300, FaxCNG}

// Detection limits.
const (
	// modemHold is how long one tone must last. The answer tones last
	// 2.6 s or more and the calling tones 0.5 s or more; speech and
	// music seldom hold one pure tone this long.
	modemHold = 300 * time.Millisecond
	// minPurity is the part of the power of a block that must be in
	// the tone.
	minPurity = 0.6
	// minLevel is the lowest mean square of a block, about -43 dBm0.
	minLevel = 60.0 * 60.0
)

// ModemDetector finds the answer or calling tone of a modem or a fax
// machine in G.711 audio. It is for one direction of one call, from one
// goroutine.
type ModemDetector struct {
	coeffs [len(modemFreqs)]float64
	tone   int           // the index of the tone of the last block; -1 for none
	held   time.Duration // how long that tone lasts
	found  bool
	pcm    []int16
}

// NewModemDetector returns a detector with no tone heard.
func NewModemDetector() *ModemDetector {
	d := &ModemDetector{tone: -1}
	for i, f := range modemFreqs {
		d.coeffs[i] = 2 * math.Cos(2*math.Pi*f/rate)
	}
	return d
}

// Found tells if a modem or fax tone was heard.
func (d *ModemDetector) Found() bool { return d.found }

// FaxCNG is the frequency of the calling tone of a fax machine, in Hz.
const FaxCNG = 1100

// Freq returns the frequency of the tone that was heard, in Hz, or 0
// before Found.
func (d *ModemDetector) Freq() float64 {
	if !d.found {
		return 0
	}
	return modemFreqs[d.tone]
}

// Feed checks one frame of audio. It returns true from the frame where
// a tone has lasted modemHold. Frames that are not G.711 are ignored.
//
//   - codec: media.CodecPCMU or media.CodecPCMA.
//   - payload: the G.711 samples of the frame.
func (d *ModemDetector) Feed(codec media.Codec, payload []byte) bool {
	if d.found || len(payload) == 0 || (codec != media.CodecPCMU && codec != media.CodecPCMA) {
		return d.found
	}
	d.pcm = g711.DecodeTo(d.pcm[:0], payload, codec)
	tone := d.block(d.pcm)
	if tone < 0 || tone != d.tone {
		d.tone, d.held = tone, 0
		if tone < 0 {
			return false
		}
	}
	d.held += time.Duration(len(d.pcm)) * time.Second / rate
	d.found = d.held >= modemHold
	return d.found
}

// block returns the index of the tone of one block, or -1 if the block
// is quiet or not a pure tone. It uses the Goertzel algorithm for each
// tone.
func (d *ModemDetector) block(s []int16) int {
	var total float64
	var s1, s2 [len(modemFreqs)]float64
	for _, v := range s {
		x := float64(v)
		total += x * x
		for i, k := range d.coeffs {
			s1[i], s2[i] = x+k*s1[i]-s2[i], s1[i]
		}
	}
	n := float64(len(s))
	if total/n < minLevel {
		return -1
	}
	for i, k := range d.coeffs {
		// The power in the tone, as a part of the power of the block.
		p := (s1[i]*s1[i] + s2[i]*s2[i] - k*s1[i]*s2[i]) / (total * n / 2)
		if p >= minPurity {
			return i
		}
	}
	return -1
}

// FaxWatcher finds the calling tone (CNG) of a fax machine in the audio
// of a caller, for a time after the start. It is for one direction of
// one call, from one goroutine.
type FaxWatcher struct {
	d     *ModemDetector
	limit time.Duration // how long to listen; 0 for no limit
	heard time.Duration // the audio checked so far
	done  bool          // CNG was found, or the time or a modem tone ended the watch
}

// NewFaxWatcher returns a watcher that listens for limit.
//
//   - limit: how long to listen from the first frame; 0 for the whole
//     call.
func NewFaxWatcher(limit time.Duration) *FaxWatcher {
	return &FaxWatcher{d: NewModemDetector(), limit: limit}
}

// Feed checks one frame. It returns true once: on the frame where the
// CNG tone has lasted long enough. Another modem tone, or the end of
// the time, stops the watch with no result.
//
//   - codec: media.CodecPCMU or media.CodecPCMA; other codecs are
//     ignored.
//   - payload: the G.711 samples of the frame.
func (w *FaxWatcher) Feed(codec media.Codec, payload []byte) bool {
	if w.done {
		return false
	}
	w.heard += time.Duration(len(payload)) * time.Second / rate
	if w.d.Feed(codec, payload) {
		w.done = true
		return w.d.Freq() == FaxCNG
	}
	if w.limit > 0 && w.heard >= w.limit {
		w.done = true
	}
	return false
}

// SilenceLevel is the mean square below which a frame is silence, about
// -43 dBm0.
const SilenceLevel = minLevel

// Level returns the mean square of the samples of a G.711 frame, or 0
// for another codec or an empty frame.
//
//   - codec: media.CodecPCMU or media.CodecPCMA.
//   - payload: the G.711 samples.
func Level(codec media.Codec, payload []byte) float64 {
	if len(payload) == 0 || (codec != media.CodecPCMU && codec != media.CodecPCMA) {
		return 0
	}
	decode := g711.DecodeULaw
	if codec == media.CodecPCMA {
		decode = g711.DecodeALaw
	}
	var sum float64
	for _, b := range payload {
		v := float64(decode(b))
		sum += v * v
	}
	return sum / float64(len(payload))
}
