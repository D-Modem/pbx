package rtp

import (
	"time"

	"github.com/D-Modem/pbx/media"
)

// impairment is the equipment impairment of a codec in the E-model
// (ITU-T G.113 appendix I): Ie with no loss, and Bpl, the robustness
// against random packet loss with packet loss concealment.
type impairment struct{ ie, bpl float64 }

// impairments are the values of the codecs of D-PBX. A codec that is
// not here uses G.711.
var impairments = map[media.Codec]impairment{
	media.CodecPCMU: {0, 25.1},
	media.CodecPCMA: {0, 25.1},
	media.CodecG722: {0, 25.1}, // narrowband scale; the wideband E-model is not used
	media.CodecOpus: {0, 20},
	media.CodecGSM:  {20, 10},
}

// MOS returns the estimated mean opinion score (1 to 4.5) of what the
// receiver hears, from the E-model of ITU-T G.107 with the default
// values, the loss and the jitter of the report, and the codec.
//
// The one-way delay is not known without RTCP. The estimate is the
// delay of a jitter buffer: two times the jitter, one frame, and 10 ms.
// It returns 0 when the report has no packets.
//
//   - c: the codec of the stream.
func (r Report) MOS(c media.Codec) float64 {
	if r.Expected == 0 {
		return 0
	}
	imp, ok := impairments[c]
	if !ok {
		imp = impairments[media.CodecPCMU]
	}
	ppl := 0.0 // the packet loss in percent
	if r.Lost > 0 {
		ppl = float64(r.Lost) / float64(r.Expected) * 100
	}
	ta := float64((2*r.Jitter + FramePtime + 10*time.Millisecond).Milliseconds())
	return mosOf(rFactor(ta, ppl, imp))
}

// rFactor returns the transmission rating R of the E-model.
//
//   - ta: the one-way delay in ms.
//   - ppl: the packet loss in percent.
//   - imp: the codec impairment.
func rFactor(ta, ppl float64, imp impairment) float64 {
	id := 0.024 * ta // the delay impairment (simplified Id of G.107)
	if ta > 177.3 {
		id += 0.11 * (ta - 177.3)
	}
	ieEff := imp.ie + (95-imp.ie)*ppl/(ppl+imp.bpl)
	return 93.2 - id - ieEff
}

// mosOf converts R to MOS (ITU-T G.107 annex B).
func mosOf(r float64) float64 {
	switch {
	case r <= 0:
		return 1
	case r >= 100:
		return 4.5
	}
	return 1 + 0.035*r + r*(r-60)*(100-r)*7e-6
}
