// Package provision makes the configuration files of phones, ATAs and
// gateways from the D-PBX store, and serves them to the devices over
// HTTP, HTTPS and TFTP.
//
// Each device model is a profile: a folder with a profile.json manifest
// and Go text/template files. A profile can extend a parent profile; it
// then gets the parent's manifest values and templates and replaces
// only what it changes. The built-in profiles are in profiles/; more
// profiles can be in a folder of the data directory. To add a device,
// add a folder. Refer to docs/provisioning.md.
package provision

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// Manifest is the content of profile.json.
type Manifest struct {
	Name    string   `json:"name"`    // the folder name; set by the loader
	Extends string   `json:"extends"` // the parent profile; empty for none
	Vendor  string   `json:"vendor"`
	Models  []string `json:"models"`
	Status  string   `json:"status"` // "tested" or "untested"
	// OUI are the first 6 hex digits (lower case) of the MAC addresses
	// of the vendor. When the file names of two profiles match the
	// request of an unknown device, the profile with its OUI is noted.
	OUI   []string `json:"oui"`
	Class string   `json:"class"` // "voice" (the default) or "network"
	// Abstract is true for a family profile that only other profiles
	// extend. No device can use it.
	Abstract   bool       `json:"abstract"`
	Lines      Lines      `json:"lines"`
	Identify   []string   `json:"identify"`   // the default identify methods of the files
	Transports []string   `json:"transports"` // "tftp", "http", "https"
	Files      []FileSpec `json:"files"`
	Resync     Resync     `json:"resync"`
	Settings   []Setting  `json:"settings"`
}

// Lines tells what the lines of a device are.
type Lines struct {
	Kind     string   `json:"kind"`     // "fxs", "handset", "account" or "key"
	Count    int      `json:"count"`    // the number of lines
	Settings []string `json:"settings"` // the setting keys of each line, for example "ipei"
}

// FileSpec is one file that a device asks for.
type FileSpec struct {
	// Path is the file name that the device asks for. It can have
	// placeholders: {mac} (12 lower-case hex digits), {MAC} (upper
	// case), and {line.KEY} (a line setting, for files with Each
	// "line").
	Path     string   `json:"path"`
	Template string   `json:"template"` // the template file name
	Each     string   `json:"each"`     // "" for one file, "line" for one file for each line
	Secrets  bool     `json:"secrets"`  // the file has SIP passwords: never over TFTP unless permitted
	Identify []string `json:"identify"` // overrides Manifest.Identify
	// Deliver is how the file gets to the device: "" (the device
	// fetches it) or "ssh-push".
	Deliver string `json:"deliver"`
	// Then is what D-PBX does after it sends the file: "" for nothing,
	// or "resync" to start the resync method of the profile (for
	// example a first stage over TFTP, then an SSH push).
	Then        string `json:"then"`
	ContentType string `json:"content_type"` // the HTTP content type; default by the extension
}

// Resync tells how D-PBX makes a device fetch its files again.
type Resync struct {
	Method string `json:"method"` // "sip-notify", "ssh-push", "http-get" or "none"
	Event  string `json:"event"`  // the NOTIFY event, for example "check-sync"
	URL    string `json:"url"`    // the template of the URL for "http-get"
}

// Setting is a value of a device that the sysop can set.
type Setting struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Default string `json:"default"`
}

// merge returns the manifest of a child profile on top of its parent.
// A child value that is set replaces the parent value. Settings are
// joined; a child setting with the same key replaces the parent one.
func merge(parent, child Manifest) Manifest {
	out := parent
	out.Name, out.Extends, out.Abstract = child.Name, child.Extends, child.Abstract
	setString(&out.Vendor, child.Vendor)
	setString(&out.Status, child.Status)
	setString(&out.Class, child.Class)
	setSlice(&out.Models, child.Models)
	setSlice(&out.OUI, child.OUI)
	setSlice(&out.Identify, child.Identify)
	setSlice(&out.Transports, child.Transports)
	setSlice(&out.Files, child.Files)
	setString(&out.Lines.Kind, child.Lines.Kind)
	setSlice(&out.Lines.Settings, child.Lines.Settings)
	if child.Lines.Count != 0 {
		out.Lines.Count = child.Lines.Count
	}
	if child.Resync.Method != "" {
		out.Resync = child.Resync
	}
	out.Settings = slices.Clone(parent.Settings)
	for _, s := range child.Settings {
		if i := slices.IndexFunc(out.Settings, func(p Setting) bool { return p.Key == s.Key }); i >= 0 {
			out.Settings[i] = s
		} else {
			out.Settings = append(out.Settings, s)
		}
	}
	return out
}

// setString sets *dst to v if v is not empty.
func setString(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}

// setSlice sets *dst to v if v is not empty.
func setSlice[T any](dst *[]T, v []T) {
	if len(v) != 0 {
		*dst = v
	}
}

// The known values of the manifest fields.
var (
	knownTransports = []string{"tftp", "http", "https"}
	knownDeliver    = []string{"", "ssh-push"}
	knownEach       = []string{"", "line"}
	knownThen       = []string{"", "resync"}
)

// validate checks a resolved manifest.
func (m Manifest) validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	for _, o := range m.OUI {
		if !ouiPattern.MatchString(o) {
			bad("oui %q is not 6 lower-case hex digits", o)
		}
	}
	if m.Abstract {
		return nil
	}
	if m.Class != "" && m.Class != "voice" && m.Class != "network" {
		bad("class %q is not voice or network", m.Class)
	}
	if m.Class != "network" && m.Lines.Count < 1 {
		bad("lines.count must be 1 or more")
	}
	if len(m.Files) == 0 {
		bad("no files")
	}
	for _, t := range m.Transports {
		if !slices.Contains(knownTransports, t) {
			bad("transport %q is not tftp, http or https", t)
		}
	}
	if _, ok := resyncers[m.Resync.Method]; !ok && m.Resync.Method != "" && m.Resync.Method != "none" {
		bad("resync method %q is not known", m.Resync.Method)
	}
	for _, f := range m.Files {
		if f.Path == "" || f.Template == "" {
			bad("a file needs a path and a template")
		}
		if !slices.Contains(knownDeliver, f.Deliver) {
			bad("file %s: deliver %q is not known", f.Path, f.Deliver)
		}
		if !slices.Contains(knownThen, f.Then) {
			bad("file %s: then %q is not known", f.Path, f.Then)
		}
		if !slices.Contains(knownEach, f.Each) {
			bad("file %s: each %q is not known", f.Path, f.Each)
		}
		for _, id := range f.identify(m) {
			if _, ok := identifiers[id]; !ok {
				bad("file %s: identify method %q is not known", f.Path, id)
			}
		}
	}
	return errors.Join(errs...)
}

// ouiPattern matches an OUI in Manifest.OUI.
var ouiPattern = regexp.MustCompile(`^[0-9a-f]{6}$`)

// hasOUI tells if a MAC address (12 lower-case hex digits) has one of
// the OUIs of the profile.
func (m Manifest) hasOUI(mac string) bool {
	return len(mac) == 12 && slices.Contains(m.OUI, mac[:6])
}

// identify returns the identify methods of a file.
func (f FileSpec) identify(m Manifest) []string {
	if len(f.Identify) != 0 {
		return f.Identify
	}
	return m.Identify
}
