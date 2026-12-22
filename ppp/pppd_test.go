package ppp

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// pipeRW joins the output and the input of a program into one stream.
type pipeRW struct {
	io.Reader
	io.Writer
}

// TestPPPD connects the Linux pppd as a client to the D-PBX server.
// pppd brings up a ppp interface, so the test sends a ping to the
// address of the client and the kernel of the client answers. It needs
// root, the ppp package and the ppp_generic kernel module. The PPP
// workflow runs it.
func TestPPPD(t *testing.T) {
	if os.Getenv("DPBX_TEST_PPPD") == "" {
		t.Skip("set DPBX_TEST_PPPD=1 to run pppd (it needs root and ppp_generic)")
	}
	for _, auth := range []string{AuthPAP, AuthCHAP} {
		t.Run(auth, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var log strings.Builder
			cmd := exec.CommandContext(ctx, "pppd", "notty", "nodetach", "noauth", "local",
				"user", "bbsuser", "password", "letmein", "usepeerdns", "noipdefault", "nodefaultroute",
				"noccp", "novj", "debug", "logfd", "2")
			cmd.Stderr = &log
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cmd.Wait()
				if t.Failed() {
					t.Logf("pppd log:\n%s", log.String())
				}
			}()

			lctx, stop := context.WithCancel(ctx)
			cfg := serverConfig(auth)
			e := ends{up: make(chan *Link, 1), err: make(chan error, 1)}
			cfg.OnUp = func(l *Link) { e.up <- l }
			go func() { e.err <- Serve(lctx, pipeRW{out, in}, cfg) }()
			l := waitUp(t, e)
			if l.User() != "bbsuser" {
				t.Errorf("user %q, want bbsuser", l.User())
			}

			// A ping from the server address to the client address. pppd
			// sets up ppp0 after IPCP opens, so the first pings can be
			// lost: send one every 200 ms until a reply comes.
			replies := make(chan struct{})
			go func() {
				for {
					p, err := l.ReadPacket(ctx)
					if err != nil {
						return
					}
					if len(p) >= 28 && p[9] == 1 && p[20] == 0 && binary.BigEndian.Uint16(p[26:]) == 7 {
						close(replies) // an echo reply with our sequence number
						return
					}
				}
			}()
			for got := false; !got; {
				if err := l.WritePacket(icmpEcho(serverIP.As4(), clientIP.As4(), 7)); err != nil {
					t.Fatal(err)
				}
				select {
				case <-replies:
					got = true
				case <-time.After(200 * time.Millisecond):
				case <-ctx.Done():
					t.Fatal("no ping reply")
				}
			}

			stop() // hang up: pppd must end
			if err := waitErr(t, e); err != nil {
				t.Errorf("Serve: %v", err)
			}
			in.Close()
		})
	}
}

// icmpEcho returns an IPv4 packet with an ICMP echo request.
//
//   - src, dst: the addresses.
//   - seq: the sequence number of the request.
func icmpEcho(src, dst [4]byte, seq uint16) []byte {
	p := make([]byte, 28+8)
	p[0], p[8], p[9] = 0x45, 64, 1 // version and header length, TTL, ICMP
	binary.BigEndian.PutUint16(p[2:], uint16(len(p)))
	copy(p[12:], src[:])
	copy(p[16:], dst[:])
	binary.BigEndian.PutUint16(p[10:], checksum(p[:20]))
	icmp := p[20:]
	icmp[0] = 8 // echo request
	binary.BigEndian.PutUint16(icmp[4:], 0xd0d0)
	binary.BigEndian.PutUint16(icmp[6:], seq)
	copy(icmp[8:], "D-PBX ok")
	binary.BigEndian.PutUint16(icmp[2:], checksum(icmp))
	return p
}

// TestICMPEcho checks the checksums of the test ping.
func TestICMPEcho(t *testing.T) {
	p := icmpEcho(serverIP.As4(), clientIP.As4(), 1)
	if checksum(p[:20]) != 0 || checksum(p[20:]) != 0 {
		t.Fatal("a checksum is not correct")
	}
}

// checksum returns the Internet checksum of b (RFC 1071).
func checksum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum > 0xffff {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}
