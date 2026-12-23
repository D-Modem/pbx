package iax

import (
	"bytes"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// TestFullFrame encodes and decodes a full frame with a large subclass.
func TestFullFrame(t *testing.T) {
	ies := IEs{}.AddU16(IEVersion, 2).AddStr(IECalledNumber, "600").AddFormats(IEFormat, FormatG722)
	in := Full{Src: 0x1234, Dst: 0x7fff, Retrans: true, TS: 123456, OSeq: 3, ISeq: 7, Type: TypeIAX, Sub: CmdNew, Data: ies.Append(nil)}
	pkt := in.Append(nil)
	if !IsFull(pkt) {
		t.Fatal("not a full frame")
	}
	out, err := ParseFull(pkt)
	if err != nil {
		t.Fatal(err)
	}
	if out.Src != in.Src || out.Dst != in.Dst || !out.Retrans || out.TS != in.TS || out.OSeq != 3 || out.ISeq != 7 || out.Sub != CmdNew {
		t.Fatalf("got %+v, want %+v", out, in)
	}
	got, err := ParseIEs(out.Data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Str(IECalledNumber) != "600" || got.Uint(IEVersion) != 2 || got.Formats(IEFormat) != FormatG722 {
		t.Fatalf("IEs %+v", got)
	}

	v := Full{Type: TypeVoice, Sub: FormatG722}.Append(nil)
	if v[11] != 0x8c {
		t.Errorf("G.722 subclass byte %#x, want 0x8c", v[11])
	}
	if f, _ := ParseFull(v); f.Sub != FormatG722 {
		t.Errorf("G.722 subclass %#x", f.Sub)
	}
}

// TestMiniFrame encodes and decodes a mini frame.
func TestMiniFrame(t *testing.T) {
	pkt := Mini{Src: 5, TS: 0xabcd, Data: []byte{1, 2, 3}}.Append(nil)
	if IsFull(pkt) {
		t.Fatal("a mini frame looks full")
	}
	m, err := ParseMini(pkt)
	if err != nil || m.Src != 5 || m.TS != 0xabcd || !bytes.Equal(m.Data, []byte{1, 2, 3}) {
		t.Fatalf("got %+v %v", m, err)
	}
	if _, err := ParseFull(pkt); err == nil {
		t.Error("ParseFull accepted a mini frame")
	}
}

// TestBadIEs checks that a cut element is an error.
func TestBadIEs(t *testing.T) {
	if _, err := ParseIEs([]byte{IECalledNumber, 5, '6'}); err == nil {
		t.Fatal("no error")
	}
}

// TestMD5 checks the result against the example of the method.
func TestMD5(t *testing.T) {
	// MD5("12345" + "secret").
	r := MD5Result("12345", "secret")
	if r != "d6bf7523a8407696bb9448d0d0fecca8" {
		t.Fatalf("MD5 result %s", r)
	}
	if !CheckMD5("12345", "secret", strings.ToUpper(r)) || CheckMD5("12345", "other", r) {
		t.Fatal("check failed")
	}
}

// TestTokens checks the call tokens: the address and the age.
func TestTokens(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	tk := NewTokens()
	tk.now = func() time.Time { return now }
	a := netip.MustParseAddrPort("192.0.2.1:4569")
	tok := tk.Make(a)
	if !tk.Check(tok, a) {
		t.Fatal("valid token refused")
	}
	if tk.Check(tok, netip.MustParseAddrPort("192.0.2.2:4569")) {
		t.Fatal("token of another address accepted")
	}
	now = now.Add(TokenLife + time.Second)
	if tk.Check(tok, a) {
		t.Fatal("old token accepted")
	}
}

// TestChoose checks the format choice.
func TestChoose(t *testing.T) {
	prefer := []media.Codec{media.CodecPCMU, media.CodecPCMA, media.CodecG722}
	if f := Choose(FormatALaw, FormatALaw|FormatULaw, prefer); f != FormatALaw {
		t.Errorf("got %#x, want the wanted A-law", f)
	}
	if f := Choose(FormatGSM, FormatGSM|FormatG722, prefer); f != FormatG722 {
		t.Errorf("got %#x, want G.722", f)
	}
	if f := Choose(FormatGSM, FormatGSM, prefer); f != 0 {
		t.Errorf("got %#x, want none", f)
	}
}

// BenchmarkMini measures the encoding and decoding of a voice frame.
func BenchmarkMini(b *testing.B) {
	payload := make([]byte, 160)
	buf := make([]byte, 0, 200)
	b.ReportAllocs()
	for i := range b.N {
		pkt := Mini{Src: 1, TS: uint16(i), Data: payload}.Append(buf[:0])
		if _, err := ParseMini(pkt); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkNew measures the decoding of a NEW frame and its elements.
func BenchmarkNew(b *testing.B) {
	ies := IEs{}.AddU16(IEVersion, 2).AddStr(IECalledNumber, "15551234567").AddStr(IECallingNumber, "201").
		AddStr(IEUsername, "trunk").AddFormats(IEFormat, FormatULaw).AddFormats(IECapability, FormatULaw|FormatALaw)
	pkt := Full{Src: 1, Type: TypeIAX, Sub: CmdNew, Data: ies.Append(nil)}.Append(nil)
	b.ReportAllocs()
	for range b.N {
		f, _ := ParseFull(pkt)
		if _, err := ParseIEs(f.Data); err != nil {
			b.Fatal(err)
		}
	}
}
