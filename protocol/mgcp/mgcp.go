// Package mgcp reads and writes the messages of the Media Gateway
// Control Protocol (MGCP 1.0, RFC 3435), and sends commands with their
// retransmissions over UDP. A call agent (D-PBX) controls the endpoints
// of media gateways: the lines of ATAs and the FXS ports of Cisco IOS
// gateways. The channel driver is package modules/mgcp.
package mgcp

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The UDP ports of MGCP.
const (
	CallAgentPort = 2727 // the port of the call agent
	GatewayPort   = 2427 // the port of a gateway
)

// The commands (verbs).
const (
	CRCX = "CRCX" // CreateConnection
	MDCX = "MDCX" // ModifyConnection
	DLCX = "DLCX" // DeleteConnection
	RQNT = "RQNT" // NotificationRequest
	NTFY = "NTFY" // Notify
	AUEP = "AUEP" // AuditEndpoint
	RSIP = "RSIP" // RestartInProgress
	EPCF = "EPCF" // EndpointConfiguration
)

// The parameter names, as D-PBX writes them.
const (
	CallID       = "C"
	ConnectionID = "I"
	RequestID    = "X"
	Requested    = "R"
	Signals      = "S"
	Observed     = "O"
	Options      = "L" // LocalConnectionOptions
	Mode         = "M"
	NotifiedEnt  = "N"
	RestartMeth  = "RM"
	ConnParams   = "P"
)

// Message is one command or one response. A command has Verb,
// Endpoint and TxID. A response has Code and TxID.
type Message struct {
	Verb     string // the command verb; empty for a response
	Code     int    // the response code; 0 for a command
	Text     string // the comment of a response
	TxID     uint32 // the transaction ID
	Endpoint string // the endpoint name of a command, for example "aaln/1@gw1"
	Params   []Param
	SDP      []byte // the session description; nil for none
}

// Param is one parameter line.
type Param struct{ Name, Value string }

// Response tells if the message is a response.
func (m *Message) Response() bool { return m.Verb == "" }

// Get returns the value of a parameter; "" if it is not there. The
// names are not case-sensitive.
func (m *Message) Get(name string) string {
	for _, p := range m.Params {
		if strings.EqualFold(p.Name, name) {
			return p.Value
		}
	}
	return ""
}

// Set adds a parameter to the message.
func (m *Message) Set(name, value string) *Message {
	m.Params = append(m.Params, Param{name, value})
	return m
}

// ErrParse tells that a message is not correct.
var ErrParse = errors.New("mgcp: bad message")

// Parse reads one message. A datagram with more messages (piggyback,
// with a "." line between them) gives the first.
func Parse(b []byte) (*Message, error) {
	if i := bytes.Index(b, []byte("\n.\n")); i >= 0 {
		b = b[:i+1]
	}
	head, sdp := b, []byte(nil)
	// The session description follows an empty line.
	for _, sep := range []string{"\r\n\r\n", "\n\n"} {
		if i := bytes.Index(b, []byte(sep)); i >= 0 {
			head, sdp = b[:i], b[i+len(sep):]
			break
		}
	}
	lines := strings.Split(strings.ReplaceAll(string(head), "\r\n", "\n"), "\n")
	f := strings.Fields(lines[0])
	if len(f) < 2 {
		return nil, fmt.Errorf("%w: %q", ErrParse, lines[0])
	}
	m := &Message{}
	if code, err := strconv.Atoi(f[0]); err == nil {
		if code < 0 || code > 999 {
			return nil, fmt.Errorf("%w: code %d", ErrParse, code)
		}
		m.Code = code
		if len(f) > 2 {
			m.Text = strings.Join(f[2:], " ")
		}
	} else {
		if len(f) < 5 || !strings.EqualFold(f[3], "MGCP") {
			return nil, fmt.Errorf("%w: %q", ErrParse, lines[0])
		}
		m.Verb, m.Endpoint = strings.ToUpper(f[0]), f[2]
	}
	tx, err := strconv.ParseUint(f[1], 10, 32)
	if err != nil || tx == 0 || tx > 999999999 {
		return nil, fmt.Errorf("%w: transaction %q", ErrParse, f[1])
	}
	m.TxID = uint32(tx)
	for _, l := range lines[1:] {
		name, value, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		m.Params = append(m.Params, Param{strings.TrimSpace(name), strings.TrimSpace(value)})
	}
	if len(bytes.TrimSpace(sdp)) > 0 {
		m.SDP = sdp
	}
	return m, nil
}

// Append appends the message to b, with CRLF line ends.
func (m *Message) Append(b []byte) []byte {
	if m.Response() {
		b = fmt.Appendf(b, "%03d %d %s\r\n", m.Code, m.TxID, cmpOr(m.Text, "OK"))
	} else {
		b = fmt.Appendf(b, "%s %d %s MGCP 1.0\r\n", m.Verb, m.TxID, m.Endpoint)
	}
	for _, p := range m.Params {
		b = fmt.Appendf(b, "%s: %s\r\n", p.Name, p.Value)
	}
	if m.SDP != nil {
		b = append(b, "\r\n"...)
		b = append(b, m.SDP...)
	}
	return b
}

// cmpOr returns a, or b if a is empty.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Event is one observed event of a Notify, for example "L/hd" or
// "D/5".
type Event struct {
	Package string // "L", "D", "G" or empty
	Name    string // "hd", "hu", "hf", "5" and so on
}

// ParseEvents reads the observed events of a Notify: a list such as
// "L/hd, D/5". The names are in lower case, except digits and keys.
func ParseEvents(v string) []Event {
	var out []Event
	for _, s := range strings.Split(v, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		// An event can have the connection, "@" and a parameter list.
		if i := strings.IndexAny(s, "@("); i >= 0 {
			s = s[:i]
		}
		pkg, name, ok := strings.Cut(s, "/")
		if !ok {
			pkg, name = "", s
		}
		out = append(out, Event{Package: strings.ToUpper(pkg), Name: strings.ToLower(name)})
	}
	return out
}

// Endpoint splits an endpoint name into the local name and the domain
// of the gateway: "aaln/1@gw1" gives "aaln/1" and "gw1".
func Endpoint(name string) (local, domain string) {
	i := strings.LastIndexByte(name, '@')
	if i < 0 {
		return name, ""
	}
	return name[:i], name[i+1:]
}

// The response codes that D-PBX uses.
const (
	CodeOK          = 200
	CodeProvisional = 100
	CodeUnknownEP   = 500 // the endpoint is unknown
	CodeNotReady    = 501 // the endpoint is not ready
	CodeUnknownCmd  = 504
	CodeUnsupported = 510 // a protocol error
)
