package addon

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/D-Modem/pbx/system/ini"
)

// Folder is a folder of files that the settings of an add-on use: the
// screens, menus and scripts of the BBS, or banner and message files.
// The administrator uploads, edits and deletes its files on the page.
type Folder struct {
	Name  string // the name in the address of the page, for example "screens"
	Label string // the name on the page
	Path  string // the folder on the system
	Help  string // one line about the files, for the page
	// Setting is the setting that names the folder, for example
	// [general] screens_dir. Empty Key: the folder has no setting of
	// its own; its files are named one by one (FileSettings).
	Setting Field
}

// MaxFileSize is the largest file that an upload or an edit can write.
const MaxFileSize = 8 << 20

// Entry is a file of a folder.
type Entry struct {
	Name    string
	Size    int64
	ModTime time.Time
	Text    bool     // the file is UTF-8 text with no NUL: the page can edit it
	UsedBy  []string // the file settings that name this file, as "[section] key"
}

// Folder returns a folder of the add-on by name.
func (a *Addon) Folder(name string) (Folder, bool) {
	for _, f := range a.Folders {
		if f.Name == name {
			return f, true
		}
	}
	return Folder{}, false
}

// ErrName tells that a file name is not a plain name in the folder.
var ErrName = errors.New("the file name must be a plain name: no folder, no \"..\", not hidden")

// checkName checks a file name of a folder: one plain name, so that a
// file cannot be outside the folder.
func checkName(name string) error {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") ||
		strings.ContainsAny(name, "/\\\x00") || !utf8.ValidString(name) || len(name) > 128 {
		return fmt.Errorf("%q: %w", name, ErrName)
	}
	return nil
}

// owner returns the group of the settings file of the add-on: the
// files and folders that D-PBX makes get this group, so that a program
// that runs as its own user (the BBS) can read them, and other users
// cannot.
func (a *Addon) owner() (gid int) {
	st, err := os.Stat(a.Files[0].Path)
	if err != nil {
		return -1
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(sys.Gid)
	}
	return -1
}

// open opens the folder as an os.Root, so that no name or link can go
// outside it. It makes the folder when it is not there.
func (a *Addon) open(f Folder) (*os.Root, error) {
	if _, err := os.Stat(f.Path); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(f.Path, 0o750); err != nil {
			return nil, err
		}
		if gid := a.owner(); gid >= 0 {
			os.Chown(f.Path, -1, gid) // only root can; then the group of D-PBX
		}
	}
	return os.OpenRoot(f.Path)
}

// List returns the files of a folder, by name. A folder that is not
// there is empty.
func (m *Manager) List(a *Addon, f Folder) ([]Entry, error) {
	des, err := os.ReadDir(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	used := m.fileUses(a)
	var out []Entry
	for _, de := range des {
		if !de.Type().IsRegular() || strings.HasPrefix(de.Name(), ".") {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		e := Entry{Name: de.Name(), Size: info.Size(), ModTime: info.ModTime(),
			UsedBy: used[filepath.Join(f.Path, de.Name())]}
		if info.Size() <= MaxFileSize {
			if b, err := os.ReadFile(filepath.Join(f.Path, de.Name())); err == nil {
				e.Text = isText(b)
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// isText tells whether a file is text that a text box can edit.
func isText(b []byte) bool {
	return utf8.Valid(b) && !slices.Contains(b, 0)
}

// fileUses returns, by path, the file settings (FileSettings) of the
// settings file that name a file.
func (m *Manager) fileUses(a *Addon) map[string][]string {
	text, err := m.Read(a.Files[0])
	if err != nil {
		return nil
	}
	doc := ini.Parse(text, a.Inline)
	out := map[string][]string{}
	for _, fs := range a.FileSettings {
		if v, ok := doc.Get(fs.Section, fs.Key); ok && v != "" {
			out[v] = append(out[v], "["+fs.Section+"] "+fs.Key)
		}
	}
	return out
}

// ReadEntry returns the contents of a file of a folder.
func (m *Manager) ReadEntry(a *Addon, f Folder, name string) ([]byte, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(f.Path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	st, err := r.Stat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > MaxFileSize {
		return nil, fmt.Errorf("%s is not a file of at most %d MiB", name, MaxFileSize>>20)
	}
	return r.ReadFile(name)
}

// PutEntry writes a file in a folder: a new file, or new contents of a
// file. The file gets mode 0640 and the group of the settings file.
// The write is atomic: a reader sees the old file or the new one.
//
//   - name: a plain file name (checkName).
//   - src: the contents; more than MaxFileSize is an error.
func (m *Manager) PutEntry(a *Addon, f Folder, name string, src io.Reader) error {
	if err := checkName(name); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := a.open(f)
	if err != nil {
		return err
	}
	defer r.Close()
	tmp := ".new-" + name
	w, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	defer r.Remove(tmp) // after a rename: nothing to remove
	n, err := io.Copy(w, io.LimitReader(src, MaxFileSize+1))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > MaxFileSize {
		return fmt.Errorf("%s is larger than %d MiB", name, MaxFileSize>>20)
	}
	if gid := a.owner(); gid >= 0 {
		r.Chown(tmp, -1, gid) // only root can; then the group of D-PBX
	}
	if err := r.Chmod(tmp, 0o640); err != nil {
		return err
	}
	return r.Rename(tmp, name)
}

// DeleteEntry removes a file of a folder. A file that a file setting
// names cannot be removed: the program would not start.
func (m *Manager) DeleteEntry(a *Addon, f Folder, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if used := m.fileUses(a)[filepath.Join(f.Path, name)]; len(used) > 0 {
		return fmt.Errorf("%s is in use by %s: change that setting first", name, strings.Join(used, ", "))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := os.OpenRoot(f.Path)
	if err != nil {
		return err
	}
	defer r.Close()
	if st, err := r.Lstat(name); err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return r.Remove(name)
}
