package modem

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"math/bits"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/dmodem-go/async"
	"github.com/D-Modem/dmodem-go/g711"
	"github.com/D-Modem/dmodem-go/pump"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module/moduletest"
)

// discard is a logger that writes nothing.
var discard = slog.New(slog.DiscardHandler)

// evenParity sets bit 7 of each character for even parity, as a
// Minitel sends.
func evenParity(s string) []byte {
	b := []byte(s)
	for i, c := range b {
		if bits.OnesCount8(c)%2 == 1 {
			b[i] = c | 0x80
		}
	}
	return b
}

// minitel calls app.modem as a Minitel: V.23 caller (75 bit/s up,
// 1200 bit/s down) with 7E1 characters. It sends up when the modems
// connect, and returns what comes down when it has want.
func minitel(t *testing.T, a *App, args []string, up string, want []byte) {
	t.Helper()
	call := moduletest.NewMediaCall()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	go a.Run(ctx, call, args)

	var tx async.Tx
	var got []byte
	rx := async.Rx{Deliver: func(b byte) { got = append(got, b) }}
	p, err := pump.New(pump.Config{ID: pump.V23, Caller: true, Source: &tx, Sink: &rx})
	if err != nil {
		t.Fatal(err)
	}
	in, out := make([]int16, 160), make([]int16, 160)
	connected := -1
	// The loop ends when the page came down, and 3 s after the
	// characters went up (75 bit/s: 0.13 s each).
	for f := 0; f < 1500 && (!bytes.Contains(got, want) || connected < 0 || f < connected+200); f++ {
		if p.Process(in, out) == pump.Connect && connected < 0 {
			connected = f
		}
		if connected >= 0 && f == connected+50 {
			tx.Write(evenParity(up))
		}
		fr := media.NewFrame(media.G711u20, 160)
		g711.Encode(g711.ULaw, fr.Payload, out)
		if err := call.M.In.WriteFrame(ctx, fr); err != nil {
			t.Fatal(err)
		}
		back, err := call.M.Out.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		g711.Decode(g711.ULaw, in, back.Payload)
		back.Release()
	}
	if !bytes.Contains(got, want) {
		t.Fatalf("connected at frame %d; the Minitel got %q, want %q", connected, got, want)
	}
}

// TestVideotexTCP connects a Minitel to a TCP videotex server. The
// server gets 7-bit characters, and its page comes down with even
// parity.
func TestVideotexTCP(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	server := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.Write([]byte("\x0cBIENVENUE 3615"))
		buf := make([]byte, 512)
		n, _ := io.ReadAtLeast(c, buf, 1)
		// The header of the call comes first, then the characters.
		got := string(buf[:n])
		for !strings.HasSuffix(got, "ULLA") {
			m, err := c.Read(buf)
			if err != nil {
				break
			}
			got += string(buf[:m])
		}
		server <- got
		time.Sleep(time.Second)
	}()
	minitel(t, &App{log: discard}, []string{"tcp=" + l.Addr().String(), "modulation=V23", "parity=even", "header=yes", "dialed=3615"}, "ULLA", evenParity("\x0cBIENVENUE 3615"))
	select {
	case got := <-server:
		head, body, _ := strings.Cut(got, "\n\n")
		if body != "ULLA" || !strings.Contains(head, "DMODEM_RATE=1200/75\n") || !strings.Contains(head, "DMODEM_DIALED=3615\n") ||
			!strings.Contains(head, "DMODEM_CALLERID=test\n") || !strings.HasPrefix(head, "DMODEM_CHANNEL=test\nDMODEM_PROFILE=app.modem\n") {
			t.Errorf("the server got %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("the server got nothing")
	}
}

// TestExecDetails checks that the program of a call gets the details
// of the call in its environment.
func TestExecDetails(t *testing.T) {
	want := "V.23 1200/75 test 3615 NONE"
	minitel(t, &App{log: discard}, []string{
		`exec=printf '%s' "$DMODEM_MODULATION $DMODEM_RATE $DMODEM_CALLERID $DMODEM_DIALED $DMODEM_PROTOCOL"; sleep 5`,
		"modulation=V23", "parity=even", "dialed=3615",
	}, "", evenParity(want))
}

// TestVideotexWS connects a Minitel to a WebSocket videotex server that
// sends text messages.
func TestVideotexWS(t *testing.T) {
	server := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, _, err := ws.UpgradeHTTP(r, w)
		if err != nil {
			return
		}
		defer c.Close()
		wsutil.WriteServerText(c, []byte("\x0cMINITEL"))
		var got []byte
		for len(got) < 4 {
			data, op, err := wsutil.ReadClientData(c)
			if err != nil {
				return
			}
			if op != ws.OpText {
				got = append(got, '!')
			}
			got = append(got, data...)
		}
		server <- string(got)
		time.Sleep(time.Second)
	}))
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	minitel(t, &App{log: discard}, []string{"ws=" + url, "modulation=v23", "parity=EVEN"}, "GUID", evenParity("\x0cMINITEL"))
	select {
	case got := <-server:
		if got != "GUID" {
			t.Errorf("the server got %q (a ! is a binary message)", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("the server got nothing")
	}
}

// TestParity checks the parity bits of even and odd parity.
func TestParity(t *testing.T) {
	var line bytes.Buffer
	for _, tc := range []struct {
		odd  bool
		in   string
		want []byte
	}{
		{false, "AC", []byte{'A', 'C' | 0x80}}, // A has 2 ones, C has 3
		{true, "AC", []byte{'A' | 0x80, 'C'}},
	} {
		line.Reset()
		p := &parity{rw: &line, odd: tc.odd}
		p.Write([]byte(tc.in))
		if !bytes.Equal(line.Bytes(), tc.want) {
			t.Errorf("odd %v: %x, want %x", tc.odd, line.Bytes(), tc.want)
		}
		got := make([]byte, 4)
		n, _ := p.Read(got)
		if string(got[:n]) != tc.in {
			t.Errorf("odd %v: read %q", tc.odd, got[:n])
		}
	}
	a := &App{cfg: Config{TCP: "x:1"}}
	if cfg, _, err := (&App{}).settings([]string{"unix=/run/x.sock", "header=yes", "dialed=5551000", "sandbox=login"}); err != nil || cfg.Sandbox != "login" || !cfg.Header || cfg.Unix != "/run/x.sock" || cfg.Dialed != "5551000" {
		t.Errorf("unix settings: %+v %v", cfg, err)
	}
	for _, bad := range [][]string{{"parity=mark"}, {"ws=http://x/"}, {"header=maybe"}, {"sandbox=media"}} {
		if _, _, err := a.settings(bad); err == nil {
			t.Errorf("%v passed", bad)
		}
	}
}
