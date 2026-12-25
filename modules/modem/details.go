package modem

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	dmodem "github.com/D-Modem/dmodem-go"
	"github.com/D-Modem/dmodem-go/pump"
)

// details are the details of a call that the program or the server of
// the data side gets, with the names of app_dmodem: dmodem-login and
// the BBS read them.
type details struct {
	channel, callerID, dialed string
	rate                      string // tx/rx bit/s, for example "2400/2400" or "1200/75"
	txRate, rxRate            int
	modulation                string // for example "V.22bis"
	protocol, compression     string // "LAPM" or "NONE", "V42bis" or "NONE"
	connected                 time.Time
}

// connect takes the values of the connect event of the modem.
func (d *details) connect(e dmodem.Event, at time.Time) {
	tx := e.Rate
	if e.Modulation == pump.V23 {
		tx = 1200 // the answerer sends the 1200 bit/s channel and gets 75 bit/s
	}
	d.rate = fmt.Sprintf("%d/%d", tx, e.Rate)
	d.txRate, d.rxRate = tx, e.Rate
	d.modulation = e.Modulation.String()
	d.protocol, d.compression, d.connected = e.Protocol, e.Compression, at
}

// vars returns the variables in the order of the header of app_dmodem,
// then the variables that only the environment has. A value that is
// not known is empty.
func (d *details) vars() [][2]string {
	connected := ""
	if !d.connected.IsZero() {
		connected = strconv.FormatInt(d.connected.Unix(), 10)
	}
	return [][2]string{
		{"DMODEM_CHANNEL", d.channel},
		{"DMODEM_PROFILE", "app.modem"},
		{"DMODEM_RATE", d.rate},
		{"DMODEM_CALLERID", d.callerID},
		{"DMODEM_DIALED", d.dialed},
		{"DMODEM_CONNECTED", connected},
		{"DMODEM_PEER", ""},
		{"DMODEM_MODULATION", d.modulation},
		{"DMODEM_PROTOCOL", d.protocol},
		{"DMODEM_COMPRESSION", d.compression},
	}
}

// env returns the variables as NAME=value, for a program.
func (d *details) env() []string {
	var out []string
	for _, v := range d.vars() {
		out = append(out, v[0]+"="+v[1])
	}
	return out
}

// header returns the header of a socket: the first seven variables,
// one NAME=value on each line, then an empty line. A line end in a
// value (from a caller ID) would break the header, so it is removed.
func (d *details) header() string {
	var b strings.Builder
	clean := strings.NewReplacer("\r", "", "\n", "")
	for _, v := range d.vars()[:7] {
		b.WriteString(v[0] + "=" + clean.Replace(v[1]) + "\n")
	}
	b.WriteString("\n")
	return b.String()
}
