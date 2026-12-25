// Package siptrace keeps the SIP messages of the last calls, for the
// call ladder of the web GUI and for packet captures. It gets the
// bytes of each message from the transport layer of sipgo
// (sip.SIPDebugTracer), splits the TCP and TLS streams into messages,
// and keeps the messages of each Call-ID. The oldest Call-IDs go when
// the recorder is full.
package siptrace

import (
	"bytes"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/protocol/pcap"
)

// Message is one SIP message that D-PBX sent or received.
type Message struct {
	Time      time.Time
	Out       bool   // D-PBX sent the message
	Transport string // "UDP", "TCP" (also TLS) or "WS"
	Local     netip.AddrPort
	Remote    netip.AddrPort
	CallID    string
	First     string // the first line, for example "INVITE sip:200@pbx SIP/2.0" or "SIP/2.0 200 OK"
	Method    string // the method of the CSeq, for example "INVITE"
	Status    int    // the status code of a response; 0 for a request
	From, To  string // the user parts of From and To
	Raw       []byte
}

// Label returns the short text of the message for a ladder, for
// example "INVITE" or "180 Ringing".
func (m Message) Label() string {
	if m.Status == 0 {
		method, _, _ := strings.Cut(m.First, " ")
		return method
	}
	_, rest, _ := strings.Cut(m.First, " ")
	return rest
}

// Dialog is the summary of the messages of one Call-ID.
type Dialog struct {
	CallID   string
	Start    time.Time // the first message
	Last     time.Time // the last message
	Method   string    // the method of the first request, for example "INVITE" or "REGISTER"
	From, To string    // from the first request
	Status   int       // the last final status of a response to Method; 0 if none
	Remote   netip.AddrPort
	Messages int
}

// entry is the messages of one Call-ID.
type entry struct {
	dlg   Dialog
	msgs  []Message
	bytes int
}

// Recorder keeps the messages of the last Call-IDs. It is safe for
// concurrent use. Its methods SIPTraceRead and SIPTraceWrite make it a
// sip.SIPTracer.
type Recorder struct {
	maxCalls, maxBytes, maxMsgs int

	mu      sync.Mutex
	calls   map[string]*entry
	order   []string // the Call-IDs, the oldest first
	bytes   int
	streams map[streamKey][]byte // the bytes of the TCP streams that are not a whole message yet
	taps    map[int]func(Message)
	nextTap int
	now     func() time.Time
}

// streamKey names one direction of one TCP connection.
type streamKey struct {
	out           bool
	local, remote string
}

// Limits of a recorder.
const (
	DefaultCalls = 500      // the Call-IDs to keep
	DefaultBytes = 16 << 20 // the bytes of all messages to keep
	maxMessages  = 400      // the messages of one Call-ID; more are not kept
	maxStream    = 64 << 10 // the bytes of a TCP stream that wait for the end of a message
)

// New makes a recorder.
//
//   - calls: the Call-IDs to keep; 0 for DefaultCalls.
//   - size: the bytes of all messages to keep; 0 for DefaultBytes.
func New(calls, size int) *Recorder {
	if calls <= 0 {
		calls = DefaultCalls
	}
	if size <= 0 {
		size = DefaultBytes
	}
	return &Recorder{maxCalls: calls, maxBytes: size, maxMsgs: maxMessages, calls: map[string]*entry{},
		streams: map[streamKey][]byte{}, taps: map[int]func(Message){}, now: time.Now}
}

// SIPTraceRead gets the bytes that a transport received.
func (r *Recorder) SIPTraceRead(transport, laddr, raddr string, b []byte) {
	r.trace(false, transport, laddr, raddr, b)
}

// SIPTraceWrite gets the bytes that a transport sent.
func (r *Recorder) SIPTraceWrite(transport, laddr, raddr string, b []byte) {
	r.trace(true, transport, laddr, raddr, b)
}

// Tap adds a function that gets each new message, for a capture. It
// returns the function that removes it. The function runs in the
// goroutine of the transport: it must be fast.
func (r *Recorder) Tap(f func(Message)) (remove func()) {
	r.mu.Lock()
	id := r.nextTap
	r.nextTap++
	r.taps[id] = f
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.taps, id)
		r.mu.Unlock()
	}
}

// trace splits the bytes into messages and keeps them.
func (r *Recorder) trace(out bool, transport, laddr, raddr string, b []byte) {
	now := r.now()
	var msgs [][]byte
	if transport == "TCP" {
		msgs = r.split(streamKey{out, laddr, raddr}, b)
	} else if m := bytes.TrimLeft(b, "\r\n"); len(m) > 0 {
		msgs = [][]byte{slices.Clone(m)}
	}
	if len(msgs) == 0 {
		return
	}
	local, _ := netip.ParseAddrPort(laddr)
	remote, _ := netip.ParseAddrPort(raddr)
	for _, raw := range msgs {
		m, ok := parse(raw)
		if !ok {
			continue
		}
		m.Time, m.Out, m.Transport, m.Local, m.Remote = now, out, transport, local, remote
		r.keep(m)
	}
}

// split adds bytes to a TCP stream and returns the whole messages.
func (r *Recorder) split(k streamKey, b []byte) [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	buf := append(r.streams[k], b...)
	var out [][]byte
	for {
		buf = bytes.TrimLeft(buf, "\r\n") // keep-alives
		n := messageLen(buf)
		if n <= 0 {
			break
		}
		out = append(out, slices.Clone(buf[:n]))
		buf = buf[n:]
	}
	switch {
	case len(buf) == 0:
		delete(r.streams, k)
	case len(buf) > maxStream:
		delete(r.streams, k) // not SIP, or a message that is too long
	default:
		r.streams[k] = slices.Clone(buf)
	}
	return out
}

// messageLen returns the length of the first whole message of a
// stream: the header, the empty line and Content-Length bytes. It
// returns 0 if the message is not complete yet.
func messageLen(b []byte) int {
	end := bytes.Index(b, []byte("\r\n\r\n"))
	if end < 0 {
		return 0
	}
	n := end + 4
	cl, _ := strconv.Atoi(header(b[:end], "content-length", "l"))
	if len(b) < n+cl {
		return 0
	}
	return n + cl
}

// header returns the value of the first header with a name or a
// compact name, in any case.
func header(head []byte, name, compact string) string {
	for line := range bytes.Lines(head) {
		k, v, ok := bytes.Cut(line, []byte(":"))
		if !ok {
			continue
		}
		k = bytes.TrimSpace(k)
		if bytes.EqualFold(k, []byte(name)) || (compact != "" && bytes.EqualFold(k, []byte(compact))) {
			return string(bytes.TrimSpace(v))
		}
	}
	return ""
}

// parse reads the fields of a message. It returns false for bytes that
// are not a SIP message.
func parse(raw []byte) (Message, bool) {
	head := raw
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		head = raw[:i]
	}
	first, _, _ := bytes.Cut(head, []byte("\r\n"))
	m := Message{First: string(first), Raw: raw}
	switch {
	case bytes.HasPrefix(first, []byte("SIP/2.0 ")):
		code, _, _ := strings.Cut(m.First[8:], " ")
		m.Status, _ = strconv.Atoi(code)
	case bytes.HasSuffix(first, []byte(" SIP/2.0")):
	default:
		return m, false
	}
	m.CallID = header(head, "call-id", "i")
	if m.CallID == "" {
		return m, false
	}
	if f := strings.Fields(header(head, "cseq", "")); len(f) == 2 {
		m.Method = f[1]
	}
	m.From, m.To = user(header(head, "from", "f")), user(header(head, "to", "t"))
	return m, true
}

// user returns the user part of the URI of a From or To header.
func user(v string) string {
	i := strings.Index(v, "sip:")
	if j := strings.Index(v, "sips:"); j >= 0 && (i < 0 || j < i) {
		i = j + 1
	}
	if i < 0 {
		return ""
	}
	v = v[i+4:]
	at := strings.IndexByte(v, '@')
	if at < 0 {
		return ""
	}
	return v[:at]
}

// keep adds a message to its Call-ID, removes the oldest Call-IDs if
// the recorder is full, and gives the message to the taps.
func (r *Recorder) keep(m Message) {
	r.mu.Lock()
	e := r.calls[m.CallID]
	if e == nil {
		e = &entry{dlg: Dialog{CallID: m.CallID, Start: m.Time, Remote: m.Remote}}
		r.calls[m.CallID] = e
		r.order = append(r.order, m.CallID)
	}
	d := &e.dlg
	d.Last = m.Time
	d.Messages++
	if m.Status == 0 && d.Method == "" {
		d.Method, d.From, d.To = m.Method, m.From, m.To
	}
	if m.Status >= 200 && m.Method == d.Method {
		d.Status = m.Status
	}
	if len(e.msgs) < r.maxMsgs {
		e.msgs = append(e.msgs, m)
		e.bytes += len(m.Raw)
		r.bytes += len(m.Raw)
	}
	for len(r.order) > 1 && (len(r.order) > r.maxCalls || r.bytes > r.maxBytes) {
		old := r.order[0]
		r.order = r.order[1:]
		r.bytes -= r.calls[old].bytes
		delete(r.calls, old)
	}
	var taps []func(Message)
	for _, f := range r.taps {
		taps = append(taps, f)
	}
	r.mu.Unlock()
	for _, f := range taps {
		f(m)
	}
}

// Dialogs returns the last Call-IDs, the newest first.
//
//   - match: keeps a dialog; nil keeps all.
//   - n: the most dialogs to return; 0 for all.
func (r *Recorder) Dialogs(match func(Dialog) bool, n int) []Dialog {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Dialog
	for i := len(r.order) - 1; i >= 0 && (n <= 0 || len(out) < n); i-- {
		d := r.calls[r.order[i]].dlg
		if match == nil || match(d) {
			out = append(out, d)
		}
	}
	return out
}

// Messages returns the messages of Call-IDs in the order of time.
func (r *Recorder) Messages(callIDs ...string) []Message {
	r.mu.Lock()
	var out []Message
	for _, id := range callIDs {
		if e := r.calls[id]; e != nil {
			out = append(out, e.msgs...)
		}
	}
	r.mu.Unlock()
	slices.SortStableFunc(out, func(a, b Message) int { return a.Time.Compare(b.Time) })
	return out
}

// Ladder is the layout of a call ladder: one column for each address
// and one for D-PBX, and one arrow for each message.
type Ladder struct {
	Columns []string // the addresses and "D-PBX"
	Arrows  []Arrow
}

// Arrow is one message on a ladder.
type Arrow struct {
	From, To int           // the columns
	Label    string        // for example "INVITE" or "200 OK"
	At       time.Duration // the time after the first message
	Status   int           // the status code of a response; 0 for a request
}

// PBX is the name of the column of D-PBX.
const PBX = "D-PBX"

// MakeLadder returns the ladder of messages. The addresses that sent
// to D-PBX first are on the left of D-PBX; the addresses that D-PBX
// sent to first are on the right.
func MakeLadder(msgs []Message) Ladder {
	var left, right []string
	side := map[string]bool{} // address to "on the right"
	for _, m := range msgs {
		a := m.Remote.String()
		if _, ok := side[a]; ok {
			continue
		}
		side[a] = m.Out
		if m.Out {
			right = append(right, a)
		} else {
			left = append(left, a)
		}
	}
	l := Ladder{Columns: append(append(slices.Clone(left), PBX), right...)}
	col := map[string]int{}
	for i, c := range l.Columns {
		col[c] = i
	}
	pbx := len(left)
	for _, m := range msgs {
		a := Arrow{Label: m.Label(), Status: m.Status}
		if len(msgs) > 0 {
			a.At = m.Time.Sub(msgs[0].Time)
		}
		r := col[m.Remote.String()]
		if m.Out {
			a.From, a.To = pbx, r
		} else {
			a.From, a.To = r, pbx
		}
		l.Arrows = append(l.Arrows, a)
	}
	return l
}

// WritePCAP writes messages to a capture file as UDP datagrams, also
// the messages of TCP, so that Wireshark shows them as SIP.
func WritePCAP(w *pcap.Writer, msgs []Message) error {
	for _, m := range msgs {
		if err := WriteMessage(w, m); err != nil {
			return err
		}
	}
	return nil
}

// WriteMessage writes one message to a capture file.
func WriteMessage(w *pcap.Writer, m Message) error {
	return w.WriteLocal(m.Time, m.Out, m.Local, m.Remote, m.Raw)
}
