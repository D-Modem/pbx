package gsm

// profile is the AT commands of one family of modems. The commands of
// each list run in order; a failure is logged and the next one runs.
type profile struct {
	init   []string // after the common start commands
	before []string // before ATD and ATA
	active []string // when the call is answered: start the audio port
	end    []string // when the call ends: stop the audio port
	// packedUSSD: the modem gives and takes USSD text as packed GSM
	// 7-bit octets in hex.
	packedUSSD bool
}

// common are the start commands of all modems: no echo, numeric
// errors, the calling number, SMS in PDU mode with a +CMTI for each new
// message, the GSM character set, and USSD results as URCs.
var common = []string{
	"ATE0", "AT+CMEE=1", "AT+CLIP=1", "AT+CRC=0", "AT+CMGF=0",
	"AT+CNMI=2,1,0,0,0", `AT+CSCS="GSM"`, "AT+CUSD=1",
}

// profiles are the known families, by the "model" of the configuration.
var profiles = map[string]profile{
	// Quectel EC2x, EG2x and EG9x: voice over USB on the NMEA port
	// (AT+QPCMV=1,0). The URCs go to the AT port, so that they do not
	// mix with the audio, and the GPS output stops, because it uses the
	// same port.
	"quectel": {
		init:   []string{`AT+QURCCFG="urcport","usbat"`, `AT+QGPSCFG="outport","none"`},
		before: []string{"AT+QPCMV=1,0"},
		end:    []string{"AT+QPCMV=0"},
	},
	// SIMCom SIM7100, SIM7500 and SIM7600: USB audio starts with
	// AT+CPCMREG=1 after the call is answered.
	"simcom": {
		active: []string{"AT+CPCMREG=1"},
		end:    []string{"AT+CPCMREG=0"},
	},
	// Huawei E1550, E173 and similar: the audio port starts with
	// AT^DDSETEX=2. USSD text is packed 7-bit in hex.
	"huawei": {
		active:     []string{"AT^DDSETEX=2"},
		packedUSSD: true,
	},
	// generic sends only the common commands, and the commands of the
	// configuration.
	"generic": {},
}
