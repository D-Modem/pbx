package datachannel

import (
	"context"
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/sctp"
)

// readAll reads text from t until it has want, or fails after 10 s.
func readAll(t *testing.T, x *Text, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var got strings.Builder
	for got.String() != want {
		s, err := x.ReadText(ctx)
		if err != nil {
			t.Fatalf("got %q, want %q: %v", got.String(), want, err)
		}
		got.WriteString(s)
	}
}

// TestNegotiated connects two text endpoints on the negotiated stream,
// as two clients of WebRTC do. Text written before the channel is open
// waits for it.
func TestNegotiated(t *testing.T) {
	ca, cb := net.Pipe()
	a, b := Open(ca), Open(cb)
	defer a.Close()
	defer b.Close()
	a.WriteText(context.Background(), "early ")
	a.WriteText(context.Background(), "héllo\u2028")
	readAll(t, b, "early héllo\u2028")
	b.WriteText(context.Background(), "hi\b")
	readAll(t, a, "hi\b")
}

// openMsg returns a DATA_CHANNEL_OPEN message (RFC 8832 section 5.1).
func openMsg(label, proto string) []byte {
	b := []byte{dcepOpen, 0, 0, 0, 0, 0, 0, 0}
	b = binary.BigEndian.AppendUint16(b, uint16(len(label)))
	b = binary.BigEndian.AppendUint16(b, uint16(len(proto)))
	return append(append(b, label...), proto...)
}

// TestDCEP opens the text channel with the establishment protocol, as
// a browser does for a channel that is not negotiated.
func TestDCEP(t *testing.T) {
	ca, cb := net.Pipe()
	x := Open(ca)
	defer x.Close()
	assoc, err := sctp.Client(sctp.Config{NetConn: cb, LoggerFactory: logging.NewDefaultLoggerFactory()})
	if err != nil {
		t.Fatal(err)
	}
	defer assoc.Close()
	// A channel that is not text: D-PBX answers, and drops its data.
	other, _ := assoc.OpenStream(1, ppidDCEP)
	other.WriteSCTP(openMsg("chat", "chat"), ppidDCEP)
	s, err := assoc.OpenStream(3, ppidDCEP)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteSCTP(openMsg("rtt", Subprotocol), ppidDCEP); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	if n, ppid, err := s.ReadSCTP(buf); err != nil || ppid != ppidDCEP || n != 1 || buf[0] != dcepAck {
		t.Fatalf("ack: % x %v %v", buf[:n], ppid, err)
	}
	other.WriteSCTP([]byte("not text"), ppidString)
	s.WriteSCTP([]byte("typed"), ppidString)
	readAll(t, x, "typed")
	x.WriteText(context.Background(), "back")
	// The reply goes on the text channel that the far end opened.
	for {
		n, ppid, err := s.ReadSCTP(buf)
		if err != nil {
			t.Fatal(err)
		}
		if ppid == ppidString {
			if string(buf[:n]) != "back" {
				t.Fatalf("reply %q", buf[:n])
			}
			break
		}
	}
}

// TestClose checks that a closed endpoint refuses text and stops a
// reader.
func TestClose(t *testing.T) {
	ca, _ := net.Pipe()
	x := Open(ca)
	x.Close()
	x.Close()
	if err := x.WriteText(context.Background(), "x"); err != ErrClosed {
		t.Errorf("write: %v", err)
	}
	if _, err := x.ReadText(context.Background()); err != ErrClosed {
		t.Errorf("read: %v", err)
	}
}

// TestParseOpen checks a short message.
func TestParseOpen(t *testing.T) {
	if _, _, ok := parseOpen([]byte{dcepOpen, 0}); ok {
		t.Error("short message")
	}
	if l, p, ok := parseOpen(openMsg("a", "t140")); !ok || l != "a" || p != "t140" {
		t.Errorf("%q %q %v", l, p, ok)
	}
}
