package srtp

import (
	"bytes"
	"testing"

	"github.com/D-Modem/pbx/protocol/rtp"
)

// packet returns a plain RTP packet with a 160-byte payload.
func packet(seq uint16) []byte {
	p := rtp.Packet{PayloadType: 0, Seq: seq, Timestamp: uint32(seq) * 160, SSRC: 7, Payload: bytes.Repeat([]byte{byte(seq)}, 160)}
	return p.Append(nil)
}

// pair returns the ciphers of the two sides of one call.
func pair(t testing.TB, suite string) (a, b *Cipher) {
	t.Helper()
	ka, kb := NewKey(), NewKey()
	var err error
	if a, err = New(suite, ka, kb); err != nil {
		t.Fatal(err)
	}
	if b, err = New(suite, kb, ka); err != nil {
		t.Fatal(err)
	}
	return a, b
}

func TestRoundTrip(t *testing.T) {
	for _, suite := range Suites {
		a, b := pair(t, suite)
		for seq := range uint16(20) {
			plain := packet(seq)
			enc, err := a.Encrypt(nil, plain)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(enc, plain[12:]) {
				t.Fatalf("%s: the payload is not encrypted", suite)
			}
			dec, err := b.Decrypt(nil, enc)
			if err != nil {
				t.Fatalf("%s: packet %d: %v", suite, seq, err)
			}
			if !bytes.Equal(dec, plain) {
				t.Fatalf("%s: packet %d changed", suite, seq)
			}
		}
	}
}

func TestRefused(t *testing.T) {
	a, b := pair(t, AESCM128SHA1_80)
	enc, _ := a.Encrypt(nil, packet(1))
	if _, err := b.Decrypt(nil, enc); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Decrypt(nil, enc); err == nil {
		t.Error("a replayed packet was accepted")
	}
	enc, _ = a.Encrypt(nil, packet(2))
	enc[20] ^= 1
	if _, err := b.Decrypt(nil, enc); err == nil {
		t.Error("a changed packet was accepted")
	}
	if _, err := b.Decrypt(nil, packet(3)); err == nil {
		t.Error("a plain packet was accepted")
	}
	if _, err := New("F8_128_HMAC_SHA1_80", NewKey(), NewKey()); err == nil {
		t.Error("an unknown suite was accepted")
	}
	if _, err := New(AESCM128SHA1_80, NewKey()[:16], NewKey()); err == nil {
		t.Error("a short key was accepted")
	}
}

// BenchmarkEncryptDecrypt measures one 20 ms G.711 packet in each
// direction.
func BenchmarkEncryptDecrypt(b *testing.B) {
	x, y := pair(b, AESCM128SHA1_80)
	enc := make([]byte, 0, 1500)
	dec := make([]byte, 0, 1500)
	plain := packet(0)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		plain[2], plain[3] = byte(i>>8), byte(i) // the sequence number
		var err error
		if enc, err = x.Encrypt(enc[:0], plain); err != nil {
			b.Fatal(err)
		}
		if dec, err = y.Decrypt(dec[:0], enc); err != nil {
			b.Fatal(err)
		}
	}
}
