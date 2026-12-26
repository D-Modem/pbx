package pad

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// The X.3 parameters that the PAD uses.
const (
	parEscape   = 1  // 0: no escape to command mode; 1: DLE (Ctrl-P)
	parEcho     = 2  // 1: the PAD echoes the characters of the terminal
	parForward  = 3  // the characters that send a packet: 0 none, 2 CR, 126 all control characters
	parIdle     = 4  // the idle timer in 1/20 s; 0: no timer
	parLFInsert = 13 // 1: a LF after each CR to the terminal
	parDelete   = 16 // the character that deletes the last character in command mode
)

// maxParam is the highest X.3 parameter number (X.3 1988: 22).
const maxParam = 22

// defaultParams is the X.3 simple standard profile, with the echo on,
// for a dial-up terminal.
var defaultParams = [maxParam + 1]byte{
	1: 1, 2: 1, 3: 126, 4: 0, 5: 0, 6: 1, 7: 2, 8: 0, 9: 0, 10: 0, 11: 14,
	12: 1, 13: 0, 14: 0, 15: 0, 16: 127, 17: 24, 18: 18, 19: 2, 20: 0, 21: 0, 22: 0,
}

// params are the X.3 parameters of one terminal.
type params [maxParam + 1]byte

// isForward tells if a character from the terminal sends the buffer
// to the host (parameter 3).
func (p *params) isForward(c byte) bool {
	switch p[parForward] {
	case 0:
		return false
	case 2:
		return c == '\r'
	default:
		// 126 and the other masks: all control characters, and DEL.
		return c < 0x20 || c == 0x7f
	}
}

// parsePairs reads "n:v,n:v" (X.28 SET) into parameter numbers and
// values.
func parsePairs(s string) ([][2]int, error) {
	var out [][2]int
	for item := range strings.SplitSeq(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(item), ":")
		n, err1 := strconv.Atoi(k)
		val, err2 := strconv.Atoi(v)
		if !ok || err1 != nil || err2 != nil || n < 1 || n > maxParam || val < 0 || val > 255 {
			return nil, fmt.Errorf("pad: bad parameter %q", item)
		}
		out = append(out, [2]int{n, val})
	}
	return out, nil
}

// text returns "PAR n:v,n:v" for the parameters, or for all
// parameters when nums is empty.
func (p *params) text(nums []int) string {
	if len(nums) == 0 {
		for n := 1; n <= maxParam; n++ {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = fmt.Sprintf("%d:%d", n, p[n])
	}
	return "PAR " + strings.Join(parts, ",")
}

// X.29 message codes: the first octet of a message with the Q bit.
const (
	x29ParamInd  = 0x00 // parameter indication: the answer of the PAD
	x29InviteClr = 0x01 // invitation to clear
	x29SetParams = 0x02 // set
	x29ReadParam = 0x04 // read
	x29SetRead   = 0x06 // set and read
)

// x29 acts on one X.29 message of the host. It returns the answer to
// send with the Q bit (nil for none), and tells if the host asks to
// clear the call.
//
//   - m: the message, from its first octet.
func (p *params) x29(m []byte) (answer []byte, clear bool) {
	if len(m) == 0 {
		return nil, false
	}
	pairs := m[1:]
	switch m[0] {
	case x29InviteClr:
		return nil, true
	case x29SetParams, x29SetRead:
		for i := 0; i+1 < len(pairs); i += 2 {
			if n := int(pairs[i]); n >= 1 && n <= maxParam {
				p[n] = pairs[i+1]
			}
		}
		if m[0] == x29SetParams {
			return nil, false
		}
	case x29ReadParam:
	default:
		return nil, false
	}
	// The answer gives the asked parameters, or all of them.
	answer = []byte{x29ParamInd}
	if len(pairs) == 0 {
		for n := 1; n <= maxParam; n++ {
			answer = append(answer, byte(n), p[n])
		}
		return answer, false
	}
	for i := 0; i < len(pairs); i += 2 {
		if n := int(pairs[i]); n >= 1 && n <= maxParam {
			answer = append(answer, byte(n), p[n])
		}
	}
	return answer, false
}
