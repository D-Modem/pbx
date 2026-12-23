package sandbox

import (
	"os"
	"path/filepath"
)

// writeLimitsFor is writeLimits for the tests.
var writeLimitsFor = writeLimits

// fakeCgroups makes a cgroup v2 tree in a folder and points the package
// at it. A new cgroup folder gets the files that the kernel makes.
func fakeCgroups(t interface {
	TempDir() string
	Cleanup(func())
}, own string) string {
	root := t.TempDir()
	oldRoot, oldProc := cgroupRoot, procCgroup
	t.Cleanup(func() { cgroupRoot, procCgroup = oldRoot, oldProc })
	cgroupRoot = root
	procCgroup = filepath.Join(root, "self")
	os.WriteFile(procCgroup, []byte("0::"+own+"\n"), 0o644)
	os.MkdirAll(filepath.Join(root, own), 0o755)
	return root
}
