package sip

import (
	"context"
	"encoding/xml"
	"fmt"
	"mime"
	"mime/multipart"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
)

// fakeSRS is a recording server for the tests. It answers the side of
// the called party first, with PCMA, so that the labels select the
// sides.
type fakeSRS struct {
	port    int
	invites chan *sip.Request
	byes    chan struct{}
	rtp     [2]*rtp.Session // the stream of each side, by label
}

// newSRS starts a fake recording server on a free loopback port.
func newSRS(t *testing.T) *fakeSRS {
	t.Helper()
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("srs"))
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := sipgo.NewServer(ua)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSRS{port: ln.Addr().(*net.TCPAddr).Port, invites: make(chan *sip.Request, 1), byes: make(chan struct{}, 1)}
	cli, _ := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"), sipgo.WithClientPort(f.port))
	contact := sip.ContactHeader{Address: sip.Uri{User: "srs", Host: "127.0.0.1", Port: f.port, UriParams: sip.NewParams()}}
	contact.Address.UriParams.Add("transport", "tcp")
	dialogs := sipgo.NewDialogServerCache(cli, contact)
	for i := range f.rtp {
		if f.rtp[i], err = rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711a20, PT: 8}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.rtp[i].Close() })
	}
	srv.OnAck(func(req *sip.Request, tx sip.ServerTransaction) { dialogs.ReadAck(req, tx) })
	srv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		dialogs.ReadBye(req, tx)
		f.byes <- struct{}{}
	})
	srv.OnInvite(func(req *sip.Request, tx sip.ServerTransaction) {
		f.invites <- req
		dlg, err := dialogs.ReadInvite(req, tx)
		if err != nil {
			t.Error(err)
			return
		}
		ans := fmt.Sprintf("v=0\r\no=srs 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n"+
			"m=audio %d RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\na=recvonly\r\na=label:2\r\n"+
			"m=audio %d RTP/AVP 8\r\na=rtpmap:8 PCMA/8000\r\na=recvonly\r\na=label:1\r\n",
			f.rtp[1].LocalAddr().Port(), f.rtp[0].LocalAddr().Port())
		// sipgo handles each request in its own goroutine, so the BYE at
		// the end of a short test can come before the ACK. A dialog that
		// the BYE ended is not an error.
		if err := dlg.RespondSDP([]byte(ans)); err != nil && dlg.Context().Err() == nil {
			t.Error(err)
		}
	})
	go srv.ServeTCP(ln)
	t.Cleanup(func() { ua.Close(); ln.Close() })
	return f
}

// frames is an endpoint that reads frames of one byte value.
type frames struct {
	media.Endpoint
	b byte
	n uint16
}

func (f *frames) ReadFrame(context.Context) (*media.Frame, error) {
	fr := media.NewFrame(media.G711u20, 160)
	for i := range fr.Payload {
		fr.Payload[i] = f.b
	}
	f.n++
	fr.Seq, fr.Timestamp = f.n, uint32(f.n)*160
	return fr, nil
}

// TestSIPREC records a call: the INVITE, the metadata, the copies of
// the two sides on the right streams in the codec of the server, and
// the BYE.
func TestSIPREC(t *testing.T) {
	srs := newSRS(t)
	ch := startPBX(t, Config{SIPREC: &SIPRECConfig{Server: fmt.Sprintf("sip:srs@127.0.0.1:%d", srs.port)}})
	ctx := context.Background()
	start := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	s, err := ch.RecordSession(ctx, module.RecordingMeta{CallID: "call-1", From: "+15550001111", FromName: "Ann <&>", To: "201", Start: start})
	if err != nil {
		t.Fatal(err)
	}
	req := <-srs.invites
	if h := req.GetHeader("Require"); h == nil || h.Value() != "siprec" {
		t.Errorf("Require %v", h)
	}
	if c := req.Contact(); c == nil || !strings.Contains(c.Value(), "+sip.src") {
		t.Errorf("Contact %v", c)
	}
	mt, params, _ := mime.ParseMediaType(req.GetHeader("Content-Type").Value())
	if mt != "multipart/mixed" {
		t.Fatalf("Content-Type %s", mt)
	}
	mr := multipart.NewReader(strings.NewReader(string(req.Body())), params["boundary"])
	var sdpBody, meta string
	for {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := p.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		switch p.Header.Get("Content-Type") {
		case "application/sdp":
			sdpBody = b.String()
		case "application/rs-metadata+xml":
			meta = b.String()
			if p.Header.Get("Content-Disposition") != "recording-session" {
				t.Error("metadata disposition")
			}
		}
	}
	if strings.Count(sdpBody, "a=sendonly") != 2 || !strings.Contains(sdpBody, "a=label:1") || !strings.Contains(sdpBody, "a=label:2") {
		t.Errorf("SDP %s", sdpBody)
	}
	var rec rsRecording
	if err := xml.Unmarshal([]byte(meta), &rec); err != nil {
		t.Fatalf("metadata: %v\n%s", err, meta)
	}
	if rec.Session.SIPSessionID != "call-1" || len(rec.Participants) != 2 || rec.Participants[0].NameID.Name != "Ann <&>" ||
		rec.Participants[1].NameID.AOR != "sip:201@dpbx" || rec.StreamAssoc[0].Send != rec.Streams[0].ID || rec.Session.StartTime != "2026-12-24T14:00:00Z" {
		t.Errorf("metadata %+v", rec)
	}

	// The caller sends 0x11 and the called party 0x22, in mu-law; the
	// server gets each side on its label, in A-law.
	near, far := s.Tap(&frames{b: 0x11}, 0), s.Tap(&frames{b: 0x22}, 1)
	for i, ep := range []media.Endpoint{near, far} {
		want := []byte{0x11, 0x22}[i]
		fr := media.NewFrame(media.G711u20, 1)
		fr.Payload[0] = want
		g711.ConvertFrame(fr, media.CodecPCMA)
		f, err := ep.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		f.Release()
		rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		r, err := srs.rtp[i].ReadFrame(rctx)
		cancel()
		if err != nil {
			t.Fatalf("side %d: %v", i, err)
		}
		if r.Payload[0] != fr.Payload[0] {
			t.Errorf("side %d: payload %#x, want %#x", i, r.Payload[0], fr.Payload[0])
		}
	}
	s.Close()
	select {
	case <-srs.byes:
	case <-time.After(5 * time.Second):
		t.Fatal("no BYE")
	}
	s.Close() // a second Close does nothing
}

// TestSIPRECNone checks the channel with no recording server and with a
// server that does not answer.
func TestSIPRECNone(t *testing.T) {
	ch := startPBX(t, Config{})
	if _, err := ch.RecordSession(context.Background(), module.RecordingMeta{}); err != module.ErrNoRecorder {
		t.Errorf("no server: %v", err)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0") // it takes the connection and does not answer
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	ch = startPBX(t, Config{SIPREC: &SIPRECConfig{Server: "sip:srs@" + ln.Addr().String(), Timeout: 1}})
	at := time.Now()
	if _, err := ch.RecordSession(context.Background(), module.RecordingMeta{}); err == nil {
		t.Error("a server that does not answer")
	}
	if d := time.Since(at); d > 3*time.Second {
		t.Errorf("the start waited %s for a server that does not answer", d)
	}
}
