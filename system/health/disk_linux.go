package health

import "golang.org/x/sys/unix"

// diskUsage returns the space of the file system of a path.
func diskUsage(path string) (usage, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return usage{}, &pathError{path, err}
	}
	bs := uint64(st.Bsize)
	return usage{dev: uint64(uint32(st.Fsid.Val[0]))<<32 | uint64(uint32(st.Fsid.Val[1])), total: st.Blocks * bs, free: st.Bavail * bs}, nil
}

// clockSynced tells if NTP synchronizes the clock (adjtimex), and if
// the kernel knows it.
func clockSynced() (synced, known bool) {
	var tx unix.Timex
	state, err := unix.Adjtimex(&tx)
	if err != nil {
		return false, false
	}
	return state != unix.TIME_ERROR && tx.Status&unix.STA_UNSYNC == 0, true
}
