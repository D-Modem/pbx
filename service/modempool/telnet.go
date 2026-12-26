package modempool

import "io"

// The Telnet codes (RFC 854) that the pool uses.
const (
	iac  = 255
	dont = 254
	do   = 253
	wont = 252
	will = 251
	sb   = 250
	se   = 240

	optBinary = 0 // RFC 856
	optEcho   = 1 // RFC 857
	optSGA    = 3 // suppress go ahead, RFC 858
)

// telnetStart is what the pool sends first: the modem echoes the
// commands (ATE1), so the client must not; no go ahead; 8-bit data in
// both directions.
var telnetStart = []byte{iac, will, optEcho, iac, will, optSGA, iac, do, optSGA, iac, will, optBinary, iac, do, optBinary}

// telnetReader removes the Telnet commands from the bytes of a client
// and answers the option requests that the pool does not take. It
// also removes the NUL after a CR of a client that does not send in
// binary mode (RFC 854: CR NUL is a bare CR).
type telnetReader struct {
	r      io.Reader
	w      io.Writer // for the answers to the options
	state  int       // 0 data, 1 after IAC, 2 after the verb, 3 in a subnegotiation, 4 IAC in it
	verb   byte
	binary bool // the client sends in binary mode (WILL BINARY)
	cr     bool // the last data byte was CR
	buf    []byte
}

// The states of telnetReader.
const (
	tnData = iota
	tnIAC
	tnOption
	tnSub
	tnSubIAC
)

// Read reads data bytes. It can return 0 bytes with no error when a
// read had only Telnet commands.
func (t *telnetReader) Read(p []byte) (int, error) {
	if cap(t.buf) < len(p) {
		t.buf = make([]byte, len(p))
	}
	n, err := t.r.Read(t.buf[:len(p)])
	out := p[:0]
	var answer []byte
	for _, c := range t.buf[:n] {
		switch t.state {
		case tnData:
			switch {
			case c == iac:
				t.state = tnIAC
			case c == 0 && t.cr && !t.binary:
				t.cr = false // CR NUL is a bare CR
			default:
				t.cr = c == '\r'
				out = append(out, c)
			}
		case tnIAC:
			switch c {
			case iac:
				t.state = tnData
				t.cr = false
				out = append(out, iac) // an escaped 255
			case do, dont, will, wont:
				t.state, t.verb = tnOption, c
			case sb:
				t.state = tnSub
			default:
				t.state = tnData // NOP, AYT and the other commands
			}
		case tnOption:
			t.state = tnData
			answer = t.option(answer, t.verb, c)
		case tnSub:
			if c == iac {
				t.state = tnSubIAC
			}
		case tnSubIAC:
			t.state = tnSub
			if c == se {
				t.state = tnData
			}
		}
	}
	if len(answer) > 0 {
		t.w.Write(answer)
	}
	return len(out), err
}

// option takes one option request of the client and appends the
// answer, if one is necessary.
//
//   - verb: DO, DONT, WILL or WONT.
//   - opt: the option.
func (t *telnetReader) option(answer []byte, verb, opt byte) []byte {
	switch verb {
	case will:
		if opt == optBinary {
			t.binary = true
		}
		if opt != optBinary && opt != optSGA {
			answer = append(answer, iac, dont, opt)
		}
	case wont:
		if opt == optBinary {
			t.binary = false
		}
	case do:
		if opt != optBinary && opt != optSGA && opt != optEcho {
			answer = append(answer, iac, wont, opt)
		}
	}
	return answer
}

// telnetWriter doubles each 255 byte (IAC) of the data, so that the
// client does not read it as a command.
type telnetWriter struct {
	w   io.Writer
	buf []byte
}

// Write writes the data with each 255 doubled.
func (t *telnetWriter) Write(p []byte) (int, error) {
	t.buf = t.buf[:0]
	for _, c := range p {
		t.buf = append(t.buf, c)
		if c == iac {
			t.buf = append(t.buf, iac)
		}
	}
	if _, err := t.w.Write(t.buf); err != nil {
		return 0, err
	}
	return len(p), nil
}
