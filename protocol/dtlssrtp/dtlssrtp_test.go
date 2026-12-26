package dtlssrtp

import (
	"bytes"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/protocol/rtp"
)

// pair connects a server and a client in memory. Both use the
// certificate of the process.
//
//   - serverFP: the fingerprint that the client expects.
func pair(t *testing.T, serverFP string) (srv, cli *Transport) {
	t.Helper()
	_, fp, err := Certificate()
	if err != nil {
		t.Fatal(err)
	}
	a := netip.MustParseAddrPort("192.0.2.1:1000")
	b := netip.MustParseAddrPort("192.0.2.2:2000")
	srv = New(fp, Server, func(pkt []byte, _ netip.AddrPort) error {
		cli.Handle(pkt, a)
		return nil
	})
	cli = New(serverFP, Client, func(pkt []byte, _ netip.AddrPort) error {
		if !IsDTLS(pkt) {
			t.Errorf("not DTLS: %x", pkt[:1])
		}
		srv.Handle(pkt, b)
		return nil
	})
	t.Cleanup(func() { srv.Close(); cli.Close() })
	return srv, cli
}

// wait waits for the end of a handshake.
func wait(t *testing.T, tr *Transport) error {
	t.Helper()
	select {
	case <-tr.Done():
		return tr.Err()
	case <-time.After(10 * time.Second):
		t.Fatal("the handshake did not end")
		return nil
	}
}

func TestHandshake(t *testing.T) {
	_, fp, _ := Certificate()
	srv, cli := pair(t, fp)
	pkt := (&rtp.Packet{Seq: 1, SSRC: 5, Payload: []byte("hello")}).Append(nil)
	if _, err := srv.Encrypt(nil, pkt); err == nil {
		t.Error("Encrypt before the handshake")
	}
	cli.Start(netip.MustParseAddrPort("192.0.2.1:1000"))
	if err := wait(t, cli); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, srv); err != nil {
		t.Fatal(err)
	}
	for _, d := range []struct{ from, to *Transport }{{srv, cli}, {cli, srv}} {
		enc, err := d.from.Encrypt(nil, pkt)
		if err != nil {
			t.Fatal(err)
		}
		dec, err := d.to.Decrypt(nil, enc)
		if err != nil || !bytes.Equal(dec, pkt) {
			t.Fatalf("decrypt: %v", err)
		}
	}
}

func TestWrongFingerprint(t *testing.T) {
	bad := "sha-256 " + fingerprint([]byte("another certificate"))
	_, cli := pair(t, bad)
	cli.Start(netip.MustParseAddrPort("192.0.2.1:1000"))
	if err := wait(t, cli); err == nil {
		t.Fatal("the client accepted a certificate with the wrong fingerprint")
	}
}

func TestParseFingerprint(t *testing.T) {
	_, fp, _ := Certificate()
	got, err := ParseFingerprint("SHA-256 " + fp[len("sha-256 "):])
	if err != nil || got != fp {
		t.Errorf("ParseFingerprint: %q %v", got, err)
	}
	for _, v := range []string{"sha-1 AB:CD", "sha-256 AB:CD", "nothing"} {
		if _, err := ParseFingerprint(v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
	if !IsDTLS([]byte{22}) || IsDTLS([]byte{0x80}) || IsDTLS([]byte{0}) {
		t.Error("IsDTLS")
	}
}

// TestAppConn sends application data in the two directions after the
// handshake. A write before the end of the handshake waits for it.
func TestAppConn(t *testing.T) {
	_, fp, _ := Certificate()
	srv, cli := pair(t, fp)
	a, b := srv.AppConn(), cli.AppConn()
	defer a.Close()
	wrote := make(chan error, 1)
	go func() {
		_, err := b.Write([]byte("early"))
		wrote <- err
	}()
	cli.Start(netip.MustParseAddrPort("192.0.2.1:1000"))
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	if n, err := a.Read(buf); err != nil || string(buf[:n]) != "early" {
		t.Fatalf("server read %q %v", buf[:n], err)
	}
	if _, err := a.Write([]byte("reply")); err != nil {
		t.Fatal(err)
	}
	if n, err := b.Read(buf); err != nil || string(buf[:n]) != "reply" {
		t.Fatalf("client read %q %v", buf[:n], err)
	}
	b.Close()
	if _, err := b.Read(buf); err == nil {
		t.Error("read after Close")
	}
}
