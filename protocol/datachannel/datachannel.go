// Package datachannel sends and receives real-time text on a WebRTC
// data channel (RFC 8865). The data channels are SCTP streams (RFC
// 8831) in the DTLS connection of the call. The SCTP protocol comes
// from the pion/sctp library.
//
// The text channel is the channel with the subprotocol "t140". A
// browser can open it in two ways:
//
//   - Negotiated: both sides know the stream ID before the call. The
//     page of D-PBX uses stream 0 (TextStream).
//   - With the establishment protocol (DCEP, RFC 8832): the browser
//     sends DATA_CHANNEL_OPEN, and D-PBX answers DATA_CHANNEL_ACK.
//
// Each message is UTF-8 T.140 text, with no redundancy: SCTP is
// reliable.
package datachannel

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"sync"

	"github.com/pion/logging"
	"github.com/pion/sctp"

	"github.com/D-Modem/pbx/media"
)

// The values of RFC 8831 and RFC 8832.
const (
	// TextStream is the stream ID of the negotiated text channel.
	TextStream = 0
	// Subprotocol is the subprotocol of a T.140 channel (RFC 8865).
	Subprotocol = "t140"

	ppidDCEP        = sctp.PayloadTypeWebRTCDCEP        // 50
	ppidString      = sctp.PayloadTypeWebRTCString      // 51
	ppidBinary      = sctp.PayloadTypeWebRTCBinary      // 53
	ppidStringEmpty = sctp.PayloadTypeWebRTCStringEmpty // 56
	ppidBinaryEmpty = sctp.PayloadTypeWebRTCBinaryEmpty // 57

	dcepOpen = 0x03 // DATA_CHANNEL_OPEN
	dcepAck  = 0x02 // DATA_CHANNEL_ACK

	// maxMessage is the largest message that the text channel reads.
	maxMessage = 1 << 16
	// inQueue is the number of messages that wait for ReadText.
	inQueue = 64
)

// ErrClosed tells that the text channel is closed.
var ErrClosed = errors.New("datachannel: closed")

// Text is a real-time text endpoint (media.TextEndpoint) on a data
// channel.
type Text struct {
	conn net.Conn
	in   chan string
	done chan struct{}
	once sync.Once

	mu      sync.Mutex
	assoc   *sctp.Association
	out     *sctp.Stream // the text channel; nil until it is known
	pending []string     // the text to send when the channel is known
}

// Open starts the SCTP association on the application data of a DTLS
// connection, and returns the text endpoint at once. The association
// and the channel start in the background. Text that WriteText gets
// before the channel is open waits for it.
//
//   - conn: the application data of the DTLS connection.
func Open(conn net.Conn) *Text {
	t := &Text{conn: conn, in: make(chan string, inQueue), done: make(chan struct{})}
	go t.run()
	return t
}

// run makes the association, opens the negotiated text channel, and
// takes the channels that the far end opens.
func (t *Text) run() {
	// WebRTC uses the SCTP client on the two sides: the INIT messages
	// cross, and SCTP makes one association (RFC 9260 section 5.2.1).
	a, err := sctp.Client(sctp.Config{NetConn: t.conn, LoggerFactory: logging.NewDefaultLoggerFactory(), MaxReceiveBufferSize: 1 << 20})
	if err != nil {
		t.Close()
		return
	}
	t.mu.Lock()
	t.assoc = a
	closed := t.isClosed()
	t.mu.Unlock()
	if closed {
		a.Close()
		return
	}
	s, err := a.OpenStream(TextStream, ppidString)
	if err == nil {
		t.setOut(s)
		go t.read(s, true)
	}
	for {
		s, err := a.AcceptStream()
		if err != nil {
			return
		}
		// The far end can send on the negotiated stream before
		// OpenStream: the stream then also comes here. It has a reader.
		if s.StreamIdentifier() == TextStream {
			continue
		}
		go t.read(s, false)
	}
}

// isClosed tells if Close ran.
func (t *Text) isClosed() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

// setOut makes a stream the text channel, and sends the text that
// waits.
func (t *Text) setOut(s *sctp.Stream) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.out = s
	for _, p := range t.pending {
		s.WriteSCTP([]byte(p), ppidString)
	}
	t.pending = nil
}

// read reads the messages of one stream until it closes. A DCEP open
// with the subprotocol "t140" makes the stream the text channel.
//
//   - text: the stream is the text channel from the start.
func (t *Text) read(s *sctp.Stream, text bool) {
	buf := make([]byte, maxMessage)
	for {
		n, ppid, err := s.ReadSCTP(buf)
		if err != nil {
			return
		}
		switch ppid {
		case ppidDCEP:
			if label, proto, ok := parseOpen(buf[:n]); ok {
				s.WriteSCTP([]byte{dcepAck}, ppidDCEP)
				if proto == Subprotocol || (proto == "" && label == Subprotocol) {
					text = true
					t.setOut(s)
				}
			}
		case ppidString, ppidBinary:
			if text {
				select {
				case t.in <- strings.ToValidUTF8(string(buf[:n]), string(media.TextLost)):
				case <-t.done:
					return
				}
			}
		case ppidStringEmpty, ppidBinaryEmpty:
		}
	}
}

// parseOpen reads a DATA_CHANNEL_OPEN message (RFC 8832 section 5.1).
// ok is false for another message.
func parseOpen(b []byte) (label, proto string, ok bool) {
	if len(b) < 12 || b[0] != dcepOpen {
		return "", "", false
	}
	ll, pl := int(binary.BigEndian.Uint16(b[8:])), int(binary.BigEndian.Uint16(b[10:]))
	if len(b) < 12+ll+pl {
		return "", "", false
	}
	return string(b[12 : 12+ll]), string(b[12+ll : 12+ll+pl]), true
}

// ReadText returns the next text of the far end.
func (t *Text) ReadText(ctx context.Context) (string, error) {
	select {
	case s := <-t.in:
		return s, nil
	case <-t.done:
		return "", ErrClosed
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// WriteText sends text to the far end, or keeps it until the channel
// is open.
func (t *Text) WriteText(_ context.Context, text string) error {
	if text == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.isClosed() {
		return ErrClosed
	}
	if t.out == nil {
		t.pending = append(t.pending, text)
		return nil
	}
	_, err := t.out.WriteSCTP([]byte(text), ppidString)
	return err
}

// Close stops the association and the conn.
func (t *Text) Close() {
	t.once.Do(func() {
		close(t.done)
		t.mu.Lock()
		a := t.assoc
		t.mu.Unlock()
		if a != nil {
			a.Close()
		}
		t.conn.Close()
	})
}
