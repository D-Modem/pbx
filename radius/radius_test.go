package radius

import (
	"context"
	"encoding/hex"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// unhex decodes hex with spaces.
func unhex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestRFC2865Example checks the codec with the example of RFC 2865,
// section 7.1: the password and the Response Authenticator.
func TestRFC2865Example(t *testing.T) {
	secret := []byte("xyzzy5461")
	req := unhex(t, "01 00 00 38 0f 40 3f 94 73 97 80 57 bd 83 d5 cb 98 f4 22 7a 01 06 6e 65 6d 6f 02 12 0d be 70 8d 93 d4 13 ce 31 96 e4 3f 78 2a 0a ee 04 06 c0 a8 01 10 05 06 00 00 00 03")
	p, err := Parse(req)
	if err != nil {
		t.Fatal(err)
	}
	if p.String(AttrUserName) != "nemo" {
		t.Errorf("user: %q", p.String(AttrUserName))
	}
	if pw, err := p.Password(secret); err != nil || pw != "arctangent" {
		t.Errorf("password: %q, %v", pw, err)
	}
	if a, ok := p.Addr(AttrNASIPAddress); !ok || a != netip.MustParseAddr("192.168.1.16") {
		t.Errorf("NAS address: %v", a)
	}
	accept := unhex(t, "02 00 00 26 86 fe 22 0e 76 24 ba 2a 10 05 f6 bf 9b 55 e0 b2 06 06 00 00 00 01 0f 06 00 00 00 00 0e 06 c0 a8 01 03")
	if !VerifyResponse(accept, p.Authenticator, secret) {
		t.Error("the Response Authenticator of the example is not correct")
	}
	if VerifyResponse(accept, p.Authenticator, []byte("wrong")) {
		t.Error("a wrong secret gives a correct response")
	}
	// The example has no Message-Authenticator: the server refuses it.
	if VerifyAccessRequest(req, secret) {
		t.Error("an Access-Request with no Message-Authenticator is accepted")
	}
}

// TestRoundTrip checks the encode and verify functions together.
func TestRoundTrip(t *testing.T) {
	secret := []byte("s3cret")
	req := &Packet{Code: CodeAccessRequest, ID: 7}
	req.AddString(AttrUserName, "Sydney")
	req.AddString(AttrUserPassword, "a password that is longer than 16 bytes")
	raw, err := req.EncodeAccessRequest(secret)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyAccessRequest(raw, secret) || VerifyAccessRequest(raw, []byte("other")) {
		t.Fatal("Message-Authenticator check")
	}
	raw[len(raw)-1] ^= 1
	if VerifyAccessRequest(raw, secret) {
		t.Error("a changed request is accepted")
	}
	raw[len(raw)-1] ^= 1
	p, _ := Parse(raw)
	if pw, err := p.Password(secret); err != nil || pw != "a password that is longer than 16 bytes" {
		t.Errorf("password: %q, %v", pw, err)
	}
	resp := p.Response(CodeAccessAccept)
	resp.AddUint32(AttrSessionTimeout, 600)
	b, err := resp.EncodeResponse(secret)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyResponse(b, p.Authenticator, secret) {
		t.Error("the response does not verify")
	}
	r, _ := Parse(b)
	if r.Attrs[0].Type != AttrMessageAuthenticator {
		t.Error("the Message-Authenticator is not the first attribute")
	}
	if n, ok := r.Uint32(AttrSessionTimeout); !ok || n != 600 {
		t.Errorf("Session-Timeout: %d", n)
	}

	acct := &Packet{Code: CodeAccountingRequest, ID: 9}
	acct.AddUint32(AttrAcctStatusType, AcctStart)
	b, err = acct.EncodeRequest(secret)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyRequest(b, secret) || VerifyRequest(b, []byte("other")) {
		t.Error("Request Authenticator check")
	}

	for _, bad := range [][]byte{nil, make([]byte, 19), unhex(t, "01 00 00 16 00000000000000000000000000000000 01 05")} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("no error for %x", bad)
		}
	}
}

// fakeHandler accepts "Sydney" with "pw" and counts accounting.
type fakeHandler struct{ acct atomic.Int32 }

func (h *fakeHandler) Access(_ context.Context, r *Request) *Packet {
	if r.String(AttrUserName) == "Sydney" && r.Password == "pw" {
		return r.Response(CodeAccessAccept)
	}
	return r.Response(CodeAccessReject)
}

func (h *fakeHandler) Accounting(context.Context, *Request) { h.acct.Add(1) }

// TestServer checks a server on a UDP socket: accept, reject, an
// unknown client, a request again, and accounting.
func TestServer(t *testing.T) {
	secret := []byte("s3cret")
	h := &fakeHandler{}
	s := &Server{Clients: []Client{{Prefix: netip.MustParsePrefix("127.0.0.0/8"), Secret: secret}}, Handler: h}
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, conn) }()
	defer func() { cancel(); <-done }()

	c, err := net.Dial("udp", conn.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ask := func(b []byte) *Packet {
		t.Helper()
		c.Write(b)
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, maxLen)
		n, err := c.Read(buf)
		if err != nil {
			return nil
		}
		p, err := Parse(buf[:n])
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	access := func(user, pw string) ([]byte, *Packet) {
		p := &Packet{Code: CodeAccessRequest, ID: 1}
		p.AddString(AttrUserName, user)
		p.AddString(AttrUserPassword, pw)
		b, err := p.EncodeAccessRequest(secret)
		if err != nil {
			t.Fatal(err)
		}
		return b, p
	}
	b, _ := access("Sydney", "pw")
	if r := ask(b); r == nil || r.Code != CodeAccessAccept {
		t.Fatalf("accept: %+v", r)
	}
	// The same request again gets the same answer.
	if r := ask(b); r == nil || r.Code != CodeAccessAccept {
		t.Errorf("request again: %+v", r)
	}
	b, _ = access("Sydney", "wrong")
	if r := ask(b); r == nil || r.Code != CodeAccessReject {
		t.Errorf("reject: %+v", r)
	}
	acct := &Packet{Code: CodeAccountingRequest, ID: 2}
	acct.AddUint32(AttrAcctStatusType, AcctStart)
	b, _ = acct.EncodeRequest(secret)
	if r := ask(b); r == nil || r.Code != CodeAccountingResponse || h.acct.Load() != 1 {
		t.Errorf("accounting: %+v", r)
	}
	// A wrong secret gets no answer.
	b, _ = acct.EncodeRequest([]byte("wrong"))
	if r := ask(b); r != nil {
		t.Errorf("wrong secret: %+v", r)
	}
}

// TestDisconnect checks the Disconnect-Request with a fake NAS.
func TestDisconnect(t *testing.T) {
	secret := []byte("s3cret")
	nas, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer nas.Close()
	go func() {
		buf := make([]byte, maxLen)
		n, addr, err := nas.ReadFrom(buf)
		if err != nil {
			return
		}
		p, err := Parse(buf[:n])
		if err != nil || p.Code != CodeDisconnectRequest || !VerifyRequest(buf[:n], secret) || p.String(AttrAcctSessionID) != "abc" {
			return
		}
		b, _ := p.Response(CodeDisconnectACK).EncodeResponse(secret)
		nas.WriteTo(b, addr)
	}()
	port := uint16(nas.LocalAddr().(*net.UDPAddr).Port)
	c := &Client{Secret: secret, DisconnectPort: port}
	err = Disconnect(context.Background(), netip.MustParseAddr("127.0.0.1"), c, []Attr{{Type: AttrAcctSessionID, Value: []byte("abc")}})
	if err != nil {
		t.Fatal(err)
	}
	if err := Disconnect(context.Background(), netip.MustParseAddr("127.0.0.1"), &Client{}, nil); err != ErrNoDisconnect {
		t.Errorf("no port: %v", err)
	}
}

// BenchmarkAccess measures the server work for one Access-Request:
// parse, Message-Authenticator check, password, and the response.
func BenchmarkAccess(b *testing.B) {
	secret := []byte("s3cret")
	s := &Server{Clients: []Client{{Prefix: netip.MustParsePrefix("127.0.0.0/8"), Secret: secret}}, Handler: &fakeHandler{}}
	s.dups = map[dupKey]*dupEntry{}
	// Different requests, so that none is a copy of an earlier one.
	reqs := make([][]byte, 1000)
	for i := range reqs {
		p := &Packet{Code: CodeAccessRequest, ID: byte(i)}
		p.AddString(AttrUserName, "Sydney")
		p.AddString(AttrUserPassword, "pw")
		reqs[i], _ = p.EncodeAccessRequest(secret)
	}
	from := netip.MustParseAddrPort("127.0.0.1:1000")
	ctx := context.Background()
	for i := 0; b.Loop(); i++ {
		if i%len(reqs) == 0 {
			clear(s.dups)
		}
		if s.handle(ctx, reqs[i%len(reqs)], from) == nil {
			b.Fatal("no response")
		}
	}
}
