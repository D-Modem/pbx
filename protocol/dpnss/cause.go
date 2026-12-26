package dpnss

// Cause is a clearing or rejection cause (ND1301 section 4, annex 3).
type Cause uint8

// The causes.
const (
	CauseNU   Cause = 0x00 // number unobtainable
	CauseAI   Cause = 0x01 // address incomplete
	CauseNT   Cause = 0x02 // network termination
	CauseSU   Cause = 0x03 // service unavailable
	CauseSI   Cause = 0x04 // subscriber incompatible
	CauseCON  Cause = 0x07 // congestion
	CauseBY   Cause = 0x08 // busy
	CauseSOS  Cause = 0x09 // subscriber out of service
	CauseICB  Cause = 0x0a // incoming calls barred
	CauseINC  Cause = 0x13 // service incompatible
	CauseACK  Cause = 0x14 // acknowledgement
	CauseSNU  Cause = 0x15 // signal not understood
	CauseSTU  Cause = 0x17 // service temporarily unavailable
	CauseREJ  Cause = 0x19 // reject
	CauseMNU  Cause = 0x1a // message not understood
	CauseROS  Cause = 0x1c // route out of service
	CauseCHOS Cause = 0x23 // channel out of service
	CauseAB   Cause = 0x29 // access barred
	CauseCT   Cause = 0x30 // call termination: normal clearing
)

// toQ850 maps the causes to Q.850 causes. A cause that is not in the
// map is 31 (normal, unspecified).
var toQ850 = map[Cause]uint8{
	CauseNU:   1,
	CauseAI:   28,
	CauseNT:   41,
	CauseSU:   63,
	CauseSI:   88,
	CauseCON:  34,
	CauseBY:   17,
	CauseSOS:  27,
	CauseICB:  21,
	CauseINC:  65,
	CauseACK:  16,
	CauseSNU:  95,
	CauseSTU:  41,
	CauseREJ:  21,
	CauseMNU:  97,
	CauseROS:  38,
	CauseCHOS: 44,
	CauseAB:   21,
	CauseCT:   16,
}

// fromQ850 maps the Q.850 causes that have a DPNSS cause.
var fromQ850 = map[uint8]Cause{
	1:   CauseNU,
	3:   CauseNU,
	16:  CauseCT,
	17:  CauseBY,
	18:  CauseCT,
	19:  CauseCT,
	21:  CauseICB,
	22:  CauseNU,
	27:  CauseSOS,
	28:  CauseAI,
	34:  CauseCON,
	38:  CauseROS,
	41:  CauseCON,
	42:  CauseCON,
	44:  CauseCHOS,
	47:  CauseCON,
	58:  CauseSU,
	63:  CauseSU,
	65:  CauseINC,
	88:  CauseSI,
	102: CauseNT,
}

// Q850 returns the Q.850 cause of a DPNSS cause.
func (c Cause) Q850() uint8 {
	if v, ok := toQ850[c]; ok {
		return v
	}
	return 31
}

// CauseOf returns the DPNSS cause of a Q.850 cause: CT for the other
// normal causes (1 to 31), NT for the rest.
func CauseOf(q850 uint8) Cause {
	if c, ok := fromQ850[q850]; ok {
		return c
	}
	if q850 < 32 {
		return CauseCT
	}
	return CauseNT
}
