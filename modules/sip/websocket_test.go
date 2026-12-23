package sip

import (
	"context"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/protocol/dtlssrtp"
	"github.com/D-Modem/pbx/protocol/ice"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
)

// browser is a test WebRTC client: SIP over WebSocket, a Contact host
// that cannot be reached (RFC 7118 section 5), and WebRTC media that
// echoes the audio.
type browser struct {
	cli    *sipgo.Client
	user   string
	server sip.Uri // the WebSocket address of D-PBX
	offer  chan *sdp.Session
	bye    chan struct{}
}

// contactHost is the Contact host of the test browser. It cannot be
// resolved, as with a real browser.
const contactHost = "df7jal23ls0d.invalid"

// newBrowser starts a test browser that answers calls with WebRTC
// media and echoes the audio.
//
//   - ws: the address of the WebSocket socket of D-PBX.
func newBrowser(t *testing.T, user string, ws netip.AddrPort) *browser {
	t.Helper()
	ua, err := sipgo.NewUA(sipgo.WithUserAgent(user))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ua.Close() })
	srv, _ := sipgo.NewServer(ua)
	cli, err := sipgo.NewClient(ua, sipgo.WithClientHostname(contactHost))
	if err != nil {
		t.Fatal(err)
	}
	server := sip.Uri{Scheme: "sip", Host: ws.Addr().String(), Port: int(ws.Port()), UriParams: sip.NewParams()}
	server.UriParams.Add("transport", "ws")
	b := &browser{cli: cli, user: user, server: server, offer: make(chan *sdp.Session, 1), bye: make(chan struct{}, 1)}

	contact := sip.ContactHeader{Address: sip.Uri{User: user, Host: contactHost, UriParams: sip.NewParams()}}
	contact.Address.UriParams.Add("transport", "ws")
	dialogs := sipgo.NewDialogServerCache(cli, contact)
	srv.OnAck(func(req *sip.Request, tx sip.ServerTransaction) { dialogs.ReadAck(req, tx) })
	srv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		if dialogs.ReadBye(req, tx) == nil {
			b.bye <- struct{}{}
		}
	})
	srv.OnInvite(func(req *sip.Request, tx sip.ServerTransaction) {
		dlg, err := dialogs.ReadInvite(req, tx)
		if err != nil {
			t.Error(err)
			return
		}
		defer dlg.Close()
		offer, err := sdp.Parse(req.Body())
		if err != nil {
			t.Error(err)
			return
		}
		b.offer <- offer
		m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0, Remote: remoteAddr(offer)})
		if err != nil {
			t.Error(err)
			return
		}
		defer m.Close()
		_, fp, _ := dtlssrtp.Certificate()
		creds := ice.NewCredentials()
		ans := &sdp.Session{Origin: user, ID: 1, Addr: m.LocalAddr(), Codecs: []sdp.Codec{sdp.PCMU}, SendRecv: "sendrecv",
			Proto: offer.Proto, Fingerprint: fp, Setup: "active", ICEUfrag: creds.Ufrag, ICEPwd: creds.Pwd, RTCPMux: true, MID: offer.MID, Bundle: true}
		tr := dtlssrtp.New(offer.Fingerprint, dtlssrtp.Client, m.WritePacket)
		m.SetCipher(tr)
		m.SetDTLS(tr)
		if err := dlg.RespondSDP(ans.Marshal()); err != nil {
			t.Error(err)
			return
		}
		tr.Start(remoteAddr(offer))
		// Echo until the call ends.
		ctx := dlg.Context()
		for {
			f, err := m.ReadFrame(ctx)
			if err != nil {
				return
			}
			m.WriteFrame(ctx, f)
		}
	})
	return b
}

// register registers the browser over its WebSocket connection.
func (b *browser) register(t *testing.T, password string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	to := b.server
	to.User = b.user
	req := sip.NewRequest(sip.REGISTER, to)
	req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:%s@%s;transport=ws>", b.user, contactHost)))
	req.AppendHeader(sip.NewHeader("Expires", "300"))
	res, err := b.cli.Do(ctx, req)
	if err == nil && res.StatusCode == 401 {
		res, err = b.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: b.user, Password: password})
	}
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("REGISTER over WebSocket: %v %v", res, err)
	}
}

// TestWebSocketCall calls a browser that registered over WebSocket from
// a phone with plain RTP. It checks the WebRTC offer, the audio
// through DTLS-SRTP, and the BYE from D-PBX to the browser on its
// WebSocket connection.
func TestWebSocketCall(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "a", "202": "b"},
		WebSocket: []WebSocketConfig{{Addr: "127.0.0.1:0"}}})
	ws := ch.endpointNamed("websocket0")
	if !ws.webRTC() {
		t.Fatal("no WebSocket endpoint")
	}
	br := newBrowser(t, "202", ws.localAddr())
	br.register(t, "b")
	if b, ok := ch.Registered("202"); !ok || b.Network != "websocket0" {
		t.Fatalf("binding %+v", b)
	}

	p := newPhone(t, "201", nil)
	dlg, m, err := dataCall(t, ch, p, "202", "a")
	if err != nil {
		t.Fatal(err)
	}
	offer := <-br.offer
	if offer.Proto != webRTCProto || !offer.DTLS() || offer.Setup != "actpass" || !offer.ICELite || offer.MID != "0" || !offer.RTCPMux {
		t.Fatalf("offer to the browser: %+v", offer)
	}
	if m.Secure() {
		t.Error("the phone leg is secure")
	}
	echoMarked(t, m, 10)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := dlg.Bye(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-br.bye:
	case <-ctx.Done():
		t.Fatal("the browser got no BYE")
	}
}

// echoMarked sends frames with marked payloads through a call to an
// echo, and checks that the echo of each one comes back unchanged.
// The frames before the end of the DTLS handshake of the browser leg
// are lost, and the bridge can send other frames between them, so it
// sends each frame again until its echo arrives.
func echoMarked(t *testing.T, m *rtp.Session, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	seq := uint16(0)
	for i := range n {
		mark := byte(0xA0 + i)
		for {
			if time.Now().After(deadline) {
				t.Fatalf("no echo of frame %d", i)
			}
			f := media.NewFrame(m.Format(), 160)
			for j := range f.Payload {
				f.Payload[j] = mark
			}
			f.Seq, f.Timestamp = seq, uint32(seq)*160
			seq++
			m.WriteFrame(context.Background(), f)
			if gotEcho(m, mark) {
				break
			}
		}
	}
}

// gotEcho reads frames for 100 ms and tells if one has the payload
// mark in each byte.
func gotEcho(m *rtp.Session, mark byte) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	for {
		f, err := m.ReadFrame(ctx)
		if err != nil {
			return false
		}
		ok := len(f.Payload) == 160
		for _, v := range f.Payload {
			ok = ok && v == mark
		}
		f.Release()
		if ok {
			return true
		}
	}
}

// TestWebSocketSpecs checks the WebSocket settings.
func TestWebSocketSpecs(t *testing.T) {
	c := &Channel{cfg: Config{WebSocket: []WebSocketConfig{{Addr: ":8089", TLSCert: "cert.pem"}}}}
	if _, err := c.webSocketSpecs(nil); err == nil {
		t.Error("tls_cert without tls_key was accepted")
	}
	c.cfg.WebSocket = []WebSocketConfig{{Addr: ":8089", TLSCert: "/no/such/cert.pem", TLSKey: "/no/such/key.pem"}}
	if _, err := c.webSocketSpecs(nil); err == nil {
		t.Error("a missing certificate was accepted")
	}
	c.cfg.WebSocket = []WebSocketConfig{{Addr: ":8089", Network: "voice"}}
	if _, err := c.webSocketSpecs(nil); err == nil {
		t.Error("an unknown network was accepted")
	}
	c.cfg.WebSocket = []WebSocketConfig{{Addr: ":8089"}}
	sp, err := c.webSocketSpecs(nil)
	if err != nil || len(sp) != 1 || sp[0].transport != "ws" || sp[0].name != "websocket0" {
		t.Errorf("ws: %+v %v", sp, err)
	}
}
