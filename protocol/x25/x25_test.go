package x25

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// TestCallRequestRoundTrip checks the addresses, the facilities and
// the user data of a call request.
func TestCallRequestRoundTrip(t *testing.T) {
	in := CallRequest{Called: "31106170005", Calling: "2342", PacketSize: 256, Window: 7, UserData: append(PADUserData, "hello"...)}
	out, err := parseCallRequest(in.encode())
	if err != nil {
		t.Fatal(err)
	}
	if out.Called != in.Called || out.Calling != in.Calling || out.PacketSize != 256 || out.Window != 7 || !bytes.Equal(out.UserData, in.UserData) {
		t.Errorf("got %+v, want %+v", out, in)
	}
	// The defaults need no facility.
	b := CallRequest{Called: "1", Calling: ""}.encode()
	if !bytes.Equal(b, []byte{0x01, 0x10, 0x00}) {
		t.Errorf("default request % x", b)
	}
	if _, err := parseCallRequest([]byte{0x22, 0x12}); err == nil {
		t.Error("a short address block was accepted")
	}
}

// TestPacketFields checks the GFI, the LCN and the fields of data and
// flow control packets.
func TestPacketFields(t *testing.T) {
	p, err := decode(packet{q: true, lcn: 0x123, typ: dataType(5, true, 3), body: []byte("x")}.encode())
	if err != nil {
		t.Fatal(err)
	}
	pr, more, ps := p.dataFields()
	if !p.q || p.lcn != 0x123 || !p.isData() || pr != 5 || !more || ps != 3 {
		t.Errorf("data packet %+v: P(R) %d M %v P(S) %d", p, pr, more, ps)
	}
	rr := packet{typ: typeRR | 6<<5}
	if pr, ready, ok := rr.flow(); !ok || !ready || pr != 6 {
		t.Errorf("RR: %d %v %v", pr, ready, ok)
	}
	if _, _, ok := (packet{typ: typeClearRequest}).flow(); ok {
		t.Error("a clear request is a flow packet")
	}
	if _, err := decode([]byte{0x20, 0x01, 0x01}); err == nil {
		t.Error("a modulo 128 packet was accepted")
	}
	if CauseMnemonic(0x01) != "OCC" || CauseMnemonic(0x80) != "DTE" || CauseText(0x0d) != "not obtainable" {
		t.Error("cause names")
	}
}

// fakeHost listens for one XOT call and runs host on its packets.
func fakeHost(t *testing.T, host func(c *Conn, req CallRequest)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		c, req, err := Answer(nc, func(req CallRequest) byte {
			if req.Called == "999" {
				return 0x0d // not obtainable
			}
			return 0
		})
		if err == nil {
			host(c, req)
		}
	}()
	return ln.Addr().String()
}

// TestCall checks a call: the request, data in the two directions with
// the M bit and the window, a Q-bit message, and the clear of the
// host.
func TestCall(t *testing.T) {
	got := make(chan Message, 4)
	addr := fakeHost(t, func(c *Conn, req CallRequest) {
		if req.Called != "3110" || !bytes.HasPrefix(req.UserData, PADUserData) {
			t.Errorf("request %+v", req)
		}
		for range 1 {
			m, err := c.ReadMessage()
			if err != nil {
				t.Error(err)
				return
			}
			got <- m
		}
		c.Write([]byte("welcome"))
		c.WriteQ([]byte{0x04}) // X.29 read parameters
		time.Sleep(50 * time.Millisecond)
		c.Clear(0x01, 0x00) // number busy, as a test cause
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, addr, CallRequest{Called: "3110", Calling: "1", UserData: PADUserData})
	if err != nil {
		t.Fatal(err)
	}
	// 300 octets in packets of 128: more than the window of 2, so the
	// writer must wait for the RR of the host.
	long := bytes.Repeat([]byte("abc"), 100)
	if n, err := c.Write(long); n != 300 || err != nil {
		t.Fatalf("Write: %d, %v", n, err)
	}
	if m := <-got; !bytes.Equal(m.Data, long) || m.Q {
		t.Errorf("the host got %d octets, Q %v", len(m.Data), m.Q)
	}
	m, err := c.ReadMessage()
	if err != nil || string(m.Data) != "welcome" || m.Q {
		t.Fatalf("first message %+v, %v", m, err)
	}
	m, err = c.ReadMessage()
	if err != nil || !m.Q || !bytes.Equal(m.Data, []byte{0x04}) {
		t.Fatalf("Q message %+v, %v", m, err)
	}
	_, err = c.ReadMessage()
	var ce *ClearError
	if !errors.As(err, &ce) || ce.Cause != 0x01 {
		t.Fatalf("end %v, want a clear with cause 1", err)
	}
	if _, err := c.Write([]byte("x")); err == nil {
		t.Error("a write after the clear worked")
	}
}

// TestCallRefused checks a call that the host clears at once.
func TestCallRefused(t *testing.T) {
	addr := fakeHost(t, func(*Conn, CallRequest) {})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := Dial(ctx, addr, CallRequest{Called: "999"})
	var ce *ClearError
	if !errors.As(err, &ce) || ce.Cause != 0x0d {
		t.Fatalf("Dial: %v, want a clear with cause 13", err)
	}
	if _, err := Dial(ctx, addr, CallRequest{Called: "12a"}); err == nil {
		t.Error("an address with a letter was accepted")
	}
}

// TestWriteTooLong checks that writePacket refuses a packet that is
// longer than the reader takes.
func TestWriteTooLong(t *testing.T) {
	var buf bytes.Buffer
	if err := writePacket(&buf, packet{typ: typeInterrupt, body: make([]byte, maxPacket)}); err == nil || buf.Len() != 0 {
		t.Errorf("long packet: err %v, %d octets written", err, buf.Len())
	}
}
