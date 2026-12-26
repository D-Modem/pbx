package sccp

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

// TestReadAppend checks that a message goes through Append and Read.
func TestReadAppend(t *testing.T) {
	m := NewCallState(StateRingIn, Line{Instance: 1, Ref: 7})
	b := m.Append(nil)
	if got := binary.LittleEndian.Uint32(b); got != uint32(len(b)-8) {
		t.Fatalf("length %d, want %d", got, len(b)-8)
	}
	buf := make([]byte, HeaderSize+MaxData)
	r := bytes.NewReader(append(b, NewEmpty(KeepAliveAck).Append(nil)...))
	got, err := Read(r, buf)
	if err != nil || got.ID != CallState || !bytes.Equal(got.Data, m.Data) {
		t.Fatalf("got %v %x %v", got.ID, got.Data, err)
	}
	got, err = Read(r, buf)
	if err != nil || got.ID != KeepAliveAck || len(got.Data) != 0 {
		t.Fatalf("got %v %v", got, err)
	}
	long := binary.LittleEndian.AppendUint32(nil, MaxData+5)
	if _, err := Read(bytes.NewReader(append(long, 0, 0, 0, 0)), buf); err == nil {
		t.Error("a long message must fail")
	}
}

// TestSizes checks the data sizes of the messages that the phones read
// at fixed offsets.
func TestSizes(t *testing.T) {
	ip := netip.MustParseAddrPort("192.0.2.1:20000")
	for _, tc := range []struct {
		m    Message
		size int
	}{
		{NewRegisterAck(30 * time.Second), 20},
		{NewButtonTemplate([]Button{{1, StimLine}}), 96},
		{NewLineStat(1, "201", "Alice"), 112},
		{NewSpeedDialStat(1, "600", "Voicemail"), 68},
		{NewSoftKeyTemplate(), 652},
		{NewSoftKeySets(), 784},
		{NewCallInfo(Party{}, Party{}, Line{}, Inbound), 384},
		{NewOpenReceiveChannel(Stream{}), 168},
		{NewStartMedia(Stream{Remote: ip}, 11), 116},
		{NewStartMedia(Stream{Remote: ip}, 17), 132},
		{NewDefineTimeDate(time.Now()), 36},
		{NewServerRes("dpbx", ip), 280},
		{NewForwardStat(1), 92},
		{NewDisplayPrompt("x", 0, Line{}), 56},
	} {
		if len(tc.m.Data) != tc.size {
			t.Errorf("%#04x: %d bytes, want %d", uint32(tc.m.ID), len(tc.m.Data), tc.size)
		}
	}
}

// TestParse checks the parsers of the messages of the phone.
func TestParse(t *testing.T) {
	reg := enc(nil).str("SEP001122334455", 16).u32(0, 1)
	reg = append(reg, 192, 0, 2, 10)
	reg = append(reg.u32(7, 5, 0), 11, 0, 0, 0)
	r, err := ParseRegister(reg)
	if err != nil || r.Name != "SEP001122334455" || r.IP != netip.MustParseAddr("192.0.2.10") || r.Type != 7 || r.Version != 11 {
		t.Fatalf("register: %+v %v", r, err)
	}
	if _, err := ParseRegister([]byte("SEP")); err == nil {
		t.Error("a short register must fail")
	}

	ack := enc(nil).u32(0)
	ack = append(ack, 192, 0, 2, 10)
	ack = ack.u32(24000, 9)
	a := ParseOpenAck(ack, 11)
	if a.Status != 0 || a.Addr != netip.MustParseAddrPort("192.0.2.10:24000") || a.Ref != 9 {
		t.Errorf("ack v11: %+v", a)
	}
	ack6 := enc(nil).u32(0, 0)
	ack6 = append(ack6, 192, 0, 2, 11)
	ack6 = ack6.zero(12).u32(24002, 10)
	a = ParseOpenAck(ack6, 17)
	if a.Addr != netip.MustParseAddrPort("192.0.2.11:24002") || a.Ref != 10 {
		t.Errorf("ack v17: %+v", a)
	}

	if l := ParseHook(nil); l != (Line{}) {
		t.Errorf("empty hook: %+v", l)
	}
	k := ParseKey(enc(nil).u32(0x0f, 1, 3))
	if Digit(k.Code) != '#' || k.Instance != 1 || k.Ref != 3 {
		t.Errorf("key: %+v", k)
	}
	if Digit(5) != '5' || Digit(0x0e) != '*' || Digit(0x20) != 0 {
		t.Error("digits")
	}
	caps := ParseCapabilities(enc(nil).u32(2, CodecULaw, 40).zero(8).u32(CodecG722, 40).zero(8))
	if len(caps) != 2 || caps[0] != CodecULaw || caps[1] != CodecG722 {
		t.Errorf("caps: %v", caps)
	}
	if n := ParseEnbloc(enc(nil).str("5551234", 24)); n != "5551234" {
		t.Errorf("enbloc: %q", n)
	}
}

// TestSoftKeySets checks that each key of a set is in the template.
func TestSoftKeySets(t *testing.T) {
	for set, keys := range softKeySets {
		for _, k := range keys {
			if k != 0 && templateIndex(k) == 0 {
				t.Errorf("set %d: key %d is not in the template", set, k)
			}
		}
	}
	d := NewSoftKeySets().Data
	// The second key of the on-hook set is New Call: template index 2,
	// info index 302.
	if d[12+1] != 2 || binary.LittleEndian.Uint16(d[12+16+2:]) != 302 {
		t.Errorf("on-hook set: % x", d[12:12+48])
	}
}

// BenchmarkRead measures the parse of one message, for the read loop of
// a phone.
func BenchmarkRead(b *testing.B) {
	pkt := NewCallState(StateConnected, Line{1, 2}).Append(nil)
	buf := make([]byte, HeaderSize+MaxData)
	r := bytes.NewReader(pkt)
	b.ReportAllocs()
	for b.Loop() {
		r.Reset(pkt)
		if _, err := Read(r, buf); err != nil {
			b.Fatal(err)
		}
	}
}
