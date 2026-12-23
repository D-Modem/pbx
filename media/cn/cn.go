// Package cn makes comfort noise for voice calls. When the far end sends
// no audio (a phone or a trunk with silence suppression) or sends
// comfort noise packets (RFC 3389), the caller hears dead silence and
// thinks that the call dropped. Filter puts low background noise in
// those gaps.
//
// Use it only in voice mode. Noise in a modem or fax call stops the
// connection, so data-mode calls never use this package.
package cn

import (
	"math"
	"math/rand/v2"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
)

// DefaultLevel is the noise level when the far end gives none, in -dBov
// (RFC 3389). 65 is a quiet room on a telephone line.
const DefaultLevel = 65

// The limits of the level. RFC 3389 permits 0 to 127; a level louder
// than 30 is not background noise, and 90 or more is silence in G.711.
const (
	minLevel = 30
	maxLevel = 90
)

// fullScale is the amplitude of a 0 dBov signal in 16-bit linear
// samples.
const fullScale = 32767

// tableLen is the length of the noise table: one second of samples.
// Each frame copies from a random place in it, so that the noise does
// not repeat each second.
const tableLen = 8000

// Generator makes G.711 white noise at a level. One second of noise is
// encoded into a table for each codec and level, and each frame is a
// copy from a random place in the table. A copy is about 100 times
// faster than new random samples (details.md). All the generators share
// the tables, so the memory does not grow with the number of calls.
type Generator struct {
	rng   *rand.Rand
	level byte
}

// tableKey identifies a shared noise table.
type tableKey struct {
	codec media.Codec
	level byte
}

// tables are the shared noise tables, by tableKey. At most 2 codecs and
// 61 levels: less than 1 MB.
var tables sync.Map

// NewGenerator returns a generator.
//
//   - level: the noise level in -dBov; it is clamped to 30..90.
//   - seed: the seed of the random places in the table; different
//     calls use different seeds.
func NewGenerator(level byte, seed uint64) *Generator {
	g := &Generator{rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
	g.SetLevel(level)
	return g
}

// SetLevel changes the noise level.
//
//   - level: the noise level in -dBov; it is clamped to 30..90.
func (g *Generator) SetLevel(level byte) { g.level = min(max(level, minLevel), maxLevel) }

// Level returns the noise level in -dBov.
func (g *Generator) Level() byte { return g.level }

// table returns the noise table of a codec at the current level, and
// makes it if necessary. It returns nil for a codec that is not G.711.
func (g *Generator) table(codec media.Codec) []byte {
	var enc func(int16) byte
	switch codec {
	case media.CodecPCMU:
		enc = g711.EncodeULaw
	case media.CodecPCMA:
		enc = g711.EncodeALaw
	default:
		return nil
	}
	key := tableKey{codec, g.level}
	if t, ok := tables.Load(key); ok {
		return t.([]byte)
	}
	rng := rand.New(rand.NewPCG(uint64(codec), uint64(g.level)))
	rms := fullScale * math.Pow(10, -float64(g.level)/20)
	t := make([]byte, tableLen)
	for j := range t {
		s := rng.NormFloat64() * rms
		t[j] = enc(int16(max(min(s, 32767), -32768)))
	}
	got, _ := tables.LoadOrStore(key, t)
	return got.([]byte)
}

// Fill writes noise into p, encoded for codec.
//
//   - codec: media.CodecPCMU or media.CodecPCMA. For another codec,
//     Fill writes nothing and returns false.
func (g *Generator) Fill(codec media.Codec, p []byte) bool {
	t := g.table(codec)
	if t == nil {
		return false
	}
	for len(p) > 0 {
		at := g.rng.IntN(tableLen)
		n := copy(p, t[at:])
		p = p[n:]
	}
	return true
}
