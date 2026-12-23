// Package addon lets the administrator of D-PBX configure the D-Modem
// programs that come as packages next to D-PBX: dmodem-login and the
// BBS (docs/login-bbs.md). It reads and writes their settings files,
// checks a new file with the program before it replaces the old one,
// and starts, stops and reloads their OpenRC services.
package addon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/D-Modem/pbx/system/ini"
)

// Kind is the kind of input of a field.
type Kind int

// The kinds of fields.
const (
	Text   Kind = iota // one line of text
	Bool               // yes or no
	Number             // a whole number
	Choice             // one of Choices
)

// Field is a setting of the main settings form.
type Field struct {
	Section, Key string // where the setting is in the settings file
	Label        string // the label of the input
	Help         string // one line under the input
	Kind         Kind
	Choices      []string // for Choice
	Default      string   // the value when the file does not set it
}

// ID is the name of the field in a form: "section.key".
func (f Field) ID() string { return f.Section + "." + f.Key }

// Options returns the values of a list input: Choices, or yes and no
// for a Bool. Empty: a text input.
func (f Field) Options() []string {
	if f.Kind == Bool && len(f.Choices) == 0 {
		return yesNo
	}
	return f.Choices
}

// Numeric tells whether the input takes only digits.
func (f Field) Numeric() bool { return f.Kind == Number }

// File is a file of a program that the administrator can edit.
type File struct {
	Name  string      // the name in the address of the page, for example "settings"
	Label string      // the name on the page
	Path  string      // the path on the system
	Mode  os.FileMode // the mode of a new file
	Help  string      // one line about the file, for the page
	// Check is true when the check command of the program reads this
	// file: a new file is checked before it replaces the old one.
	Check bool
}

// Addon is a program that D-PBX configures.
type Addon struct {
	Name    string // the name in the address of the page, for example "bbs"
	Title   string // the name on the page
	Program string // the program; the add-on is installed when it is there
	Service string // the OpenRC service
	// Inline is true when a value in the settings file can end with an
	// inline comment (" ; text").
	Inline bool
	Files  []File  // Files[0] is the settings file of the program
	Fields []Field // the main settings form
	// Folders are the folders of the files that the settings use.
	Folders []Folder
	// FileSettings are the settings that name one file, for example
	// [general] banner_file. The page sets one to a file of a folder.
	FileSettings []Field
	// CheckArgs returns the arguments of Program that check a settings
	// file; nil: no check.
	CheckArgs func(path string) []string
	// Apply is the service action that makes a running service use a
	// new settings file ("reload"), or empty when the program reads the
	// file for each call.
	Apply string
	// Note tells when the new settings are used, for the page.
	Note string
}

// File returns a file of the add-on by name.
func (a *Addon) File(name string) (File, bool) {
	for _, f := range a.Files {
		if f.Name == name {
			return f, true
		}
	}
	return File{}, false
}

// Runner runs a program and returns its output and error output.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// Exec is the Runner of the system.
func Exec(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// Status is the state of the service of an add-on.
type Status struct {
	Running bool   // the service runs
	Boot    bool   // the service starts at boot (runlevel default)
	Text    string // what rc-service status says
}

// Actions returns the service actions that make sense in this state,
// in the order of the page.
func (a *Addon) Actions(st Status) []string {
	var out []string
	if st.Running {
		out = append(out, "stop", "restart")
		if a.Apply == "reload" {
			out = append(out, "reload")
		}
	} else {
		out = append(out, "start")
	}
	if st.Boot {
		return append(out, "disable")
	}
	return append(out, "enable")
}

// Manager configures the add-ons. Its methods are safe for concurrent
// use: one change at a time.
type Manager struct {
	addons []*Addon
	run    Runner
	mu     sync.Mutex
}

// New makes a manager.
//
//   - addons: the add-ons; Defaults for the D-Modem programs.
//   - run: the Runner; nil for Exec.
func New(addons []*Addon, run Runner) *Manager {
	if run == nil {
		run = Exec
	}
	return &Manager{addons: addons, run: run}
}

// Installed returns the add-ons whose program is on the system.
func (m *Manager) Installed() []*Addon {
	var out []*Addon
	for _, a := range m.addons {
		if _, err := os.Stat(a.Program); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// Get returns an installed add-on by name.
func (m *Manager) Get(name string) (*Addon, bool) {
	for _, a := range m.Installed() {
		if a.Name == name {
			return a, true
		}
	}
	return nil, false
}

// Read returns the contents of a file of an add-on. A file that is not
// there is empty.
func (m *Manager) Read(f File) (string, error) {
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// Values returns the value of each field of the main settings form,
// by Field.ID: the value of the settings file, or the default.
func (m *Manager) Values(a *Addon) (map[string]string, error) {
	text, err := m.Read(a.Files[0])
	if err != nil {
		return nil, err
	}
	doc := ini.Parse(text, a.Inline)
	out := make(map[string]string, len(a.Fields))
	for _, f := range a.Fields {
		v, ok := doc.Get(f.Section, f.Key)
		if !ok {
			v = f.Default
		}
		if f.Kind == Bool {
			v = yesOrNo(v)
		}
		out[f.ID()] = v
	}
	return out, nil
}

// yesOrNo writes a true or false value of a settings file as yes or
// no, for the form. Another value stays as it is.
func yesOrNo(v string) string {
	switch strings.ToLower(v) {
	case "yes", "true", "on", "1":
		return "yes"
	case "no", "false", "off", "0":
		return "no"
	}
	return v
}

// ErrCheck tells that the program refused a new settings file. The
// error text has the output of the check.
var ErrCheck = errors.New("the check of the program refused the file")

// SetValues writes the fields of the main settings form to the
// settings file. A field that is not in values, or that has its old
// value, stays as it is.
//
//   - values: the new values by Field.ID.
//
// It returns the output of the check and of the service.
func (m *Manager) SetValues(ctx context.Context, a *Addon, values map[string]string) (string, error) {
	return m.set(ctx, a, a.Fields, values)
}

// set writes fields to the settings file, checks it and applies it
// (Write). A field that is not in values, or that has its old value,
// stays as it is.
func (m *Manager) set(ctx context.Context, a *Addon, fields []Field, values map[string]string) (string, error) {
	f := a.Files[0]
	text, err := m.Read(f)
	if err != nil {
		return "", err
	}
	doc := ini.Parse(text, a.Inline)
	for _, fd := range fields {
		v, ok := values[fd.ID()]
		if !ok {
			continue
		}
		if err := fd.valid(v); err != nil {
			return "", err
		}
		old, set := doc.Get(fd.Section, fd.Key)
		if !set {
			old = fd.Default
		}
		if fd.Kind == Bool {
			old = yesOrNo(old)
		}
		if v != old {
			doc.Set(fd.Section, fd.Key, v)
		}
	}
	return m.Write(ctx, a, f, doc.String())
}

// UseFolder sets the setting of a folder (Folder.Setting) to the path
// of the folder, so that the program uses its files.
func (m *Manager) UseFolder(ctx context.Context, a *Addon, f Folder) (string, error) {
	if f.Setting.Key == "" {
		return "", fmt.Errorf("%s has no setting", f.Label)
	}
	if _, err := a.open(f); err != nil { // the check of the program needs the folder
		return "", err
	}
	return m.set(ctx, a, []Field{f.Setting}, map[string]string{f.Setting.ID(): f.Path})
}

// FolderInUse tells whether the setting of a folder names the folder.
func (m *Manager) FolderInUse(a *Addon, f Folder) bool {
	if f.Setting.Key == "" {
		return true
	}
	text, err := m.Read(a.Files[0])
	if err != nil {
		return false
	}
	v, _ := ini.Parse(text, a.Inline).Get(f.Setting.Section, f.Setting.Key)
	return filepath.Clean(v) == filepath.Clean(f.Path)
}

// UseFile sets a file setting (FileSettings, by Field.ID) to a file of
// a folder. An empty name clears the setting.
func (m *Manager) UseFile(ctx context.Context, a *Addon, setting string, f Folder, name string) (string, error) {
	for _, fs := range a.FileSettings {
		if fs.ID() != setting {
			continue
		}
		path := ""
		if name != "" {
			if err := checkName(name); err != nil {
				return "", err
			}
			path = filepath.Join(f.Path, name)
		}
		return m.set(ctx, a, []Field{fs}, map[string]string{setting: path})
	}
	return "", fmt.Errorf("addon: %s has no file setting %q", a.Title, setting)
}

// valid checks a value of a field.
func (f Field) valid(v string) error {
	switch f.Kind {
	case Bool:
		if v != "yes" && v != "no" {
			return fmt.Errorf("%s: %q is not yes or no", f.Label, v)
		}
	case Number:
		for _, c := range v {
			if c < '0' || c > '9' {
				return fmt.Errorf("%s: %q is not a whole number", f.Label, v)
			}
		}
	case Choice:
		for _, c := range f.Choices {
			if v == c {
				return nil
			}
		}
		return fmt.Errorf("%s: %q is not one of %s", f.Label, v, strings.Join(f.Choices, ", "))
	}
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("%s: the value has a line end", f.Label)
	}
	return nil
}

// Write replaces a file of an add-on with new contents. The program
// checks the new file first (File.Check), and a file that it refuses
// does not replace the old one. The new file keeps the mode and the
// owner of the old one. Then a running service gets Addon.Apply.
//
// It returns the output of the check and of the service.
func (m *Manager) Write(ctx context.Context, a *Addon, f File, text string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mode, uid, gid := f.Mode, -1, -1
	if st, err := os.Stat(f.Path); err == nil {
		mode = st.Mode().Perm()
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(sys.Uid), int(sys.Gid)
		}
	}
	// The new file is next to the old one, so that the rename is atomic
	// and a relative path in the file means the same.
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), "."+filepath.Base(f.Path)+".new-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // after a rename: nothing to remove
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return "", err
	}
	if uid >= 0 {
		// Only root can give a file to another user: as another user,
		// the file is already of that user.
		if err := os.Chown(tmp.Name(), uid, gid); err != nil && os.Geteuid() == 0 {
			return "", err
		}
	}
	var out strings.Builder
	if f.Check && a.CheckArgs != nil {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		o, err := m.run(cctx, a.Program, a.CheckArgs(tmp.Name())...)
		cancel()
		out.WriteString(o)
		if err != nil {
			return out.String(), fmt.Errorf("%w: %s", ErrCheck, strings.TrimSpace(o))
		}
	}
	if err := os.Rename(tmp.Name(), f.Path); err != nil {
		return out.String(), err
	}
	if a.Apply != "" {
		if st := m.Status(ctx, a); st.Running {
			o, err := m.run(ctx, "rc-service", a.Service, a.Apply)
			out.WriteString(o)
			if err != nil {
				return out.String(), fmt.Errorf("the file is saved, but %s %s failed: %w", a.Service, a.Apply, err)
			}
		}
	}
	return out.String(), nil
}

// Status returns the state of the service of an add-on.
func (m *Manager) Status(ctx context.Context, a *Addon) Status {
	out, err := m.run(ctx, "rc-service", a.Service, "status")
	st := Status{Running: err == nil && strings.Contains(out, "started"), Text: strings.TrimSpace(out)}
	if boot, err := m.run(ctx, "rc-update", "show", "default"); err == nil {
		for _, l := range strings.Split(boot, "\n") {
			if name, _, _ := strings.Cut(strings.TrimSpace(l), " "); name == a.Service {
				st.Boot = true
			}
		}
	}
	return st
}

// Actions are the service actions of the page, with the command that
// does each one.
var Actions = map[string][]string{
	"start":   {"rc-service", "", "start"},
	"stop":    {"rc-service", "", "stop"},
	"restart": {"rc-service", "", "restart"},
	"reload":  {"rc-service", "", "reload"},
	"enable":  {"rc-update", "add", "", "default"},
	"disable": {"rc-update", "del", "", "default"},
}

// Service does a service action (Actions) for an add-on.
func (m *Manager) Service(ctx context.Context, a *Addon, action string) (string, error) {
	cmd, ok := Actions[action]
	if !ok {
		return "", fmt.Errorf("addon: unknown action %q", action)
	}
	if action == "reload" && a.Apply != "reload" {
		return "", fmt.Errorf("addon: %s has no reload", a.Title)
	}
	args := make([]string, len(cmd)-1)
	for i, s := range cmd[1:] {
		if s == "" {
			s = a.Service
		}
		args[i] = s
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return m.run(cctx, cmd[0], args...)
}
