package console

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// UptimeRecord keeps the longest uptime of the machine in a file, over
// the boots, as "uptimed" does. The status screen and the message of the
// day add "(!)" to an uptime that is longer than the record of all the
// previous boots.
//
// The file has one line: the record in seconds, the boot ID of the
// record, and the best uptime of the other boots in seconds.
type UptimeRecord struct {
	Path string // for example "/var/lib/dpbx/uptime-record"
	// BootID returns the ID of this boot. nil: the kernel ID in
	// /proc/sys/kernel/random/boot_id.
	BootID func() string
}

// Check stores the uptime if it is a new record, and reports whether it
// is longer than the uptime of each previous boot. With no previous boot
// on record, it reports false.
//
//   - up: the uptime of this boot.
func (r *UptimeRecord) Check(up time.Duration) bool {
	if r == nil || r.Path == "" {
		return false
	}
	boot := r.bootID()
	var best, prev int64
	var bestBoot string
	if b, err := os.ReadFile(r.Path); err == nil {
		fmt.Sscan(string(b), &best, &bestBoot, &prev)
	}
	secs := int64(up / time.Second)
	switch {
	case bestBoot != boot && secs > best:
		// This boot takes the record from another boot.
		prev, best, bestBoot = best, secs, boot
		r.save(best, bestBoot, prev)
	case bestBoot == boot && secs >= best+60:
		// This boot holds the record: write it once a minute.
		best = secs
		r.save(best, bestBoot, prev)
	}
	return bestBoot == boot && prev > 0 && secs > prev
}

// save writes the record file. An error (for example a user that is not
// root) keeps the old file: the record is only a hint.
//
//   - best: the record in seconds.
//   - boot: the boot ID of the record.
//   - prev: the best uptime of the other boots in seconds.
func (r *UptimeRecord) save(best int64, boot string, prev int64) {
	tmp := r.Path + ".tmp"
	if os.MkdirAll(filepath.Dir(r.Path), 0o755) != nil ||
		os.WriteFile(tmp, fmt.Appendf(nil, "%d %s %d\n", best, boot, prev), 0o644) != nil {
		return
	}
	os.Rename(tmp, r.Path)
}

// bootID returns the ID of this boot.
func (r *UptimeRecord) bootID() string {
	if r.BootID != nil {
		return r.BootID()
	}
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if id := strings.TrimSpace(string(b)); id != "" {
		return id
	}
	return "-"
}
