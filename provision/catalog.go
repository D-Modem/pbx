package provision

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"text/template"
)

//go:embed profiles
var builtin embed.FS

// Profile is a loaded profile: its resolved manifest, its templates and
// the patterns of its file names.
type Profile struct {
	Manifest
	tmpl     *template.Template
	patterns []*regexp.Regexp // one for each file of Manifest.Files
}

// Catalog is the set of loaded profiles.
type Catalog struct {
	profiles map[string]*Profile
	names    []string // the names of the profiles that devices can use, sorted
}

// source is one profile folder before it is resolved.
type source struct {
	manifest Manifest
	dir      fs.FS // the folder of the profile
}

// LoadCatalog loads the built-in profiles and the profiles of a folder.
// A profile in the folder replaces a built-in profile with the same
// name.
//
//   - dir: a folder with one sub-folder for each profile; "" for only
//     the built-in profiles.
func LoadCatalog(dir string) (*Catalog, error) {
	sub, err := fs.Sub(builtin, "profiles")
	if err != nil {
		return nil, err
	}
	srcs := make(map[string]source)
	if err := readSources(sub, srcs); err != nil {
		return nil, fmt.Errorf("provision: built-in profiles: %w", err)
	}
	if dir != "" {
		if err := readSources(os.DirFS(dir), srcs); err != nil {
			return nil, fmt.Errorf("provision: %s: %w", dir, err)
		}
	}
	return resolveAll(srcs)
}

// readSources reads each folder of root that has a profile.json.
//
//   - root: the folder of the profile folders.
//   - out: the sources by name; a folder replaces an entry with its name.
func readSources(root fs.FS, out map[string]source) error {
	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		raw, err := fs.ReadFile(root, path.Join(e.Name(), "profile.json"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var m Manifest
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&m); err != nil {
			return fmt.Errorf("%s/profile.json: %w", e.Name(), err)
		}
		m.Name = e.Name()
		dir, _ := fs.Sub(root, e.Name())
		out[e.Name()] = source{manifest: m, dir: dir}
	}
	return nil
}

// resolveAll resolves each source with its parents.
func resolveAll(srcs map[string]source) (*Catalog, error) {
	c := &Catalog{profiles: make(map[string]*Profile)}
	var errs []error
	for name := range srcs {
		p, err := resolve(name, srcs)
		if err != nil {
			errs = append(errs, fmt.Errorf("provision: profile %s: %w", name, err))
			continue
		}
		c.profiles[name] = p
		if !p.Abstract {
			c.names = append(c.names, name)
		}
	}
	sort.Strings(c.names)
	return c, errors.Join(errs...)
}

// resolve makes the profile of a source: it merges the manifests from
// the root parent down, and parses the templates in the same order, so
// that a child template replaces a parent template of the same name.
func resolve(name string, srcs map[string]source) (*Profile, error) {
	// The chain from the profile up to its root.
	var chain []source
	for n, seen := name, map[string]bool{}; n != ""; {
		if seen[n] {
			return nil, fmt.Errorf("extends loop at %s", n)
		}
		seen[n] = true
		s, ok := srcs[n]
		if !ok {
			return nil, fmt.Errorf("no parent profile %q", n)
		}
		chain = append(chain, s)
		n = s.manifest.Extends
	}

	tmpl := template.New(name).Funcs(funcs).Option("missingkey=error")
	var m Manifest
	for i := len(chain) - 1; i >= 0; i-- {
		m = merge(m, chain[i].manifest)
		if err := parseDir(tmpl, chain[i].dir); err != nil {
			return nil, err
		}
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	p := &Profile{Manifest: m, tmpl: tmpl}
	for _, f := range m.Files {
		if tmpl.Lookup(f.Template) == nil {
			return nil, fmt.Errorf("file %s: no template %s", f.Path, f.Template)
		}
		re, err := pathPattern(f.Path)
		if err != nil {
			return nil, err
		}
		p.patterns = append(p.patterns, re)
	}
	return p, nil
}

// parseDir parses the *.tmpl files of a folder into t. Each file is a
// template with the name of the file.
func parseDir(t *template.Template, dir fs.FS) error {
	names, err := fs.Glob(dir, "*.tmpl")
	if err != nil || len(names) == 0 {
		return err
	}
	_, err = t.ParseFS(dir, names...)
	return err
}

// Profile returns a profile by name, or nil.
func (c *Catalog) Profile(name string) *Profile { return c.profiles[name] }

// Names returns the names of the profiles that devices can use, in
// sorted order. Abstract (family) profiles are not in the list.
func (c *Catalog) Names() []string { return c.names }

// placeholder matches the placeholders of a file path.
var placeholder = regexp.MustCompile(`\{(mac|MAC|line\.[a-z0-9_]+)\}`)

// pathPattern compiles a file path with placeholders to a regular
// expression with one named group for each placeholder.
func pathPattern(p string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, m := range placeholder.FindAllStringSubmatchIndex(p, -1) {
		b.WriteString(regexp.QuoteMeta(p[last:m[0]]))
		switch key := p[m[2]:m[3]]; key {
		case "mac":
			b.WriteString(`(?P<mac>[0-9a-f]{12})`)
		case "MAC":
			b.WriteString(`(?P<mac>[0-9A-F]{12})`)
		default:
			b.WriteString(`(?P<` + strings.ReplaceAll(key, ".", "_") + `>[0-9A-Za-z_-]+)`)
		}
		last = m[1]
	}
	b.WriteString(regexp.QuoteMeta(p[last:]) + "$")
	return regexp.Compile(b.String())
}

// hasLineKeys tells if a line has a value for each {line.KEY}
// placeholder of a file path.
//
//   - line: the line settings.
func hasLineKeys(p string, line map[string]string) bool {
	for _, ph := range placeholder.FindAllString(p, -1) {
		if key, ok := strings.CutPrefix(ph[1:len(ph)-1], "line."); ok && line[key] == "" {
			return false
		}
	}
	return true
}

// expandPath fills in the placeholders of a file path.
//
//   - mac: 12 lower-case hex digits.
//   - line: the line settings for {line.KEY}; nil for none.
func expandPath(p, mac string, line map[string]string) string {
	return placeholder.ReplaceAllStringFunc(p, func(ph string) string {
		switch key := ph[1 : len(ph)-1]; key {
		case "mac":
			return mac
		case "MAC":
			return strings.ToUpper(mac)
		default:
			return line[strings.TrimPrefix(key, "line.")]
		}
	})
}
