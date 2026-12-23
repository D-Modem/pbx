// Package gsm is the GSM 06.10 full rate speech codec (ETSI EN 300 961,
// RPE-LTP): 160 samples of 8 kHz audio in one 33-byte frame, 13 kbit/s.
// The arithmetic is the fixed-point arithmetic of the standard, so
// that the output is bit-exact.
package gsm

import "math/bits"

// The limits of a 16-bit word.
const (
	minWord = -32768
	maxWord = 32767
)

// sat limits a value to a 16-bit word.
func sat(v int32) int16 {
	switch {
	case v < minWord:
		return minWord
	case v > maxWord:
		return maxWord
	}
	return int16(v)
}

// add adds two words with saturation.
func add(a, b int16) int16 { return sat(int32(a) + int32(b)) }

// sub subtracts two words with saturation.
func sub(a, b int16) int16 { return sat(int32(a) - int32(b)) }

// mult is the fractional product of two words, truncated.
func mult(a, b int16) int16 {
	if a == minWord && b == minWord {
		return maxWord
	}
	return int16((int32(a) * int32(b)) >> 15)
}

// multR is the fractional product of two words, rounded.
func multR(a, b int16) int16 {
	if a == minWord && b == minWord {
		return maxWord
	}
	return int16((int32(a)*int32(b) + 16384) >> 15)
}

// abs returns the absolute value of a word; -32768 gives 32767.
func abs(a int16) int16 {
	if a < 0 {
		if a == minWord {
			return maxWord
		}
		return -a
	}
	return a
}

// lAdd adds two long words with saturation.
func lAdd(a, b int32) int32 {
	s := int64(a) + int64(b)
	switch {
	case s > 1<<31-1:
		return 1<<31 - 1
	case s < -1<<31:
		return -1 << 31
	}
	return int32(s)
}

// norm returns the number of left shifts that normalize a long word.
func norm(a int32) int16 {
	if a < 0 {
		if a <= -1073741824 {
			return 0
		}
		a = ^a
	}
	return int16(bits.LeadingZeros32(uint32(a)) - 1)
}

// div is the fractional division of num by denum, with 0 <= num <=
// denum.
func div(num, denum int16) int16 {
	if num == 0 {
		return 0
	}
	lnum, lden := int32(num), int32(denum)
	var d int16
	for range 15 {
		d <<= 1
		lnum <<= 1
		if lnum >= lden {
			lnum -= lden
			d++
		}
	}
	return d
}

// asr shifts right; a negative n shifts left.
func asr(a, n int16) int16 {
	switch {
	case n >= 16:
		if a < 0 {
			return -1
		}
		return 0
	case n <= -16:
		return 0
	case n < 0:
		return int16(int32(a) << -n)
	}
	return a >> n
}

// asl shifts left; a negative n shifts right.
func asl(a, n int16) int16 {
	switch {
	case n >= 16:
		return 0
	case n <= -16:
		if a < 0 {
			return -1
		}
		return 0
	case n < 0:
		return asr(a, -n)
	}
	return int16(int32(a) << n)
}

// The tables of the standard.
var (
	tabH     = [11]int16{-134, -374, 0, 2054, 5741, 8192, 5741, 2054, 0, -374, -134}
	tabDLB   = [4]int16{6554, 16384, 26214, 32767}
	tabQLB   = [4]int16{3277, 11469, 21299, 32767}
	tabNRFAC = [8]int16{29128, 26215, 23832, 21846, 20165, 18725, 17476, 16384}
	tabFAC   = [8]int16{18431, 20479, 22527, 24575, 26623, 28671, 30719, 32767}
)
