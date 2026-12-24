package serial

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// speeds maps a speed in bit/s to its termios value.
var speeds = map[int]uint32{
	300: unix.B300, 600: unix.B600, 1200: unix.B1200, 2400: unix.B2400,
	4800: unix.B4800, 9600: unix.B9600, 19200: unix.B19200, 38400: unix.B38400,
	57600: unix.B57600, 115200: unix.B115200,
}

// Open opens a serial port, for example /dev/ttyUSB2, in raw mode at
// 115200 bit/s with 8 data bits, no parity and no flow control (Modem).
func Open(path string) (io.ReadWriteCloser, error) { return OpenMode(path, Modem) }

// OpenMode opens a serial port in raw mode with no flow control.
//
//   - path: for example /dev/ttyS0 or /dev/ttyUSB0.
//   - m: the speed and the format of the characters. With parity, the
//     port drops the characters that have a parity error.
func OpenMode(path string, m Mode) (io.ReadWriteCloser, error) {
	if err := m.check(); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("serial: %s: %w", path, err)
	}
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("serial: %s is not a serial port: %w", path, err)
	}
	// cfmakeraw, then the mode with the modem lines ignored.
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF | unix.INPCK | unix.IGNPAR
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB | unix.PARODD | unix.CSTOPB | unix.CRTSCTS | unix.CBAUD
	t.Cflag |= unix.CREAD | unix.CLOCAL | speeds[m.Baud]
	if m.DataBits == 7 {
		t.Cflag |= unix.CS7
		t.Iflag |= unix.ISTRIP
	} else {
		t.Cflag |= unix.CS8
	}
	if m.Parity != 'N' {
		t.Cflag |= unix.PARENB
		t.Iflag |= unix.INPCK | unix.IGNPAR // drop the bad characters
		if m.Parity == 'O' {
			t.Cflag |= unix.PARODD
		}
	}
	if m.StopBits == 2 {
		t.Cflag |= unix.CSTOPB
	}
	t.Ispeed, t.Ospeed = speeds[m.Baud], speeds[m.Baud]
	t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, t); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("serial: %s: %w", path, err)
	}
	unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIOFLUSH) // drop old data
	// os.File uses the poller, so that Close stops a blocked Read.
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}
