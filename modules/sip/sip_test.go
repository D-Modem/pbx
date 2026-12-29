package sip

import (
	"context"
	"errors"
	"fmt"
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
	_ "github.com/D-Modem/pbx/modules/auth"
	_ "github.com/D-Modem/pbx/modules/dial"
	_ "github.com/D-Modem/pbx/modules/echo"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/service/guard"
)

// testHost gives a fixed configuration to the module.
type testHost struct{ cfg Config }

// Decode copies the configuration.
func (h testHost) Decode(v any) error { *v.(*Config) = h.cfg; return nil }

// testRoutes is the dialplan of the tests: 600 is a data-mode echo,
// 2XX are phones and 1NXXNXXXXXX goes out on the trunk "itsp".
var testRoutes = map[string]core.Target{
	"600":          {App: "app.echo", Args: []string{"data"}},
	"_2XX":         {App: "app.dial", Args: []string{"sip:${EXTEN}", "5"}},
	"_1NXXNXXXXXX": {App: "app.dial", Args: []string{"sip:+${EXTEN}@itsp", "5"}},
}

// testDirectory is a module.Directory for the tests.
type testDirectory map[string]module.Credentials

// Credentials returns the credentials of a user.
func (d testDirectory) Credentials(user string) (module.Credentials, bool) {
	c, ok := d[user]
	return c, ok
}

// testLogins are the keypad PINs of the tests.
var testLogins = testDirectory{"201": {PIN: "4321"}}

// startPBX loads channel.sip on a free loopback port with testRoutes.
func startPBX(t *testing.T, cfg Config) *Channel {
	t.Helper()
	return startPBXContexts(t, cfg, map[string]core.Context{core.ContextLocal: {Routes: testRoutes}})
}

// startPBXContexts is startPBX with a dialplan of named contexts.
func startPBXContexts(t *testing.T, cfg Config, contexts map[string]core.Context) *Channel {
	t.Helper()
	return startPBXChannels(t, cfg, contexts)
}

// startPBXChannels is startPBXContexts with more channels in the
// switch, for example a fake text trunk.
func startPBXChannels(t *testing.T, cfg Config, contexts map[string]core.Context, more ...module.Channel) *Channel {
	t.Helper()
	return startPBXSwitch(t, cfg, contexts, nil, more...)
}

// startPBXSwitch is startPBXChannels with a function that sets up the
// switch before the channel loads; nil for none.
func startPBXSwitch(t *testing.T, cfg Config, contexts map[string]core.Context, prep func(*core.Switch), more ...module.Channel) *Channel {
	t.Helper()
	cfg.Addr = "127.0.0.1:0"
	sw := core.NewSwitch(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if prep != nil {
		prep(sw)
	}
	m, err := module.Load("channel.sip", sw.Host("channel.sip", testHost{cfg}.Decode))
	if err != nil {
		t.Fatal(err)
	}
	ch := m.(*Channel)
	sw.AddChannel(ch)
	for _, m := range more {
		sw.AddChannel(m)
	}
	sw.SetDirectory(testLogins)
	dp, err := core.NewDialplanContexts(contexts, func(id string) module.Host { return sw.Host(id, nil) })
	if err != nil {
		t.Fatal(err)
	}
	sw.SetRouter(dp)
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
	cli       *sipgo.Client
	srv       *sipgo.Server
	dialogs   *sipgo.DialogClientCache
	user      string
	port      int
	transport string // "" or "udp", "tcp", "tls"
}

// newPhone starts a user agent on a free loopback port.
//
//   - ans: how the phone answers calls; nil does not answer.
func newPhone(t *testing.T, user string, ans *answerOpts) *phone {
	t.Helper()
	// sipgo puts the UA name in From, as a phone puts its account.
	ua, err := sipgo.NewUA(sipgo.WithUserAgent(user))
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := sipgo.NewServer(ua)
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	cli, err := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"), sipgo.WithClientPort(port))
	if err != nil {
		t.Fatal(err)
	}
	p := &phone{cli: cli, srv: srv, user: user, port: port, dialogs: sipgo.NewDialogClientCache(cli, sip.ContactHeader{
		Address: sip.Uri{User: user, Host: "127.0.0.1", Port: port},
	})}
	srv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) { p.dialogs.ReadBye(req, tx) })
	if ans != nil {
		p.answer(t, *ans)
	}
	go srv.ServeUDP(conn) // after the handlers: sipgo does not lock them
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
	req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:%s@127.0.0.1:%d>", p.user, p.port)))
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

	res, err := newPhone(t, "201", nil).register(ctx, ch, "secret")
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
	p := newPhone(t, "201", nil)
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

// TestRegisterDP752 sends the first REGISTER of a Grandstream DP752,
// which has an Authorization header for the server address as realm
// and an empty nonce. D-PBX must answer each one with a challenge, not
// 403, and must not ban the phone.
func TestRegisterDP752(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"3002": "secret"}, BanFailures: 3})
	p := newPhone(t, "3002", nil)
	a := ch.LocalAddr().Addr().String()
	req := sip.NewRequest(sip.REGISTER, uri(ch, p.user))
	req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:%s@127.0.0.1:%d>;reg-id=2", p.user, p.port)))
	req.AppendHeader(sip.NewHeader("Authorization", fmt.Sprintf(
		`Digest username="3002", realm=%q, nonce="", uri="sip:%s", response=""`, a, a)))
	req.AppendHeader(sip.NewHeader("Expires", "3600"))
	req.AppendHeader(sip.NewHeader("User-Agent", "Grandstream DP752 1.0.21.33 ec74d76f744c"))

	// More tries than BanFailures: each must get a 401 challenge.
	var res *sip.Response
	var sent *sip.Request // the last request, with the Via and CSeq that sipgo added
	for i := range 5 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var err error
		sent = req.Clone()
		res, err = p.cli.Do(ctx, sent)
		cancel()
		if err != nil || res.StatusCode != 401 {
			t.Fatalf("try %d: %v %v, want 401", i, res, err)
		}
	}
	// The phone answers the challenge and registers.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := p.cli.DoDigestAuth(ctx, sent, res, sipgo.DigestAuth{Username: p.user, Password: "secret"})
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("REGISTER after challenge: %v %v, want 200", res, err)
	}
	if _, ok := ch.Registered("3002"); !ok {
		t.Fatal("no binding for 3002")
	}
}

// dataCall makes a call to dest with a PCMU offer, sends frames and
// returns the echoed payloads.
func dataCall(t *testing.T, ch *Channel, p *phone, dest, password string) (*sipgo.DialogClientSession, *rtp.Session, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	media0, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0, EventPT: 101})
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
	p := newPhone(t, "201", nil)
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
	_, _, err := dataCall(t, ch, newPhone(t, "201", nil), "600", "wrong")
	var resErr *sipgo.ErrDialogResponse
	if !errors.As(err, &resErr) || resErr.Res.StatusCode != 403 {
		t.Fatalf("err %v, want a 403 response", err)
	}
}

func TestCallTrustedNoRoute(t *testing.T) {
	ch := startPBX(t, Config{Trusted: []string{"127.0.0.0/8"}})
	_, _, err := dataCall(t, ch, newPhone(t, "trunk", nil), "999", "")
	var resErr *sipgo.ErrDialogResponse
	if !errors.As(err, &resErr) || resErr.Res.StatusCode != 404 {
		t.Fatalf("err %v, want a 404 response", err)
	}
}

// TestCallAnonymous checks the jail context: a caller that does not
// log in reaches only the routes of the Anonymous context, and a local
// user still gets a challenge.
func TestCallAnonymous(t *testing.T) {
	ch := startPBXContexts(t, Config{Users: map[string]string{"201": "secret"}, Anonymous: "jail"}, map[string]core.Context{
		core.ContextLocal: {Routes: testRoutes},
		"jail":            {Routes: map[string]core.Target{"601": {App: "app.echo", Args: []string{"data"}}}},
	})
	stranger := newPhone(t, "stranger", nil)
	dlg, _, err := dataCall(t, ch, stranger, "601", "")
	if err != nil {
		t.Fatalf("anonymous call to the jail: %v", err)
	}
	dlg.Bye(context.Background())
	var resErr *sipgo.ErrDialogResponse
	if _, _, err := dataCall(t, ch, stranger, "600", ""); !errors.As(err, &resErr) || resErr.Res.StatusCode != 404 {
		t.Errorf("anonymous call to a local route: %v, want 404", err)
	}
	if _, _, err := dataCall(t, ch, newPhone(t, "201", nil), "601", "wrong"); !errors.As(err, &resErr) || resErr.Res.StatusCode != 403 {
		t.Errorf("local user with a wrong password: %v, want 403", err)
	}
	dlg, _, err = dataCall(t, ch, newPhone(t, "201", nil), "600", "secret")
	if err != nil {
		t.Fatalf("local user: %v", err)
	}
	dlg.Bye(context.Background())
}

// TestCallCourtesy checks a courtesy line: a caller that does not log
// in from a Premises address goes to the Courtesy context, not to the
// jail of outside callers. It also checks the origin of each source.
func TestCallCourtesy(t *testing.T) {
	ch := startPBXContexts(t, Config{Users: map[string]string{"201": "secret"}, Anonymous: "jail", Courtesy: "courtesy", Premises: []string{"127.0.0.0/8"}}, map[string]core.Context{
		core.ContextLocal: {Routes: testRoutes},
		"jail":            {Routes: map[string]core.Target{"602": {App: "app.echo", Args: []string{"data"}}}},
		"courtesy":        {Routes: map[string]core.Target{"601": {App: "app.echo", Args: []string{"data"}}}},
	})
	lobby := newPhone(t, "lobby", nil)
	dlg, _, err := dataCall(t, ch, lobby, "601", "")
	if err != nil {
		t.Fatalf("courtesy line: %v", err)
	}
	dlg.Bye(context.Background())
	var resErr *sipgo.ErrDialogResponse
	if _, _, err := dataCall(t, ch, lobby, "602", ""); !errors.As(err, &resErr) || resErr.Res.StatusCode != 404 {
		t.Errorf("courtesy line to the jail: %v, want 404", err)
	}

	for _, tc := range []struct {
		ip    string
		trunk bool
		want  string
	}{
		{"127.0.0.5", false, guard.OriginPremises},
		{"127.0.0.5", true, guard.OriginOutside},
		{"203.0.113.9", false, guard.OriginOutside},
		{"bad", false, guard.OriginOutside},
	} {
		if got := ch.origin(tc.ip, tc.trunk); got != tc.want {
			t.Errorf("origin(%s, %v) = %q, want %q", tc.ip, tc.trunk, got, tc.want)
		}
	}
	if got := (&Channel{}).origin("127.0.0.5", false); got != "" {
		t.Errorf("no premises: %q", got)
	}
}

// TestCallTrustedContext checks that a call from a trusted address uses
// TrustedContext.
func TestCallTrustedContext(t *testing.T) {
	ch := startPBXContexts(t, Config{Trusted: []string{"127.0.0.0/8"}, TrustedContext: "lab"}, map[string]core.Context{
		core.ContextLocal: {Routes: testRoutes},
		"lab":             {Routes: map[string]core.Target{"602": {App: "app.echo", Args: []string{"data"}}}},
	})
	dlg, _, err := dataCall(t, ch, newPhone(t, "gw", nil), "602", "")
	if err != nil {
		t.Fatal(err)
	}
	dlg.Bye(context.Background())
}

// TestCallJailLogin is the full jail flow: an anonymous caller dials
// 600, keys the user and the PIN as RFC 4733 events, and then reaches
// the data echo of 600 in the local context.
func TestCallJailLogin(t *testing.T) {
	ch := startPBXContexts(t, Config{Users: map[string]string{"201": "secret"}, Anonymous: "jail"}, map[string]core.Context{
		core.ContextLocal: {Routes: testRoutes},
		"jail":            {Routes: map[string]core.Target{"_X.": {App: "app.auth", Args: []string{"local", "${EXTEN}"}}}}, // 600 sets data mode after the answer
	})
	dlg, m, err := dataCall(t, ch, newPhone(t, "stranger", nil), "600", "")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Wait for the first beep, then key the user and the PIN.
	f, err := m.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.Release()
	for i, k := range []byte("201#4321#") {
		code, _ := media.EventCode(k)
		for range 3 { // the end packet three times, as a phone sends it
			ev := media.NewFrame(media.G711u20, 0)
			ev.Event, ev.Seq, ev.Timestamp = true, uint16(i), uint32(i*800)
			ev.Payload = media.Event{Code: code, End: true, Duration: 800}.Append(ev.Payload)
			if err := m.WriteFrame(ctx, ev); err != nil {
				t.Fatal(err)
			}
		}
	}
	// After the log-in, 600 echoes data frames bit-exact.
	want := make([]byte, 160)
	for i := range want {
		want[i] = byte(i)
	}
	for seq := uint16(100); ; seq++ {
		out := media.NewFrame(media.G711u20, len(want))
		copy(out.Payload, want)
		out.Seq, out.Timestamp = seq, uint32(seq)*160
		if err := m.WriteFrame(ctx, out); err != nil {
			t.Fatal(err)
		}
		f, err := m.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("no echo after the log-in: %v", err)
		}
		same := string(f.Payload) == string(want)
		f.Release()
		if same {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
