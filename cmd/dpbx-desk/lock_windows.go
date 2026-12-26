package main

import (
	"encoding/binary"
	"syscall"
	"unsafe"
)

// The functions of wtsapi32.dll.
var (
	wtsapi        = syscall.NewLazyDLL("wtsapi32.dll")
	wtsQuery      = wtsapi.NewProc("WTSQuerySessionInformationW")
	wtsFreeMemory = wtsapi.NewProc("WTSFreeMemory")
)

// The values of the Windows API.
const (
	wtsCurrentSession = 0xFFFFFFFF // WTS_CURRENT_SESSION
	wtsSessionInfoEx  = 25         // WTSSessionInfoEx
	wtsSessionLock    = 0          // WTS_SESSIONSTATE_LOCK
	flagsOffset       = 16         // WTSINFOEXW.Data.WTSInfoExLevel1.SessionFlags
)

// screenLocked tells if the session is locked: the SessionFlags of
// WTSSessionInfoEx (Windows 8 and later).
func screenLocked() (bool, error) {
	var buf *byte
	var n uint32
	r, _, err := wtsQuery.Call(0, wtsCurrentSession, wtsSessionInfoEx, uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return false, err
	}
	defer wtsFreeMemory.Call(uintptr(unsafe.Pointer(buf)))
	if n < flagsOffset+4 {
		return false, errNoLock
	}
	b := unsafe.Slice(buf, n)
	return int32(binary.LittleEndian.Uint32(b[flagsOffset:])) == wtsSessionLock, nil
}
