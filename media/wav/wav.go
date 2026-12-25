// Package wav reads WAV files of 16-bit PCM and changes their sample
// rate to the 8000 Hz of telephone audio. Speech engines and sound
// files for prompts use it.
package wav

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// ErrFormat tells that a file is not a WAV file of 16-bit PCM.
var ErrFormat = errors.New("wav: not a WAV file of 16-bit PCM")

// maxData is the largest data chunk that Decode reads: 10 minutes of
// 48 kHz stereo. A prompt is much shorter.
const maxData = 10 * 60 * 48000 * 4

// Decode reads a WAV file and returns its samples as mono, with its
// sample rate. Stereo is mixed to mono. Chunks other than "fmt " and
// "data" are skipped.
//
//   - r: the file.
func Decode(r io.Reader) (samples []int16, rate int, err error) {
	b, channels, rate, err := read(r)
	if err != nil {
		return nil, 0, err
	}
	return mono(b, channels), rate, nil
}

// DecodeChannels reads a WAV file and returns the samples of each
// channel, with the sample rate. For example, a call recording has the
// caller on channel 0 and the other side on channel 1.
//
//   - r: the file.
func DecodeChannels(r io.Reader) (chans [][]int16, rate int, err error) {
	b, channels, rate, err := read(r)
	if err != nil {
		return nil, 0, err
	}
	frame := 2 * channels
	n := len(b) / frame
	chans = make([][]int16, channels)
	for c := range chans {
		chans[c] = make([]int16, n)
		for i := range n {
			chans[c][i] = int16(binary.LittleEndian.Uint16(b[i*frame+2*c:]))
		}
	}
	return chans, rate, nil
}

// read reads the header of a WAV file and returns its data chunk, the
// number of channels and the sample rate.
func read(r io.Reader) (data []byte, channels, rate int, err error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return nil, 0, 0, ErrFormat
	}
	for {
		var ch [8]byte
		if _, err := io.ReadFull(r, ch[:]); err != nil {
			return nil, 0, 0, ErrFormat
		}
		id, size := string(ch[0:4]), binary.LittleEndian.Uint32(ch[4:])
		switch {
		case id == "fmt " && size >= 16 && size < 1024:
			f := make([]byte, size)
			if _, err := io.ReadFull(r, f); err != nil {
				return nil, 0, 0, ErrFormat
			}
			format, bits := binary.LittleEndian.Uint16(f[0:]), binary.LittleEndian.Uint16(f[14:])
			channels, rate = int(binary.LittleEndian.Uint16(f[2:])), int(binary.LittleEndian.Uint32(f[4:]))
			// 0xfffe is WAVE_FORMAT_EXTENSIBLE; its sub-format is PCM
			// for the files of the usual engines.
			if (format != 1 && format != 0xfffe) || bits != 16 || channels < 1 || channels > 2 || rate < 4000 || rate > 192000 {
				return nil, 0, 0, fmt.Errorf("%w: format %d, %d bits, %d channels, %d Hz", ErrFormat, format, bits, channels, rate)
			}
		case id == "data" && channels > 0:
			// Some engines write a size of 0 or 0xffffffff for a pipe:
			// then read to the end.
			n := int64(size)
			if size == 0 || size > maxData {
				n = maxData
			}
			b, err := io.ReadAll(io.LimitReader(r, n))
			if err != nil {
				return nil, 0, 0, err
			}
			return b, channels, rate, nil
		default:
			if _, err := io.CopyN(io.Discard, r, int64(size)+int64(size&1)); err != nil {
				return nil, 0, 0, ErrFormat
			}
		}
	}
}

// mono converts little-endian 16-bit frames to mono samples.
func mono(b []byte, channels int) []int16 {
	frame := 2 * channels
	out := make([]int16, len(b)/frame)
	for i := range out {
		var sum int
		for c := range channels {
			sum += int(int16(binary.LittleEndian.Uint16(b[i*frame+2*c:])))
		}
		out[i] = int16(sum / channels)
	}
	return out
}

// taps is the half-width of the resampling filter, in input samples at
// the lower rate. 16 gives a stop band of more than 60 dB, which is
// sufficient for speech on a telephone line.
const taps = 16

// Resample changes the sample rate with a windowed sinc filter
// (Blackman window). The filter cuts at 0.45 times the lower rate, so
// that downsampling makes no aliases.
//
// The output positions repeat in the input with a period of to/gcd
// outputs (160 for 22050 to 8000 Hz). Thus Resample computes the
// weights of each of these phases one time (a polyphase filter).
//
//   - in: the samples.
//   - from, to: the sample rates in Hz.
func Resample(in []int16, from, to int) []int16 {
	if from == to || len(in) == 0 {
		return in
	}
	ratio := float64(to) / float64(from)
	cut := 0.9 * math.Min(1, ratio) // the cutoff, as a share of the input Nyquist frequency
	half := float64(taps) / math.Min(1, ratio)
	reach := int(math.Ceil(half))

	g := gcd(from, to)
	phases := make([][]float64, to/g) // the weights of input samples floor(center)-reach+k
	out := make([]int16, int(float64(len(in))*ratio))
	for i := range out {
		base, rem := (i*from)/to, (i*from)%to
		p := rem / g
		w := phases[p]
		if w == nil {
			frac := float64(rem) / float64(to)
			w = make([]float64, 2*reach+1)
			for k := range w {
				x := float64(k-reach) - frac
				if math.Abs(x) < half {
					w[k] = cut * sinc(cut*x) * blackman(x/half)
				}
			}
			phases[p] = w
		}
		var sum, wsum float64
		for k, wk := range w {
			j := base - reach + k
			if j < 0 || j >= len(in) {
				continue
			}
			sum += wk * float64(in[j])
			wsum += wk
		}
		if wsum != 0 {
			sum /= wsum // keep the DC gain at 1, also at the ends
		}
		out[i] = int16(math.Max(-32768, math.Min(32767, math.Round(sum))))
	}
	return out
}

// gcd returns the greatest common divisor.
func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// sinc is sin(pi x) / (pi x).
func sinc(x float64) float64 {
	if x == 0 {
		return 1
	}
	return math.Sin(math.Pi*x) / (math.Pi * x)
}

// blackman is the Blackman window on -1 to 1.
func blackman(x float64) float64 {
	if x <= -1 || x >= 1 {
		return 0
	}
	t := math.Pi * (x + 1)
	return 0.42 - 0.5*math.Cos(t) + 0.08*math.Cos(2*t)
}

// Encode writes samples as a mono 16-bit WAV file, for tests and for
// the cache of prompts.
//
//   - w: the destination.
//   - samples: the audio.
//   - rate: the sample rate in Hz.
func Encode(w io.Writer, samples []int16, rate int) error {
	return EncodeChannels(w, samples, rate, 1)
}

// EncodeChannels writes samples as a 16-bit WAV file.
//
//   - w: the destination.
//   - samples: the audio. In stereo, the samples alternate left and right.
//   - rate: the sample rate in Hz.
//   - channels: 1 (mono) or 2 (stereo).
func EncodeChannels(w io.Writer, samples []int16, rate, channels int) error {
	b := header(make([]byte, 0, 44+2*len(samples)), rate, channels, 2*len(samples))
	for _, s := range samples {
		b = binary.LittleEndian.AppendUint16(b, uint16(s))
	}
	_, err := w.Write(b)
	return err
}

// header appends the 44-byte header of a 16-bit PCM WAV file.
//
//   - rate: the sample rate in Hz.
//   - channels: 1 (mono) or 2 (stereo).
//   - data: the size of the samples in bytes.
func header(b []byte, rate, channels, data int) []byte {
	block := 2 * channels
	b = append(b, "RIFF"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(36+data))
	b = append(b, "WAVEfmt "...)
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, 1) // PCM
	b = binary.LittleEndian.AppendUint16(b, uint16(channels))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate*block))
	b = binary.LittleEndian.AppendUint16(b, uint16(block))
	b = binary.LittleEndian.AppendUint16(b, 16)
	b = append(b, "data"...)
	return binary.LittleEndian.AppendUint32(b, uint32(data))
}

// Writer writes a WAV file of 16-bit PCM as the samples come. Close
// writes the sizes in the header.
type Writer struct {
	w        io.WriteSeeker
	rate     int
	channels int
	data     int    // bytes of samples written
	buf      []byte // reused for each Write
}

// NewWriter writes the header and returns a writer.
//
//   - w: the file. It must be at its start.
//   - rate: the sample rate in Hz.
//   - channels: 1 (mono) or 2 (stereo, with the samples interleaved).
func NewWriter(w io.WriteSeeker, rate, channels int) (*Writer, error) {
	if _, err := w.Write(header(nil, rate, channels, 0)); err != nil {
		return nil, err
	}
	return &Writer{w: w, rate: rate, channels: channels}, nil
}

// Write appends samples. In stereo, they alternate left and right.
func (w *Writer) Write(samples []int16) error {
	w.buf = w.buf[:0]
	for _, s := range samples {
		w.buf = binary.LittleEndian.AppendUint16(w.buf, uint16(s))
	}
	n, err := w.w.Write(w.buf)
	w.data += n
	return err
}

// Close writes the sizes in the header. It does not close the file.
func (w *Writer) Close() error {
	if _, err := w.w.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err := w.w.Write(header(nil, w.rate, w.channels, w.data))
	return err
}
