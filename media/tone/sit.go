package tone

import (
	"fmt"
	"time"
)

// The parts of the special information tones (SIT) of North America.
// Each SIT has three segments. Segment 1 and 2 are low or high, and
// short or long; segment 3 is always low and long. A call analyzer
// reads the reason for the failure from the pattern.
const (
	sitShort = 276 * time.Millisecond
	sitLong  = 380 * time.Millisecond
	sitLevel = -24 // dBm0
)

// sitFreqs are the low and high frequency of each segment, in Hz.
var sitFreqs = [3][2]float64{{913.8, 985.2}, {1370.6, 1428.5}, {1776.7, 1776.7}}

// sitPattern is the duration and frequency of segment 1 and 2 of one
// SIT: true is long or high.
type sitPattern struct{ long1, high1, long2, high2 bool }

// SITs are the special information tones by code.
var SITs = map[string]sitPattern{
	"IC":  {false, false, false, false}, // intercept: number changed or disconnected
	"VC":  {true, true, false, false},   // vacant code: number not in service
	"RO1": {false, false, true, true},   // reorder, local office: incomplete digits
	"RO2": {false, true, true, false},   // reorder, distant office
	"NC1": {true, true, true, true},     // no circuit, local office: all circuits busy
	"NC2": {true, false, true, false},   // no circuit, distant office
	"IO":  {true, false, false, true},   // ineffective other: misdialing, call blocked
}

// SIT returns the source of one special information tone.
//
//   - code: a key of SITs, for example "VC".
func SIT(code string) (Source, error) {
	p, ok := SITs[code]
	if !ok {
		return nil, fmt.Errorf("tone: no SIT %q", code)
	}
	seg := func(n int, long, high bool) Source {
		d, f := sitShort, sitFreqs[n][0]
		if long {
			d = sitLong
		}
		if high {
			f = sitFreqs[n][1]
		}
		return Tone{Freqs: []float64{f}, Level: sitLevel, On: d, Count: 1}.Source()
	}
	return Concat(seg(0, p.long1, p.high1), seg(1, p.long2, p.high2), seg(2, true, false)), nil
}
