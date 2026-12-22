package sip

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	_ "github.com/D-Modem/pbx/modules/echo"
	"github.com/D-Modem/pbx/rtp"
	"github.com/D-Modem/pbx/sdp"
)

// testHost gives a fixed configuration to the module.
type testHost struct{ cfg Config }

func (h testHost) Logger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h testHost) Decode(v any) error   { *v.(*Config) = h.cfg; return nil }

// startPBX loads channel.sip on a free loopback port with a dialplan
// where 600 is a data-mode echo.
func startPBX(t *testing.T, cfg Config) *Channel {
	t.Helper()
	cfg.Addr = "127.0.0.1:0"
	m, err := module.Load("channel.sip", testHost{cfg})
	if err != nil {
		t.Fatal(err)
	}
	ch := m.(*Channel)
	dp, err := core.NewDialplan(map[string]core.Target{"600": {App: "app.echo", Args: []string{"data"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ch.Receive(ctx, dp) }()
	t.Cleanup(func() {
		cancel()
		<-done
		ch.Close()
		dp.Close()
	})
	return ch
}

// phone is a test SIP user agent, like an ATA line.
type phone struct {
	cli     *sipgo.Client
	dialogs *sipgo.DialogClientCache
	user    string
}

// newPhone starts a user agent on a free loopback port.
func newPhone(t *testing.T, user string) *phone {
	t.Helper()
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("test-phone"))
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := sipgo.NewServer(ua)
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	go srv.ServeUDP(conn)
	cli, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"), sipgo.WithClientPort(port))
	if err != nil {
		t.Fatal(err)
	}
	p := &phone{cli: cli, user: user, dialogs: sipgo.NewDialogClientCache(cli, sip.ContactHeader{
		Address: sip.Uri{User: user, Host: "127.0.0.1", Port: port},
	})}
	srv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) { p.dialogs.ReadBye(req, tx) })
	t.Cleanup(func() { ua.Close(); conn.Close() })
	return p
}

// uri returns a SIP URI for a user on the PBX.
func uri(ch *Channel, user string) sip.Uri {
	a := ch.LocalAddr()
	return sip.Uri{User: user, Host: a.Addr().String(), Port: int(a.Port())}
}

// register sends REGISTER and answers the digest challenge.
func (p *phone) register(ctx context.Context, ch *Channel, password string) (*sip.Response, error) {
	req := sip.NewRequest(sip.REGISTER, uri(ch, p.user))
	req.AppendHeader(sip.NewHeader("Contact", "<sip:"+p.user+"@127.0.0.1>"))
	req.AppendHeader(sip.NewHeader("Expires", "300"))
	res, err := p.cli.Do(ctx, req)
	if err != nil || res.StatusCode != 401 {
		return res, err
	}
	return p.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: p.user, Password: password})
}

func TestRegister(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res, err := newPhone(t, "201").register(ctx, ch, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("REGISTER: %d %s, want 200", res.StatusCode, res.Reason)
	}
	if b, ok := ch.Registered("201"); !ok || b.Contact == "" {
		t.Fatalf("no binding for 201: %+v", b)
	}
}

func TestBanAfterFailures(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}, BanFailures: 3})
	p := newPhone(t, "201")
	for i := range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		res, err := p.register(ctx, ch, "wrong")
		cancel()
		if err != nil || res.StatusCode != 403 {
			t.Fatalf("try %d: %v %v, want 403", i, res, err)
		}
	}
	// Banned: no response at all, even with the right password.
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	if res, err := p.register(ctx, ch, "secret"); err == nil {
		t.Fatalf("banned client got %d", res.StatusCode)
	}
}

// dataCall makes a call to dest with a PCMU offer, sends frames and
// returns the echoed payloads.
func dataCall(t *testing.T, ch *Channel, p *phone, dest, password string) (*sipgo.DialogClientSession, *rtp.Session, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	media0, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { media0.Close() })
	offer := &sdp.Session{
		Origin: "test", ID: 1, Addr: media0.LocalAddr(), SendRecv: "sendrecv",
		Codecs: []sdp.Codec{sdp.PCMU, sdp.TelephoneEvent}, Ptime: 20 * time.Millisecond,
	}
	dlg, err := p.dialogs.Invite(ctx, uri(ch, dest), offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{Username: p.user, Password: password}); err != nil {
		return dlg, nil, err
	}
	if err := dlg.Ack(ctx); err != nil {
		t.Fatal(err)
	}
	answer, err := sdp.Parse(dlg.InviteResponse.Body())
	if err != nil {
		t.Fatal(err)
	}
	if answer.Codecs[0].Name != "PCMU" {
		t.Fatalf("answer codec %s, want PCMU", answer.Codecs[0].Name)
	}
	media0.SetRemote(answer.Addr)
	return dlg, media0, nil
}

func TestCallEchoBitExact(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	p := newPhone(t, "201")
	dlg, m, err := dataCall(t, ch, p, "600", "secret")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for i := range 100 {
		f := media.NewFrame(media.G711u20, 160)
		for j := range f.Payload {
			f.Payload[j] = byte(i*7 + j)
		}
		f.Seq, f.Timestamp = uint16(i), uint32(i*160)
		if err := m.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := m.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for j, v := range got.Payload {
			if v != byte(i*7+j) {
				t.Fatalf("frame %d byte %d = %#x, want %#x", i, j, v, byte(i*7+j))
			}
		}
		got.Release()
	}
	if r := m.Report(); r.Lost != 0 || r.Received != 100 {
		t.Fatalf("echo stream: %+v", r)
	}
	if err := dlg.Bye(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCallWrongPassword(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	_, _, err := dataCall(t, ch, newPhone(t, "201"), "600", "wrong")
	var resErr *sipgo.ErrDialogResponse
	if !errors.As(err, &resErr) || resErr.Res.StatusCode != 403 {
		t.Fatalf("err %v, want a 403 response", err)
	}
}

func TestCallTrustedNoRoute(t *testing.T) {
	ch := startPBX(t, Config{Trusted: []string{"127.0.0.0/8"}})
	_, _, err := dataCall(t, ch, newPhone(t, "trunk"), "999", "")
	var resErr *sipgo.ErrDialogResponse
	if !errors.As(err, &resErr) || resErr.Res.StatusCode != 404 {
		t.Fatalf("err %v, want a 404 response", err)
	}
}
