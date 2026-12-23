package provision

import (
	"context"
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"
)

// startTFTP starts a TFTP server for a fixture on a free local port.
func startTFTP(t *testing.T, f *fixture) *net.UDPAddr {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	tf := NewTFTP(f.srv, conn)
	tf.timeout = 100 * time.Millisecond
	done := make(chan error, 1)
	go func() { done <- tf.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return conn.LocalAddr().(*net.UDPAddr)
}

// tftpGet reads a file. It drops the first DATA packet without an ACK
// if dropFirst, to test the retransmission.
func tftpGet(t *testing.T, srv *net.UDPAddr, file, mode string, opts []string, dropFirst bool) (string, map[string]string, string) {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	req := []byte{0, tftpRRQ}
	for _, s := range append([]string{file, mode}, opts...) {
		req = append(append(req, s...), 0)
	}
	if _, err := c.WriteToUDP(req, srv); err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	oack := map[string]string{}
	blksize, want := 512, uint16(1)
	buf := make([]byte, 2000)
	for {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, from, err := c.ReadFromUDP(buf)
		if err != nil {
			t.Fatal(err)
		}
		ack := func(b uint16) {
			a := []byte{0, tftpACK, 0, 0}
			binary.BigEndian.PutUint16(a[2:], b)
			_, _ = c.WriteToUDP(a, from)
		}
		switch binary.BigEndian.Uint16(buf) {
		case tftpERROR:
			return "", nil, string(buf[4 : n-1])
		case tftpOACK:
			parts := strings.Split(string(buf[2:n]), "\x00")
			for i := 0; i+1 < len(parts); i += 2 {
				oack[parts[i]] = parts[i+1]
			}
			if v, ok := oack["blksize"]; ok {
				blksize = atoi(v)
			}
			ack(0)
		case tftpDATA:
			b := binary.BigEndian.Uint16(buf[2:])
			if dropFirst {
				dropFirst = false
				continue
			}
			if b == want {
				body.Write(buf[4:n])
				want++
			}
			ack(b)
			if n-4 < blksize {
				return body.String(), oack, ""
			}
		}
	}
}

// atoi is strconv.Atoi with no error, for the test.
func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func TestTFTP(t *testing.T) {
	f := newFixture(t)
	f.dev.TFTPSecrets = true
	if err := f.s.UpdateDevice(context.Background(), f.tenant, f.dev); err != nil {
		t.Fatal(err)
	}
	srv := startTFTP(t, f)

	body, _, errMsg := tftpGet(t, srv, "cfg000b82123456.xml", "octet", nil, false)
	if errMsg != "" || !strings.Contains(body, "<P4120>s3cret-201</P4120>") || !strings.HasSuffix(body, "</gs_provision>\n") {
		t.Fatalf("octet: %q\n%s", errMsg, body)
	}

	// Small blocks, the size, a lost packet and a leading slash.
	small, oack, errMsg := tftpGet(t, srv, "/cfg000b82123456.xml", "octet", []string{"blksize", "64", "tsize", "0", "foo", "1"}, true)
	if errMsg != "" || small != body || oack["blksize"] != "64" || atoi(oack["tsize"]) != len(body) || oack["foo"] != "" {
		t.Fatalf("options: %q %v", errMsg, oack)
	}

	if text, _, _ := tftpGet(t, srv, "cfg000b82123456.xml", "netascii", nil, false); text != strings.ReplaceAll(body, "\n", "\r\n") {
		t.Error("netascii")
	}
	if _, _, errMsg := tftpGet(t, srv, "cfg000b82ffffff.xml", "octet", nil, false); errMsg != "file not found" {
		t.Errorf("unknown: %q", errMsg)
	}
}

func TestTFTPWrite(t *testing.T) {
	srv := startTFTP(t, newFixture(t))
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.WriteToUDP([]byte("\x00\x02x\x00octet\x00"), srv)
	buf := make([]byte, 100)
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := c.ReadFromUDP(buf)
	if err != nil || binary.BigEndian.Uint16(buf) != tftpERROR || binary.BigEndian.Uint16(buf[2:]) != tftpErrAccess {
		t.Fatalf("WRQ answer %q, %v", buf[:n], err)
	}
}

func TestNetascii(t *testing.T) {
	if got := string(toNetascii([]byte("a\nb\r\nc\rd"))); got != "a\r\nb\r\nc\r\x00d" {
		t.Errorf("%q", got)
	}
}
