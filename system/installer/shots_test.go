package installer

import (
	"os"
	"path/filepath"
	"testing"
)

// TestScreenshots writes the wizard screens of the docs as HTML pages in
// the D-PBX palette, when DPBX_SHOTS names a folder. scripts/screenshots
// /console.js turns them into the PNG files of docs/images.
func TestScreenshots(t *testing.T) {
	dir := os.Getenv("DPBX_SHOTS")
	if dir == "" {
		t.Skip("DPBX_SHOTS is not set")
	}
	h := newHarness(t, NewPlan(BootUEFI, "stable"), false, false)
	h.s.Do(func(w *Wizard) { w.Live.Version = "1.0"; w.SetTerminals(2) })
	shot := func(name string) {
		h.s.Do(func(w *Wizard) {
			f, err := os.Create(filepath.Join(dir, name+".html"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := h.s.Screen(80, 24).HTML(f, Palette); err != nil {
				t.Fatal(err)
			}
		})
	}
	h.expect("Keyboard configuration")
	h.keys("{Enter}")
	h.expect("Choose the type of installation")
	h.keys("{Enter}")
	h.expect("Network configuration")
	h.keys("{Enter}")
	h.expect("Proxy configuration")
	h.keys("{Enter}")
	h.expect("Alpine archive mirror configuration")
	h.keys("{Enter}")
	h.expect("Time zone")
	h.keys("{Enter}")
	h.expect("Guided storage configuration")
	h.keys("{Tab}{Right}{Tab}{Right}{Tab}secret-pass{Tab}secret-pass")
	shot("install-storage")
	h.keys("{Enter}")
	h.expect("Storage configuration")
	shot("install-layout")
}
