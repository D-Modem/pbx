package pdu

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

// TestAlphabet checks the size of the default alphabet.
func TestAlphabet(t *testing.T) {
	if n := len(basicRunes); n != 128 {
		t.Fatalf("%d characters", n)
	}
	if basicRunes['A'] != 'A' || basicRunes[0] != '@' || basicRunes[0x7f] != 'à' {
		t.Fatal("the table is not in order")
	}
}

// TestDecodeDeliver reads a known SMS-DELIVER.
func TestDecodeDeliver(t *testing.T) {
	m, err := Decode("07911326040000F0040B911346610089F60000208062917314080CC8F71D14969741F977FD07")
	if err != nil {
		t.Fatal(err)
	}
	if m.Type != TypeDeliver || m.From != "+31641600986" || m.Text != "How are you?" ||
		m.Time.Format(time.DateTime) != "2002-08-26 19:37:41" {
		t.Fatalf("%+v", m)
	}
	if m.Total != 1 || m.Seq != 1 {
		t.Fatalf("parts %d/%d", m.Seq, m.Total)
	}
}

// TestEncodeSubmit compares a short message with a known PDU.
func TestEncodeSubmit(t *testing.T) {
	parts, err := Encode("+46708251358", "hellohello", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 1 || parts[0].Hex != "0001000B916407281553F800000AE8329BFD4697D9EC37" || parts[0].Len != 22 {
		t.Fatalf("%+v", parts)
	}
	if _, err := Encode("+1555abc", "x", 0); err == nil {
		t.Fatal("a bad number is accepted")
	}
}

// deliver turns an SMS-SUBMIT of Encode into an SMS-DELIVER from
// +15551234, so that Decode reads it.
func deliver(t *testing.T, p Part) string {
	t.Helper()
	b, _ := hex.DecodeString(p.Hex)
	first := b[1]&0x40 | 0x04 // UDHI, no more messages
	da := b[3:]
	daLen := 2 + (int(da[0])+1)/2
	rest := da[daLen:] // PID, DCS, UDL, UD
	out := []byte{0x00, first, 0x08, 0x91, 0x51, 0x55, 0x21, 0x43}
	out = append(out, rest[:2]...)
	out = append(out, 0x62, 0x21, 0x32, 0x01, 0x00, 0x00, 0x00) // 2026-12-23 10:00:00
	out = append(out, rest[2:]...)
	return hex.EncodeToString(out)
}

// TestRoundTrip sends texts through Encode and Decode: short, long, with
// the extension table, and UCS-2 with surrogate pairs.
func TestRoundTrip(t *testing.T) {
	for _, c := range []struct {
		name, body string
		parts      int
	}{
		{"short", "Hello {world} €5", 1},
		{"long", strings.Repeat("0123456789", 40), 3},
		{"escape at the cut", strings.Repeat("a", 152) + "€" + strings.Repeat("b", 10), 2},
		{"ucs2", "Привет, мир", 1},
		{"ucs2 long", strings.Repeat("日本語", 30), 2},
		{"surrogate at the cut", strings.Repeat("x", 67) + "😀" + "ü日", 2},
	} {
		parts, err := Encode("+15559876", c.body, 7)
		if err != nil {
			t.Fatal(err)
		}
		if len(parts) != c.parts {
			t.Errorf("%s: %d parts, want %d", c.name, len(parts), c.parts)
		}
		var got strings.Builder
		for i, p := range parts {
			m, err := Decode(deliver(t, p))
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			if m.From != "+15551234" {
				t.Fatalf("%s: from %q", c.name, m.From)
			}
			if len(parts) > 1 && (m.Ref != 7 || m.Total != len(parts) || m.Seq != i+1) {
				t.Fatalf("%s: part %d is %d/%d ref %d", c.name, i, m.Seq, m.Total, m.Ref)
			}
			got.WriteString(m.Text)
		}
		if got.String() != c.body {
			t.Errorf("%s: %q", c.name, got.String())
		}
	}
}

// TestAlphanumeric reads a sender name in 7-bit text.
func TestAlphanumeric(t *testing.T) {
	// "BANK" is 4 septets: 28 bits, 7 semi-octets.
	addr := append([]byte{0x07, 0xd0}, pack(septets("BANK"), 0)...)
	pdu := append([]byte{0x00, 0x04}, addr...)
	pdu = append(pdu, 0x00, 0x00, 0x62, 0x21, 0x32, 0x01, 0x00, 0x00, 0x00, 0x02)
	pdu = append(pdu, pack(septets("hi"), 0)...)
	m, err := Decode(hex.EncodeToString(pdu))
	if err != nil || m.From != "BANK" || m.Text != "hi" {
		t.Fatalf("%+v %v", m, err)
	}
}

// TestZone reads the time zone of the service centre: +2 hours is 8
// quarters, in swapped digits.
func TestZone(t *testing.T) {
	ts := timestamp([]byte{0x62, 0x21, 0x32, 0x01, 0x00, 0x00, 0x80})
	if _, off := ts.Zone(); off != 2*3600 {
		t.Fatalf("offset %d", off)
	}
	ts = timestamp([]byte{0x62, 0x21, 0x32, 0x01, 0x00, 0x00, 0x0a}) // the sign bit and tens digit 2: -5 hours
	if _, off := ts.Zone(); off != -20*15*60 {
		t.Fatalf("negative offset %d", off)
	}
}

// TestBadPDU checks that short PDUs give ErrPDU.
func TestBadPDU(t *testing.T) {
	for _, s := range []string{"", "zz", "07911326040000F004", "0004"} {
		if _, err := Decode(s); err == nil {
			t.Errorf("%q is accepted", s)
		}
	}
}

// TestUSSD checks the USSD text forms.
func TestUSSD(t *testing.T) {
	if got := USSDRequest("*100#", true); got != "AA180C3602" {
		t.Errorf("packed request %q", got)
	}
	if got := USSDText("AA180C3602", 15, true); got != "*100#" {
		t.Errorf("packed text %q", got)
	}
	if got := USSDText("00420061006C0061006E00630065", 72, false); got != "Balance" {
		t.Errorf("ucs2 text %q", got)
	}
	if got := USSDText("Your balance is 5.00", 15, false); got != "Your balance is 5.00" {
		t.Errorf("plain text %q", got)
	}
	// Seven septets get a CR, which the decoder removes.
	if got := USSDText(USSDRequest("*123*1#", true), 15, true); got != "*123*1#" {
		t.Errorf("seven septets %q", got)
	}
}

func BenchmarkDecode(b *testing.B) {
	for b.Loop() {
		Decode("07911326040000F0040B911346610089F60000208062917314080CC8F71D14969741F977FD07")
	}
}

func BenchmarkEncode(b *testing.B) {
	for b.Loop() {
		Encode("+46708251358", "hellohello", 0)
	}
}
