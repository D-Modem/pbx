// Package at sends AT commands (3GPP TS 27.007 and 27.005) to a
// cellular modem, and gives the unsolicited result codes of the modem.
//
// One command runs at a time. A reader goroutine reads the lines of
// the modem. A line that starts with a known prefix of an unsolicited
// result code (for example RING or +CMTI:) goes to URCs. The other
// lines are the response of the current command.
package at

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Timeout is the default time that a command can take.
const Timeout = 10 * time.Second

// ErrClosed tells that the port is closed or its reader stopped.
var ErrClosed = errors.New("at: the port is closed")

// ErrTimeout tells that the modem did not send a final result code in
// time.
var ErrTimeout = errors.New("at: no answer from the modem")

// Error is a final result code that tells that a command failed:
// ERROR, +CME ERROR: n, +CMS ERROR: n, NO CARRIER, BUSY, NO ANSWER or
// NO DIALTONE.
type Error struct {
	Result string // the line, for example "+CME ERROR: 10"
}

// Error returns the result code.
func (e *Error) Error() string { return "at: " + e.Result }

// urcPrefixes are the starts of the unsolicited result codes. A line
// that starts with one of them is a URC, unless it is the response
// prefix of the current command.
var urcPrefixes = []string{
	"RING", "+CRING:", "+CLIP:", "+CMTI:", "+CMT:", "+CDSI:", "+CDS:", "+CUSD:",
	"VOICE CALL:", "MISSED_CALL:", "+CREG:", "+CGREG:", "+CEREG:", "+QIND:",
	"^", "+CIEV:", "+CPIN:", "SMS DONE", "PB DONE", "RDY", "+CFUN:", "NO CARRIER",
}

// finals are the final result codes that end a command.
var finals = []string{"OK", "ERROR", "+CME ERROR:", "+CMS ERROR:"}

// callFinals also end ATD and ATA. For other commands they are URCs:
// NO CARRIER tells that a call ended.
var callFinals = []string{"NO CARRIER", "BUSY", "NO ANSWER", "NO DIALTONE", "CONNECT"}

// Port is the AT command port of a modem.
type Port struct {
	rw   io.ReadWriteCloser
	urcs chan string
	done chan struct{}

	cmd sync.Mutex // one command at a time

	mu      sync.Mutex
	pending bool        // a command waits for its final result code
	call    bool        // the command is ATD or ATA
	expect  string      // the response prefix of the command, for example "+CPIN:"
	resp    chan string // the lines of the current command
	prompt  chan struct{}
	err     error
}

// New starts the reader of a port. Close the port to stop it.
//
//   - rw: the serial line of the modem.
func New(rw io.ReadWriteCloser) *Port {
	p := &Port{
		rw:     rw,
		urcs:   make(chan string, 64),
		done:   make(chan struct{}),
		resp:   make(chan string, 256),
		prompt: make(chan struct{}, 1),
	}
	go p.read()
	return p
}

// URCs gives the unsolicited result codes, one line each. A URC with a
// quoted text over more than one line comes as one string with "\n".
// When the channel is full, the reader drops new URCs.
func (p *Port) URCs() <-chan string { return p.urcs }

// Done is closed when the reader stops.
func (p *Port) Done() <-chan struct{} { return p.done }

// Err returns why the reader stopped.
func (p *Port) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Close closes the serial line. The reader stops.
func (p *Port) Close() error { return p.rw.Close() }

// Cmd sends a command and returns its response lines without the
// final result code. A failure result gives an *Error.
//
//   - cmd: the command, for example "AT+CSQ". Cmd adds the carriage return.
//   - timeout: the time for the final result code; 0 is Timeout.
func (p *Port) Cmd(ctx context.Context, cmd string, timeout time.Duration) ([]string, error) {
	return p.run(ctx, cmd, "", timeout)
}

// CmdPrompt sends a command that asks for data after the prompt "> ",
// for example AT+CMGS. It sends data and Ctrl-Z after the prompt.
//
//   - cmd: the command.
//   - data: the text after the prompt.
//   - timeout: the time for the final result code; 0 is Timeout.
func (p *Port) CmdPrompt(ctx context.Context, cmd, data string, timeout time.Duration) ([]string, error) {
	return p.run(ctx, cmd, data+"\x1a", timeout)
}

// run sends one command and collects its response.
func (p *Port) run(ctx context.Context, cmd, data string, timeout time.Duration) ([]string, error) {
	if timeout == 0 {
		timeout = Timeout
	}
	p.cmd.Lock()
	defer p.cmd.Unlock()
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return nil, ErrClosed
	}
	p.pending, p.expect = true, responsePrefix(cmd)
	up := strings.ToUpper(cmd)
	p.call = strings.HasPrefix(up, "ATD") || strings.HasPrefix(up, "ATA")
	call := p.call
	// Drop what an earlier command left, for example after a timeout.
	for len(p.resp) > 0 {
		<-p.resp
	}
	select {
	case <-p.prompt:
	default:
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.pending, p.expect, p.call = false, "", false
		p.mu.Unlock()
	}()

	t := time.NewTimer(timeout)
	defer t.Stop()
	if _, err := io.WriteString(p.rw, cmd+"\r"); err != nil {
		return nil, err
	}
	if data != "" {
		select {
		case <-p.prompt:
		case l := <-p.resp:
			if isFinal(l, false) { // the modem refused the command
				return nil, result(l)
			}
		case <-t.C:
			io.WriteString(p.rw, "\x1b") // cancel the prompt
			return nil, ErrTimeout
		case <-p.done:
			return nil, ErrClosed
		case <-ctx.Done():
			io.WriteString(p.rw, "\x1b")
			return nil, ctx.Err()
		}
		if _, err := io.WriteString(p.rw, data); err != nil {
			return nil, err
		}
	}
	var lines []string
	for {
		select {
		case l := <-p.resp:
			if isFinal(l, call) {
				return lines, result(l)
			}
			if l != cmd { // the echo, if the modem still echoes
				lines = append(lines, l)
			}
		case <-t.C:
			return lines, ErrTimeout
		case <-p.done:
			return lines, ErrClosed
		case <-ctx.Done():
			return lines, ctx.Err()
		}
	}
}

// result returns the error of a final result code, or nil for OK and
// CONNECT.
func result(final string) error {
	if final == "OK" || strings.HasPrefix(final, "CONNECT") {
		return nil
	}
	return &Error{Result: final}
}

// responsePrefix returns the prefix of the information lines of a
// command: "+CPIN:" for "AT+CPIN?". A command with no "+" gives "".
func responsePrefix(cmd string) string {
	c, ok := strings.CutPrefix(strings.ToUpper(cmd), "AT")
	if !ok || c == "" || (c[0] != '+' && c[0] != '^') {
		return ""
	}
	end := strings.IndexAny(c, "=?")
	if end < 0 {
		end = len(c)
	}
	return c[:end] + ":"
}

// isFinal tells if a line is a final result code.
//
//   - call: the command is ATD or ATA, which also ends with the codes
//     of a call, for example BUSY.
func isFinal(l string, call bool) bool {
	if hasAny(l, finals) {
		return true
	}
	return call && hasAny(l, callFinals)
}

// hasAny tells if l starts with one of the prefixes.
func hasAny(l string, prefixes []string) bool {
	for _, f := range prefixes {
		if strings.HasPrefix(l, f) {
			return true
		}
	}
	return false
}

// isURC tells if a line is an unsolicited result code.
func isURC(l string) bool { return hasAny(l, urcPrefixes) }

// read reads the lines of the modem until the line fails.
func (p *Port) read() {
	br := bufio.NewReader(p.rw)
	var err error
	var cur []byte
	var join string // the first part of a quoted text over two lines
	for {
		var b byte
		if b, err = br.ReadByte(); err != nil {
			break
		}
		switch {
		case b == '\r' || b == '\n':
			if len(cur) == 0 {
				continue
			}
			l := join + string(cur)
			cur = cur[:0]
			if strings.Count(l, `"`)%2 == 1 { // the quoted text goes on
				join = l + "\n"
				continue
			}
			join = ""
			p.line(l)
		case b == '>' && len(cur) == 0 && join == "":
			// The prompt of AT+CMGS is "> " with no end of line.
			if nb, perr := br.Peek(1); perr == nil && nb[0] == ' ' {
				br.ReadByte()
				select {
				case p.prompt <- struct{}{}:
				default:
				}
				continue
			}
			cur = append(cur, b)
		default:
			cur = append(cur, b)
		}
	}
	p.mu.Lock()
	p.err = fmt.Errorf("%w: %v", ErrClosed, err)
	p.mu.Unlock()
	close(p.done)
}

// line sends a line to the current command or to URCs.
func (p *Port) line(l string) {
	p.mu.Lock()
	pending, expect, call := p.pending, p.expect, p.call
	// NO CARRIER and the like end a pending ATD or ATA. With no
	// command, they tell that a call ended.
	toCmd := pending && ((expect != "" && strings.HasPrefix(l, expect)) || isFinal(l, call) || !isURC(l))
	if toCmd && isFinal(l, call) {
		// The lines after the final result code are URCs, for example
		// the +CUSD after the OK of AT+CUSD.
		p.pending = false
	}
	p.mu.Unlock()
	if toCmd {
		select {
		case p.resp <- l:
		default: // a broken modem that does not stop: drop
		}
		return
	}
	select {
	case p.urcs <- l:
	default:
	}
}

// Field splits the parameters of an information line: `+CLIP:
// "+15551234",145` gives ["+15551234", "145"]. It removes the quotes
// and keeps commas within quotes.
func Field(line string) []string {
	_, params, _ := strings.Cut(line, ":")
	params = strings.TrimSpace(params)
	var out []string
	var cur strings.Builder
	quoted := false
	for i := 0; i < len(params); i++ {
		switch c := params[i]; {
		case c == '"':
			quoted = !quoted
		case c == ',' && !quoted:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	return append(out, cur.String())
}
