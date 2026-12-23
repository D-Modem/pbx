// Package ppp is a PPP server for dial-up IP over a modem link (RFC
// 1661). It has the asynchronous HDLC-like framing (RFC 1662), LCP,
// PAP and CHAP-MD5 authentication (RFC 1334, RFC 1994) and IPCP (RFC
// 1332). The same code also operates as a client, which the tests use.
package ppp

import (
	"bufio"
	"errors"
	"io"
	"sync"
	"sync/atomic"
)

// The bytes of the framing.
const (
	flagByte   = 0x7e // starts and ends a frame
	escapeByte = 0x7d // the next byte is XOR 0x20
	escapeXOR  = 0x20
)

// fcsTable is the table of the 16-bit frame check sequence (RFC 1662
// appendix C.2).
var fcsTable = func() (t [256]uint16) {
	for b := range 256 {
		v := uint16(b)
		for range 8 {
			if v&1 != 0 {
				v = v>>1 ^ 0x8408
			} else {
				v >>= 1
			}
		}
		t[b] = v
	}
	return t
}()

// The FCS values of RFC 1662.
const (
	fcsInit uint16 = 0xffff
	fcsGood uint16 = 0xf0b8 // the FCS of a frame with its FCS bytes
)

// fcs16 adds b to the frame check sequence f.
func fcs16(f uint16, b []byte) uint16 {
	for _, c := range b {
		f = f>>8 ^ fcsTable[byte(f)^c]
	}
	return f
}

// MaxFrame is the largest frame that a Reader accepts, after the
// escape bytes are removed: the default MRU of 1500, the address,
// control and protocol bytes, the FCS and some margin.
const MaxFrame = 1600

// ErrFrameTooLong tells that a frame was longer than MaxFrame. The
// Reader drops the frame and continues.
var ErrFrameTooLong = errors.New("ppp: frame too long")

// Reader reads frames from a byte stream.
type Reader struct {
	r   *bufio.Reader
	buf []byte

	// BadFCS counts the frames that had an incorrect FCS. The reader
	// drops these frames.
	BadFCS atomic.Uint64
}

// NewReader makes a frame reader.
//
//   - r: the byte stream, for example the data of a modem call.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, 4096), buf: make([]byte, 0, MaxFrame)}
}

// ReadFrame returns the next frame without its flags, escape bytes and
// FCS. The frame is valid until the next call. A frame with an
// incorrect FCS, an empty frame or a frame that is too long is
// dropped.
func (r *Reader) ReadFrame() ([]byte, error) {
	r.buf = r.buf[:0]
	escaped, tooLong := false, false
	for {
		c, err := r.r.ReadByte()
		if err != nil {
			return nil, err
		}
		switch {
		case c == flagByte:
			if tooLong {
				r.buf, tooLong, escaped = r.buf[:0], false, false
				continue
			}
			if len(r.buf) < 4 { // an empty frame between two flags, or noise
				r.buf, escaped = r.buf[:0], false
				continue
			}
			if fcs16(fcsInit, r.buf) != fcsGood {
				r.BadFCS.Add(1)
				r.buf, escaped = r.buf[:0], false
				continue
			}
			return r.buf[:len(r.buf)-2], nil
		case c == escapeByte:
			escaped = true
		default:
			if escaped {
				c ^= escapeXOR
				escaped = false
			}
			if len(r.buf) == MaxFrame {
				tooLong = true
				continue
			}
			r.buf = append(r.buf, c)
		}
	}
}

// Writer writes frames to a byte stream. It is safe for concurrent
// use.
type Writer struct {
	mu   sync.Mutex
	w    io.Writer
	buf  []byte
	accm atomic.Uint32 // the control characters to escape; bit n is the byte n
}

// NewWriter makes a frame writer. It escapes all control characters
// until SetACCM changes the map, as RFC 1662 tells.
//
//   - w: the byte stream.
func NewWriter(w io.Writer) *Writer {
	fw := &Writer{w: w, buf: make([]byte, 0, 2*MaxFrame+4)}
	fw.accm.Store(0xffffffff)
	return fw
}

// SetACCM sets the async control character map that the peer asked
// for in LCP.
//
//   - m: bit n set escapes the byte n (0 to 31).
func (w *Writer) SetACCM(m uint32) { w.accm.Store(m) }

// WriteFrame writes one frame: a flag, the escaped bytes of p and the
// FCS, and a flag.
//
//   - p: the address, control, protocol and information fields.
func (w *Writer) WriteFrame(p []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	accm := w.accm.Load()
	b := append(w.buf[:0], flagByte)
	b = appendEscaped(b, p, accm)
	f := ^fcs16(fcsInit, p)
	b = appendEscaped(b, []byte{byte(f), byte(f >> 8)}, accm)
	b = append(b, flagByte)
	w.buf = b
	_, err := w.w.Write(b)
	return err
}

// appendEscaped appends p to b with the escape bytes.
func appendEscaped(b, p []byte, accm uint32) []byte {
	for _, c := range p {
		if c == flagByte || c == escapeByte || (c < 0x20 && accm&(1<<c) != 0) {
			b = append(b, escapeByte, c^escapeXOR)
		} else {
			b = append(b, c)
		}
	}
	return b
}
