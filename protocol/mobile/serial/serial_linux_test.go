package serial

import (
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// pty opens a pseudo terminal and returns its master and the path of
// its slave.
func pty(t *testing.T) (*os.File, string) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skip("no /dev/ptmx:", err)
	}
	t.Cleanup(func() { m.Close() })
	fd := int(m.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Skip("unlockpt:", err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Skip("ptsname:", err)
	}
	return m, fmt.Sprintf("/dev/pts/%d", n)
}

// TestOpen opens a pseudo terminal in raw mode and checks that bytes
// go through with no change: no CR to LF and no echo.
func TestOpen(t *testing.T) {
	m, path := pty(t)
	p, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Write([]byte("AT\r\n\x1a")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(p, buf); err != nil || string(buf) != "AT\r\n\x1a" {
		t.Fatalf("%q %v", buf, err)
	}
	if _, err := p.Write([]byte("OK\r")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(m, buf[:3]); err != nil || string(buf[:3]) != "OK\r" {
		t.Fatalf("%q %v", buf[:3], err)
	}
	// Close stops a blocked Read: a call ends while its audio reads.
	done := make(chan error, 1)
	go func() { _, err := p.Read(buf); done <- err }()
	time.Sleep(20 * time.Millisecond)
	p.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Read after Close gave no error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not stop Read")
	}
	if _, err := Open("/dev/null"); err == nil {
		t.Fatal("/dev/null is a serial port")
	}
}

// TestOpenMode opens a pseudo terminal with 7 data bits and checks
// that the port removes the eighth bit.
func TestOpenMode(t *testing.T) {
	m, path := pty(t)
	mode, err := ParseMode("7E2", 9600)
	if err != nil {
		t.Fatal(err)
	}
	p, err := OpenMode(path, mode)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := m.Write([]byte{0xc1, 0x05}); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(p, buf); err != nil || buf[0] != 'A' || buf[1] != 0x05 {
		t.Fatalf("%q %v", buf, err)
	}
	for _, bad := range []struct {
		f string
		b int
	}{{"7E", 9600}, {"9N1", 9600}, {"8X1", 9600}, {"8N3", 9600}, {"8N1", 1000}} {
		if _, err := ParseMode(bad.f, bad.b); err == nil {
			t.Errorf("ParseMode(%q, %d) gave no error", bad.f, bad.b)
		}
	}
}
