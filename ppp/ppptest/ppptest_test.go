package ppptest

import "testing"

// TestICMPEcho checks the checksums of the request.
func TestICMPEcho(t *testing.T) {
	p := ICMPEcho([4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}, 1)
	if Checksum(p[:20]) != 0 || Checksum(p[20:]) != 0 {
		t.Fatal("a checksum is not correct")
	}
	if IsEchoReply(p, 1) {
		t.Fatal("a request is a reply")
	}
}
