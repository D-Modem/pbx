package installer

import (
	"slices"
	"testing"
)

// TestRootInMemory checks the root file system of a live and of an
// installed system.
func TestRootInMemory(t *testing.T) {
	for mounts, want := range map[string]bool{
		"rootfs / rootfs rw 0 0\ntmpfs / tmpfs rw,relatime 0 0\n/dev/sr0 /media/cdrom iso9660 ro 0 0": true,
		"/dev/sda3 / ext4 rw,relatime 0 0\n/dev/sda1 /boot vfat rw 0 0":                               false,
		"/dev/mapper/vg0-root / xfs rw 0 0":                                                           false,
		"":                                                                                            false,
	} {
		if got := RootInMemory(mounts); got != want {
			t.Errorf("%q: %v, want %v", mounts, got, want)
		}
	}
}

// TestNoSetupOnSystem checks that a new system never gets dpbx-setup.
func TestNoSetupOnSystem(t *testing.T) {
	e := &Engine{Plan: &Plan{Boot: BootUEFI}, Base: []string{"alpine-base", "dpbx-setup", "dpbx"}}
	if pk := e.packages(); slices.Contains(pk, "dpbx-setup") {
		t.Errorf("packages() = %v", pk)
	}
}
