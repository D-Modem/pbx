package addon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// folderAddon returns the add-on of testAddon with a text folder, a
// screens folder with a setting, and two file settings.
func folderAddon(t *testing.T) (*Addon, *fake, *Manager) {
	a, f, m := testAddon(t)
	dir := filepath.Dir(a.Files[0].Path)
	a.Folders = []Folder{
		{Name: "text", Label: "Text", Path: filepath.Join(dir, "text")},
		{Name: "screens", Label: "Screens", Path: filepath.Join(dir, "screens"),
			Setting: Field{Section: "general", Key: "screens_dir"}},
	}
	a.FileSettings = []Field{
		{Section: "general", Key: "banner_file", Label: "Banner file"},
		{Section: "security", Key: "deny_file", Label: "Refused addresses"},
	}
	return a, f, m
}

// TestFolderFiles uploads, lists, reads, uses and deletes files.
func TestFolderFiles(t *testing.T) {
	a, _, m := folderAddon(t)
	text := a.Folders[0]
	if err := m.PutEntry(a, text, "banner.ans", strings.NewReader("\x1b[1mHello\r\n")); err != nil {
		t.Fatal(err)
	}
	if err := m.PutEntry(a, text, "logo.png", strings.NewReader("\x89PNG\r\n\x1a\n\x00\x00")); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(text.Path)
	if err != nil || st.Mode().Perm() != 0o750 {
		t.Fatalf("the folder: %v %v", st.Mode(), err)
	}
	if _, err := m.UseFile(context.Background(), a, "general.banner_file", text, "banner.ans"); err != nil {
		t.Fatal(err)
	}
	list, err := m.List(a, text)
	if err != nil || len(list) != 2 {
		t.Fatalf("list %v %v", list, err)
	}
	if list[0].Name != "banner.ans" || !list[0].Text || len(list[0].UsedBy) != 1 || list[1].Text {
		t.Errorf("entries %+v", list)
	}
	if b, err := m.ReadEntry(a, text, "banner.ans"); err != nil || string(b) != "\x1b[1mHello\r\n" {
		t.Errorf("read %q %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(text.Path, "banner.ans")); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}
	// A file in use stays; the other one goes.
	if err := m.DeleteEntry(a, text, "banner.ans"); err == nil || !strings.Contains(err.Error(), "[general] banner_file") {
		t.Errorf("delete of a file in use: %v", err)
	}
	if err := m.DeleteEntry(a, text, "logo.png"); err != nil {
		t.Error(err)
	}
	// The setting goes back to empty, then the file can go.
	if _, err := m.UseFile(context.Background(), a, "general.banner_file", text, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteEntry(a, text, "banner.ans"); err != nil {
		t.Error(err)
	}
}

// TestFolderNames refuses names that leave the folder, and links.
func TestFolderNames(t *testing.T) {
	a, _, m := folderAddon(t)
	text := a.Folders[0]
	for _, bad := range []string{"", "..", "../x.conf", "a/b", ".hidden", "x\x00y"} {
		if err := m.PutEntry(a, text, bad, strings.NewReader("x")); !errors.Is(err, ErrName) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// A link to a file outside the folder cannot be read or written.
	os.MkdirAll(text.Path, 0o750)
	os.Symlink(a.Files[0].Path, filepath.Join(text.Path, "link"))
	if _, err := m.ReadEntry(a, text, "link"); err == nil {
		t.Error("read through a link")
	}
	if err := m.DeleteEntry(a, text, "link"); err == nil {
		t.Error("delete of a link")
	}
	if list, _ := m.List(a, text); len(list) != 0 {
		t.Errorf("a link in the list: %v", list)
	}
	if err := m.PutEntry(a, text, "big", strings.NewReader(strings.Repeat("x", MaxFileSize+1))); err == nil {
		t.Error("a file larger than MaxFileSize")
	}
	if _, err := os.Stat(filepath.Join(text.Path, "big")); err == nil {
		t.Error("the large file stays")
	}
}

// TestUseFolder sets the setting of a folder, and a file setting in a
// section that is only a comment.
func TestUseFolder(t *testing.T) {
	a, _, m := folderAddon(t)
	scr := a.Folders[1]
	if m.FolderInUse(a, scr) || !m.FolderInUse(a, a.Folders[0]) {
		t.Fatal("in use before the change")
	}
	if _, err := m.UseFolder(context.Background(), a, scr); err != nil {
		t.Fatal(err)
	}
	if !m.FolderInUse(a, scr) {
		t.Error("not in use")
	}
	m.PutEntry(a, a.Folders[0], "deny.txt", strings.NewReader("10.0.0.0/8\n"))
	if _, err := m.UseFile(context.Background(), a, "security.deny_file", a.Folders[0], "deny.txt"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(a.Files[0].Path)
	if !strings.Contains(string(b), "screens_dir = "+scr.Path) || !strings.Contains(string(b), "[security]\ndeny_file = ") {
		t.Errorf("file %s", b)
	}
	if _, err := m.UseFile(context.Background(), a, "general.nope", a.Folders[0], "deny.txt"); err == nil {
		t.Error("an unknown setting")
	}
}
