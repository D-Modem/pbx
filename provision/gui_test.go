package provision

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// TestGUI checks the methods that the web GUI uses.
func TestGUI(t *testing.T) {
	f := newFixture(t)
	var names []string
	for _, m := range f.srv.Profiles() {
		names = append(names, m.Name)
		if m.Abstract {
			t.Errorf("abstract profile %s in the list", m.Name)
		}
	}
	if !slices.Contains(names, "grandstream-dp75x") || !slices.Contains(names, "cisco-vg204") {
		t.Errorf("profiles = %v", names)
	}

	f.srv.opt.TFTPPort = 6969
	got := strings.Join(f.srv.URLs(f.dev), " ")
	for _, want := range []string{"/p/TOKEN1234567890/", "tftp://"} {
		if !strings.Contains(got, want) {
			t.Errorf("URLs %q have no %q", got, want)
		}
	}
	if !f.srv.CanResync(f.dev) {
		t.Error("the DP752 has a resync method")
	}

	// A handset with no IPEI gets no handset file.
	lines, _ := f.s.DeviceLines(context.Background(), f.dev.ID)
	delete(lines[1].Settings, "ipei")
	files, err := f.srv.Preview(f.dev, lines, false)
	if err != nil || len(files) != 2 || files[1].Name != "ipei_02c332b510.xml" {
		t.Fatalf("files %v, %v", files, err)
	}
}
