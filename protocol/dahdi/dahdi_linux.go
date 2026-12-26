//go:build linux && (amd64 || arm64 || 386 || arm || riscv64)

package dahdi

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"syscall"
	"unsafe"

	"github.com/D-Modem/pbx/media"
	"golang.org/x/sys/unix"
)

// The ioctl requests of DAHDI (dahdi/user.h), for the architectures
// where _IOW is 1<<30 and _IOR is 2<<30.
const (
	ioctlSetBlockSize = 0x4004da01 // DAHDI_SET_BLOCKSIZE
	ioctlHook         = 0x4004da07 // DAHDI_HOOK
	ioctlGetEvent     = 0x8004da08 // DAHDI_GETEVENT
	ioctlAudioMode    = 0x4004da20 // DAHDI_AUDIOMODE
	ioctlSpecify      = 0x4004da26 // DAHDI_SPECIFY
	ioctlSetLaw       = 0x4004da27 // DAHDI_SETLAW
	ioctlSetCadence   = 0x4040da2a // DAHDI_SETCADENCE: 16 ints
	ioctlOnHookXfer   = 0x4004da33 // DAHDI_ONHOOKTRANSFER
	ioctlVMWI         = 0xc004da5e // DAHDI_VMWI
	ioctlGetRxBits    = 0x8004da2b // DAHDI_GETRXBITS
	ioctlSetTxBits    = 0x4004da2b // DAHDI_SETTXBITS
	errnoELAST        = 500        // the driver has an event for the channel
	lawULaw           = 1
	lawALaw           = 2
)

// device is the file that gives access to any channel.
const device = "/dev/dahdi/channel"

// chanFile is an open DAHDI channel.
type chanFile struct {
	f   *os.File
	n   int
	log *slog.Logger
	// onEvent takes the signal events of the channel; nil logs them.
	onEvent func(v int)
}

// open opens a DAHDI channel by its number.
func open(n int, log *slog.Logger) (*chanFile, error) {
	fd, err := unix.Open(device, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("dahdi: %s: %w", device, err)
	}
	if err := unix.IoctlSetPointerInt(fd, ioctlSpecify, n); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("dahdi: channel %d: %w", n, err)
	}
	if log == nil {
		log = slog.Default()
	}
	return &chanFile{f: os.NewFile(uintptr(fd), fmt.Sprintf("dahdi-%d", n)), n: n, log: log}, nil
}

// ioctl sets an integer setting of the channel.
func (c *chanFile) ioctl(req uint, v int) error {
	rc, err := c.f.SyscallConn()
	if err != nil {
		return err
	}
	var ierr error
	if err := rc.Control(func(fd uintptr) { ierr = unix.IoctlSetPointerInt(int(fd), req, v) }); err != nil {
		return err
	}
	return ierr
}

// event reads the pending event of the channel and gives it to
// onEvent, or to the log.
func (c *chanFile) event() {
	rc, err := c.f.SyscallConn()
	if err != nil {
		return
	}
	rc.Control(func(fd uintptr) {
		ev, err := unix.IoctlGetInt(int(fd), ioctlGetEvent)
		switch {
		case err != nil:
		case c.onEvent != nil:
			c.onEvent(ev)
		default:
			c.log.Info("dahdi: event", "channel", c.n, "event", ev)
		}
	})
}

// hook does a hook operation (fxsFile).
func (c *chanFile) hook(op HookOp) error { return c.ioctl(ioctlHook, int(op)) }

// cadence sets the ring cadence (fxsFile).
func (c *chanFile) cadence(raw *[MaxCadence]int32) error {
	rc, err := c.f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = unix.Syscall(unix.SYS_IOCTL, fd, ioctlSetCadence, uintptr(unsafe.Pointer(raw)))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

// onHookTransfer allows audio on hook for ms milliseconds (fxsFile).
func (c *chanFile) onHookTransfer(ms int) error { return c.ioctl(ioctlOnHookXfer, ms) }

// vmwi sets the message waiting lamp (fxsFile).
func (c *chanFile) vmwi(n int) error { return c.ioctl(ioctlVMWI, n) }

// setTxBits sets the sent ABCD bits (casFile).
func (c *chanFile) setTxBits(abcd int) error { return c.ioctl(ioctlSetTxBits, abcd) }

// rxBits reads the received ABCD bits (casFile).
func (c *chanFile) rxBits() (int, error) {
	rc, err := c.f.SyscallConn()
	if err != nil {
		return 0, err
	}
	var v int
	var ierr error
	if err := rc.Control(func(fd uintptr) { v, ierr = unix.IoctlGetInt(int(fd), ioctlGetRxBits) }); err != nil {
		return 0, err
	}
	return v, ierr
}

// Read reads one block or one frame. It takes the events that the
// driver reports.
func (c *chanFile) Read(b []byte) (int, error) {
	for {
		n, err := c.f.Read(b)
		if errors.Is(err, syscall.Errno(errnoELAST)) {
			c.event()
			continue
		}
		return n, err
	}
}

// Write writes one block or one frame.
func (c *chanFile) Write(b []byte) error {
	for {
		_, err := c.f.Write(b)
		if errors.Is(err, syscall.Errno(errnoELAST)) {
			c.event()
			continue
		}
		return err
	}
}

// Close closes the channel.
func (c *chanFile) Close() error { return c.f.Close() }

// OpenD opens a D channel. The channel must have the hardhdlc
// signalling in /etc/dahdi/system.conf.
func OpenD(n int, log *slog.Logger) (*DChannel, error) {
	c, err := open(n, log)
	if err != nil {
		return nil, err
	}
	return &DChannel{f: c}, nil
}

// OpenFXS opens an analog port that gives a phone a line. The channel
// must have the fxoks (or fxols) signalling in /etc/dahdi/system.conf:
// an FXS port uses FXO signalling.
//
//   - ulaw: true for µ-law, false for A-law.
func OpenFXS(n int, ulaw bool, log *slog.Logger) (*FXS, error) {
	c, err := open(n, log)
	if err != nil {
		return nil, err
	}
	law, format := lawALaw, media.G711a20
	if ulaw {
		law, format = lawULaw, media.G711u20
	}
	for _, s := range []struct {
		req uint
		v   int
	}{{ioctlSetBlockSize, BlockSize}, {ioctlSetLaw, law}, {ioctlAudioMode, 1}} {
		if err := c.ioctl(s.req, s.v); err != nil {
			c.Close()
			return nil, fmt.Errorf("dahdi: channel %d: ioctl 0x%x: %w", n, s.req, err)
		}
	}
	p := newFXS(c, format)
	c.onEvent = p.event
	return p, nil
}

// OpenCAS opens a timeslot with channel associated signalling, for
// R2. The channel must have the cas signalling in
// /etc/dahdi/system.conf.
//
//   - ulaw: true for µ-law, false for A-law.
func OpenCAS(n int, ulaw bool, log *slog.Logger) (*CAS, error) {
	b, err := OpenB(n, ulaw, false, log)
	if err != nil {
		return nil, err
	}
	c := b.f.(*chanFile)
	p := newCAS(c, b.format)
	c.onEvent = p.event
	return p, nil
}

// OpenB opens a B channel for G.711 audio in 20 ms blocks.
//
//   - ulaw: true for µ-law, false for A-law.
//   - data: true for a data call: the channel turns off the echo
//     canceller and the gain, so that the bits go through unchanged.
func OpenB(n int, ulaw, data bool, log *slog.Logger) (*BChannel, error) {
	c, err := open(n, log)
	if err != nil {
		return nil, err
	}
	law, format := lawALaw, media.G711a20
	if ulaw {
		law, format = lawULaw, media.G711u20
	}
	audio := 1
	if data {
		audio = 0
	}
	for _, s := range []struct {
		req uint
		v   int
	}{{ioctlSetBlockSize, BlockSize}, {ioctlSetLaw, law}, {ioctlAudioMode, audio}} {
		if err := c.ioctl(s.req, s.v); err != nil {
			c.Close()
			return nil, fmt.Errorf("dahdi: channel %d: ioctl 0x%x: %w", n, s.req, err)
		}
	}
	return &BChannel{f: c, format: format}, nil
}
