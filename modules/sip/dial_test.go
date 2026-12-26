package sip

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/service/guard"
)

// answerOpts controls how a test phone answers calls.
type answerOpts struct {
	code      int                               // the final response; 200 answers
	auth      *auth                             // if set, ask for digest authentication first (a provider)
	hangAfter int                               // if > 0, send BYE after this many echoed frames
	gotTo     chan<- string                     // receives the request URI user of each call
	regAuth   *auth                             // if set, accept REGISTER with digest authentication
	regUser   chan<- string                     // receives the user of each accepted REGISTER
	gotReq    chan<- *sip.Request               // receives each INVITE and accepted REGISTER
	gotDlg    chan<- *sipgo.DialogServerSession // receives the dialog of each answered call
	gotNotify chan<- *sip.Request               // receives each NOTIFY (the result of a transfer)
	codecs    []sdp.Codec                       // the codecs to answer with; nil is PCMU and PCMA
	gotMsg    chan<- *sip.Request               // receives each MESSAGE, answered with 200
	gotInfo   chan<- *sip.Request               // receives each INFO, answered with 200
	noSRTP    bool                              // answer an SRTP offer with plain RTP
	gotSRTP   chan<- bool                       // receives true for each call answered with SRTP
	fax       *net.UDPConn                      // if set, accept a re-INVITE to T.38 on this socket; else 488
	video     *net.UDPConn                      // if set, accept video on this socket
	videoPT   uint8                             // the payload type of the video answer; 0 keeps the offer's
	text      *net.UDPConn                      // if set, accept real-time text on this socket, with t140 99 and red 101
	codeFor   func(*sip.Request) int            // if set, the final response of each INVITE, in place of code
	onSub     sipgo.RequestHandler              // if set, handles each SUBSCRIBE
	ccOffer   bool                              // a failure response offers call completion (RFC 6910)
}

// answer makes the phone answer each INVITE. A 200 answer echoes the
// RTP that it receives. newPhone calls it before the phone starts.
func (p *phone) answer(t *testing.T, o answerOpts) {
	contact := sip.ContactHeader{Address: sip.Uri{User: p.user, Host: "127.0.0.1", Port: p.port}}
	if p.transport != "" && p.transport != "udp" {
		contact.Address.UriParams = sip.NewParams()
		contact.Address.UriParams.Add("transport", p.transport)
	}
	dialogs := sipgo.NewDialogServerCache(p.cli, contact)
	p.srv.OnAck(func(req *sip.Request, tx sip.ServerTransaction) { dialogs.ReadAck(req, tx) })
	p.srv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		if dialogs.ReadBye(req, tx) != nil {
			p.dialogs.ReadBye(req, tx)
		}
	})
	if o.gotNotify != nil {
		p.srv.OnNotify(func(req *sip.Request, tx sip.ServerTransaction) {
			tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
			o.gotNotify <- req
		})
	}
	if o.onSub != nil {
		p.srv.OnSubscribe(o.onSub)
	}
	if o.gotInfo != nil {
		p.srv.OnInfo(func(req *sip.Request, tx sip.ServerTransaction) {
			tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
			o.gotInfo <- req
		})
	}
	if o.gotMsg != nil {
		p.srv.OnMessage(func(req *sip.Request, tx sip.ServerTransaction) {
			tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil))
			o.gotMsg <- req
		})
	}
	if o.regAuth != nil {
		p.srv.OnRegister(func(req *sip.Request, tx sip.ServerTransaction) {
			h := req.GetHeader("Authorization")
			if h == nil {
				res := sip.NewResponseFromRequest(req, 401, "Unauthorized", nil)
				res.AppendHeader(sip.NewHeader("WWW-Authenticate", o.regAuth.challenge("127.0.0.1", false)))
				tx.Respond(res)
				return
			}
			user, r := o.regAuth.check(h.Value(), "REGISTER", "127.0.0.1", "")
			if r != authOK {
				tx.Respond(sip.NewResponseFromRequest(req, 403, "Forbidden", nil))
				return
			}
			res := sip.NewResponseFromRequest(req, 200, "OK", nil)
			res.AppendHeader(sip.NewHeader("Expires", "120"))
			tx.Respond(res)
			if o.gotReq != nil {
				o.gotReq <- req
			}
			o.regUser <- user
		})
	}
	p.srv.OnInvite(func(req *sip.Request, tx sip.ServerTransaction) {
		if tag, _ := req.To().Params.Get("tag"); tag != "" {
			faxReinvite(t, req, tx, contact, o.fax)
			return
		}
		if o.auth != nil {
			h := req.GetHeader("Proxy-Authorization")
			if h == nil {
				res := sip.NewResponseFromRequest(req, 407, "Proxy Authentication Required", nil)
				res.AppendHeader(sip.NewHeader("Proxy-Authenticate", o.auth.challenge("127.0.0.1", false)))
				tx.Respond(res)
				return
			}
			if _, r := o.auth.check(h.Value(), "INVITE", "127.0.0.1", ""); r != authOK {
				tx.Respond(sip.NewResponseFromRequest(req, 403, "Forbidden", nil))
				return
			}
		}
		if o.gotTo != nil {
			o.gotTo <- req.Recipient.User
		}
		if o.gotReq != nil {
			o.gotReq <- req
		}
		dlg, err := dialogs.ReadInvite(req, tx)
		if err != nil {
			t.Error(err)
			return
		}
		defer dlg.Close()
		code := o.code
		if o.codeFor != nil {
			code = o.codeFor(req)
		}
		if code != 200 {
			var hs []sip.Header
			if o.ccOffer {
				m := sip.Uri{Scheme: "sip", User: "cc", Host: req.Recipient.Host, Port: req.Recipient.Port}
				hs = append(hs, sip.NewHeader("Call-Info", "<"+m.String()+">;purpose=call-completion;m=BS"))
			}
			dlg.Respond(code, "Test", nil, hs...)
			return
		}
		offer, err := sdp.Parse(req.Body())
		if err != nil {
			t.Error(err)
			return
		}
		prefer := o.codecs
		if prefer == nil {
			prefer = []sdp.Codec{sdp.PCMU, sdp.PCMA}
		}
		codecs, err := sdp.Answer(offer, prefer)
		if err != nil {
			dlg.Respond(488, "Not Acceptable Here", nil)
			return
		}
		f := codecs[0].Format(20 * time.Millisecond)
		mode := srtpOptional
		if o.noSRTP {
			mode = srtpOff
		}
		crypto, ciph, err := answerSRTP(mode, offer)
		if err != nil {
			t.Error(err)
			return
		}
		m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: f, PT: codecs[0].PT, EventPT: ptOf(codecs, sdp.TelephoneEvent), Remote: offer.Addr, Cipher: ciph})
		if err != nil {
			t.Error(err)
			return
		}
		defer m.Close()
		ans := &sdp.Session{Origin: p.user, ID: 1, Addr: m.LocalAddr(), Codecs: codecs, SendRecv: "sendrecv"}
		if crypto != nil {
			ans.Proto, ans.Crypto = offer.Proto, []sdp.Crypto{*crypto}
		}
		if o.gotSRTP != nil {
			o.gotSRTP <- crypto != nil
		}
		if o.video != nil && offer.Video != nil {
			c := offer.Video.Codecs[0]
			if o.videoPT != 0 {
				c.PT = o.videoPT
			}
			ans.Video = &sdp.Video{Index: offer.Video.Index, Addr: o.video.LocalAddr().(*net.UDPAddr).AddrPort(), Proto: offer.Video.Proto, Codecs: []sdp.VideoCodec{c}, RTCPMux: true}
		}
		if o.text != nil && offer.Text != nil {
			ans.Text = &sdp.Video{Media: "text", Index: offer.Text.Index, Addr: o.text.LocalAddr().(*net.UDPAddr).AddrPort(), Proto: offer.Text.Proto, Codecs: sdp.TextCodecs(99, 101)}
		}
		if err := dlg.RespondSDP(ans.Marshal()); err != nil {
			// D-PBX sends ACK and then BYE to a plain answer to an SRTP
			// offer, and a test can hang up at once. The BYE handler
			// can run before the ACK handler. A test can also end and
			// close the socket of the phone before the answer goes.
			if !o.noSRTP && dlg.Context().Err() == nil && !errors.Is(err, net.ErrClosed) {
				t.Error(err)
			}
			return
		}
		if o.gotDlg != nil {
			o.gotDlg <- dlg
		}
		ctx := dlg.Context()
		for n := 0; o.hangAfter == 0 || n < o.hangAfter; n++ {
			fr, err := m.ReadFrame(ctx)
			if err != nil {
				return // the call ended
			}
			m.WriteFrame(ctx, fr)
		}
		// RTP and SIP use different sockets, so a BYE sent at once can
		// arrive before the last echoed frame. A real phone stops its
		// audio some time before the BYE. Wait for a few frame times.
		time.Sleep(100 * time.Millisecond)
		bctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		dlg.Bye(bctx)
	})
}

// echoFrames sends n frames on m and checks that each one comes back
// bit for bit.
func echoFrames(t *testing.T, m *rtp.Session, n int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i := range n {
		f := media.NewFrame(m.Format(), 160)
		for j := range f.Payload {
			f.Payload[j] = byte(i*13 + j)
		}
		f.Seq, f.Timestamp = uint16(i), uint32(i*160)
		if err := m.WriteFrame(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := m.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		for j, v := range got.Payload {
			if v != byte(i*13+j) {
				t.Fatalf("frame %d byte %d = %#x, want %#x", i, j, v, byte(i*13+j))
			}
		}
		got.Release()
	}
}

// wantStatus checks that err is a SIP error response with a code.
func wantStatus(t *testing.T, err error, code int) {
	t.Helper()
	resErr, ok := errors.AsType[*sipgo.ErrDialogResponse](err)
	if !ok || resErr.Res.StatusCode != code {
		t.Fatalf("err %v, want a %d response", err, code)
	}
}

// twoPhones starts a PBX with users 201 and 202 and registers both.
//
//   - answer2: how 202 answers; nil does not answer.
func twoPhones(t *testing.T, cfg Config, answer2 *answerOpts) (*Channel, *phone, *phone) {
	t.Helper()
	cfg.Users = map[string]string{"201": "a", "202": "b"}
	ch := startPBX(t, cfg)
	p1, p2 := newPhone(t, "201", nil), newPhone(t, "202", answer2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, r := range []struct {
		p  *phone
		pw string
	}{{p1, "a"}, {p2, "b"}} {
		if res, err := r.p.register(ctx, ch, r.pw); err != nil || res.StatusCode != 200 {
			t.Fatalf("register %s: %v %v", r.p.user, res, err)
		}
	}
	return ch, p1, p2
}

func TestDialPhoneToPhone(t *testing.T) {
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 200, hangAfter: 50})
	// The media tap sees the packets of both legs, in both directions.
	var mu sync.Mutex
	tapped := map[string]int{}
	ch.SetMediaTap(func(callID string, out bool, local, remote netip.AddrPort, pkt []byte) {
		mu.Lock()
		tapped[callID+strconv.FormatBool(out)]++
		mu.Unlock()
	})

	dlg, m, err := dataCall(t, ch, p1, "202", "a")
	if err != nil {
		t.Fatal(err)
	}
	echoFrames(t, m, 50)
	mu.Lock()
	if len(tapped) != 4 {
		t.Errorf("tapped = %v, want 2 legs in 2 directions", tapped)
	}
	mu.Unlock()

	// 202 hangs up after 50 frames; D-PBX must send BYE to 201.
	select {
	case <-dlg.Context().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("201 got no BYE after 202 hung up")
	}
}

func TestDialBusy(t *testing.T) {
	ch, p1, _ := twoPhones(t, Config{}, &answerOpts{code: 486})
	_, _, err := dataCall(t, ch, p1, "202", "a")
	wantStatus(t, err, 486)
}

func TestDialNotRegistered(t *testing.T) {
	ch, p1, _ := twoPhones(t, Config{}, nil)
	_, _, err := dataCall(t, ch, p1, "203", "a")
	wantStatus(t, err, 480)
}

// trunkConfig returns a configuration with the trunk "itsp" on the
// address of a test provider.
func trunkConfig(provider *phone) Config {
	return Config{Trunks: map[string]TrunkConfig{"itsp": {
		Host: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(provider.port)).String(),
		User: "acct", Password: "trunkpw", FromUser: "+15550001111",
	}}}
}

func TestDialTrunk(t *testing.T) {
	got := make(chan string, 1)
	provider := newPhone(t, "itsp", &answerOpts{
		code: 200, gotTo: got,
		auth: newAuth("itsp", func(u string) (string, bool) { return "trunkpw", u == "acct" }),
	})
	ch, p1, _ := twoPhones(t, trunkConfig(provider), nil)

	dlg, m, err := dataCall(t, ch, p1, "15552234567", "a")
	if err != nil {
		t.Fatal(err)
	}
	if n := <-got; n != "+15552234567" {
		t.Fatalf("provider got %q, want +15552234567", n)
	}
	echoFrames(t, m, 20)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := dlg.Bye(ctx); err != nil {
		t.Fatal(err)
	}
	// The trunk call ends: the limit counter is back at 0.
	deadline := time.Now().Add(5 * time.Second)
	for (*ch.trunks.Load())["itsp"].limits.Active() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the trunk call did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDialTrunkPolicy(t *testing.T) {
	provider := newPhone(t, "itsp", &answerOpts{code: 200})
	ch, p1, _ := twoPhones(t, trunkConfig(provider), nil)
	_, _, err := dataCall(t, ch, p1, "19005551234", "a") // a premium-rate number
	wantStatus(t, err, 403)
}

func TestDialTrunkLimit(t *testing.T) {
	provider := newPhone(t, "itsp", &answerOpts{code: 200})
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.MaxCallsHour = 1
	cfg.Trunks["itsp"] = tc
	ch, p1, _ := twoPhones(t, cfg, nil)

	dlg, _, err := dataCall(t, ch, p1, "15552234567", "a")
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Bye(context.Background())
	_, _, err = dataCall(t, ch, p1, "15552234568", "a")
	wantStatus(t, err, 503)
}

func TestTrunkRegister(t *testing.T) {
	users := make(chan string, 4)
	provider := newPhone(t, "itsp", &answerOpts{
		regAuth: newAuth("itsp", func(u string) (string, bool) { return "trunkpw", u == "acct" }),
		regUser: users,
	})
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.Register = true
	cfg.Trunks["itsp"] = tc
	ch := startPBX(t, cfg)
	select {
	case u := <-users:
		if u != "acct" {
			t.Fatalf("registered as %q, want acct", u)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("D-PBX did not register with the trunk")
	}
	// The health check sees the registration.
	for range 100 {
		if st := ch.TrunkStatus(); len(st) == 1 && st[0].Registered {
			if !st[0].Register || st[0].Since.IsZero() || st[0].Fails != 0 {
				t.Fatalf("status = %+v", st[0])
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("status = %+v", ch.TrunkStatus())
}

// TestOfferCodecs checks that a voice leg offers comfort noise and a
// data leg does not.
func TestOfferCodecs(t *testing.T) {
	prefer := []sdp.Codec{sdp.PCMU, sdp.PCMA}
	voice := offerCodecs(module.DialOptions{Mode: media.ModeVoice}, prefer, true)
	if !slices.Equal(voice, []sdp.Codec{sdp.PCMU, sdp.PCMA, sdp.TelephoneEvent, sdp.CN}) {
		t.Errorf("voice: %v", voice)
	}
	if data := offerCodecs(module.DialOptions{Mode: media.ModeData}, prefer, true); slices.Contains(data, sdp.CN) {
		t.Errorf("data: %v", data)
	}
	if off := offerCodecs(module.DialOptions{Mode: media.ModeVoice}, prefer, false); slices.Contains(off, sdp.CN) {
		t.Errorf("comfort_noise false: %v", off)
	}
}

// TestTrunkFrom checks the caller ID of a trunk call: from_user, unless
// the route chose the caller ID.
func TestTrunkFrom(t *testing.T) {
	fixed := &trunk{cfg: TrunkConfig{FromUser: "+15550001111"}}
	open := &trunk{}
	for _, tc := range []struct {
		t    *trunk
		opts module.DialOptions
		want string
	}{
		{fixed, module.DialOptions{From: "201"}, "+15550001111"},
		{fixed, module.DialOptions{From: "+15552223333", KeepFrom: true}, "+15552223333"},
		{open, module.DialOptions{From: "201"}, "201"},
	} {
		if got := tc.t.callerID(tc.opts); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.opts, got, tc.want)
		}
	}
}

// TestHideCaller checks that a hidden caller ID makes From anonymous,
// and that only a trunk gets the true caller ID.
func TestHideCaller(t *testing.T) {
	c := &Channel{}
	for _, trunk := range []bool{false, true} {
		req := c.newInvite(sip.Uri{Scheme: "sip", User: "5550100", Host: "pstn.example"}, sip.Uri{Scheme: "sip", User: "+15550199", Host: "pbx.example"})
		hideCaller(req, trunk)
		if f := req.From(); f.Address.User != "anonymous" || f.Address.Host != "anonymous.invalid" || f.DisplayName != "Anonymous" {
			t.Fatalf("trunk %v: From %s", trunk, f.Value())
		}
		if h := req.GetHeader("Privacy"); h == nil || h.Value() != "id" {
			t.Fatalf("trunk %v: no Privacy: id", trunk)
		}
		pai := req.GetHeader("P-Asserted-Identity")
		if trunk != (pai != nil) || (pai != nil && !strings.Contains(pai.Value(), "+15550199@pbx.example")) {
			t.Fatalf("trunk %v: P-Asserted-Identity %v", trunk, pai)
		}
	}
}

// TestPhoneInviteName checks that the INVITE to a phone has the name
// of the caller, for the display and for the caller ID of an ATA.
func TestPhoneInviteName(t *testing.T) {
	c := &Channel{eps: []*endpoint{{host: netip.MustParseAddr("192.0.2.1")}}}
	b := Binding{Contact: "sip:201@192.0.2.20:5060", Source: "192.0.2.20:5060"}
	_, req, err := c.phoneInvite(b, module.DialOptions{From: "5550100", Caller: guard.Caller{Name: ` Ada "The" Lovelace\` + "\r\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if f := req.From(); f.DisplayName != "Ada The Lovelace" || f.Address.User != "5550100" {
		t.Errorf("From %s", f.Value())
	}
	_, req, _ = c.phoneInvite(b, module.DialOptions{From: "5550100", Caller: guard.Caller{Name: "Ada"}, Hide: true})
	if f := req.From(); f.DisplayName != "Anonymous" {
		t.Errorf("hidden: From %s", f.Value())
	}
	if got := displayName(strings.Repeat("é", 70)); len([]rune(got)) != 64 {
		t.Errorf("long name: %d runes", len([]rune(got)))
	}
}
