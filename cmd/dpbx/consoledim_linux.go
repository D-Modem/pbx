package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The ioctls of the color map of the Linux console (linux/kd.h): 16
// colors of 3 bytes, red, green and blue.
const (
	gioCmap = 0x4B70
	pioCmap = 0x4B71
)

// dimLevel is the brightness of a dim console, in percent.
const dimLevel = 25

// consoleDimmer returns a function that dims the colors of the Linux
// console on a terminal, and sets them back. The function changes the
// palette, so the screen keeps its look at a lower brightness. It
// returns nil when the terminal is not a Linux console, for example an
// SSH session: then the console draws a gray screen.
//
//   - f: the terminal, usually standard output on tty1.
func consoleDimmer(f *os.File) func(on bool) {
	fd := f.Fd()
	var bright [48]byte
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, fd, gioCmap, uintptr(unsafe.Pointer(&bright[0]))); e != 0 {
		return nil
	}
	return func(on bool) {
		cmap := bright
		if on {
			for i := range cmap {
				cmap[i] = byte(int(cmap[i]) * dimLevel / 100)
			}
		}
		unix.Syscall(unix.SYS_IOCTL, fd, pioCmap, uintptr(unsafe.Pointer(&cmap[0])))
	}
}
