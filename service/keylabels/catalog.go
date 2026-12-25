// Package keylabels makes PDF files of the paper key labels (also
// called designation strips) of desk phones and key modules.
//
// Each phone model is a template: a JSON file that gives the size of
// each paper strip and the grid of its keys. A template can extend a
// parent template and replace only the values that it changes. The
// built-in templates are in templates/; more templates can be in a
// folder. To add a phone, add a file. Refer to docs/key-labels.md.
//
// The package writes the PDF itself with the standard Helvetica fonts,
// so it needs no LaTeX or other external program.
package keylabels

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"sort"
	"strings"
	"testing/fstest"
)

//go:embed templates
var builtin embed.FS

// Catalog is the set of loaded templates.
type Catalog struct {
	templates map[string]*Template
	names     []string // the names of the templates that are not abstract, sorted
}

// Load loads the built-in templates and the templates of a folder. A
// template in the folder replaces a built-in template with the same
// name.
//
//   - dir: a folder of *.json template files; "" for only the built-in
//     templates.
func Load(dir string) (*Catalog, error) {
	if dir == "" {
		return LoadFS(fstest.MapFS{})
	}
	c, err := LoadFS(os.DirFS(dir))
	if err != nil {
		return c, fmt.Errorf("%w (folder %s)", err, dir)
	}
	return c, nil
}

// LoadFS loads the built-in templates and the *.json templates of a
// file system, for example the templates that a person gives to the
// browser version. A template there replaces a built-in template with
// the same name.
func LoadFS(more fs.FS) (*Catalog, error) {
	sub, err := fs.Sub(builtin, "templates")
	if err != nil {
		return nil, err
	}
	srcs := make(map[string]Template)
	if err := readTemplates(sub, srcs); err != nil {
		return nil, fmt.Errorf("keylabels: built-in templates: %w", err)
	}
	if err := readTemplates(more, srcs); err != nil {
		return nil, fmt.Errorf("keylabels: %w", err)
	}
	return resolveAll(srcs)
}

// readTemplates reads each *.json file of root.
//
//   - root: the folder of the template files.
//   - out: the templates by name; a file replaces an entry with its name.
func readTemplates(root fs.FS, out map[string]Template) error {
	names, err := fs.Glob(root, "*.json")
	if err != nil {
		return err
	}
	for _, n := range names {
		raw, err := fs.ReadFile(root, n)
		if err != nil {
			return err
		}
		var t Template
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&t); err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
		t.Name = strings.TrimSuffix(path.Base(n), ".json")
		out[t.Name] = t
	}
	return nil
}

// resolveAll resolves each template with its parents, and validates it.
func resolveAll(srcs map[string]Template) (*Catalog, error) {
	c := &Catalog{templates: make(map[string]*Template)}
	var errs []error
	for name := range srcs {
		t, err := resolve(name, srcs)
		if err == nil {
			err = t.validate()
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("keylabels: template %s: %w", name, err))
			continue
		}
		c.templates[name] = t
		if !t.Abstract {
			c.names = append(c.names, name)
		}
	}
	sort.Strings(c.names)
	return c, errors.Join(errs...)
}

// resolve merges a template with its parents, from the root parent
// down.
func resolve(name string, srcs map[string]Template) (*Template, error) {
	var chain []Template
	for n, seen := name, map[string]bool{}; n != ""; {
		if seen[n] {
			return nil, fmt.Errorf("extends loop at %s", n)
		}
		seen[n] = true
		t, ok := srcs[n]
		if !ok {
			return nil, fmt.Errorf("no parent template %q", n)
		}
		chain = append(chain, t)
		n = t.Extends
	}
	var t Template
	for i := len(chain) - 1; i >= 0; i-- {
		t = merge(t, chain[i])
	}
	return &t, nil
}

// Template returns a template by name, or nil.
func (c *Catalog) Template(name string) *Template { return c.templates[name] }

// Names returns the names of the templates that are not abstract, in
// sorted order.
func (c *Catalog) Names() []string { return c.names }

// Templates returns the templates that are not abstract, sorted by
// vendor, then by name.
func (c *Catalog) Templates() []*Template {
	out := make([]*Template, 0, len(c.names))
	for _, n := range c.names {
		out = append(out, c.templates[n])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Vendor < out[j].Vendor })
	return out
}

// ForDevice returns the name of the template of a provisioned device,
// or "" if no template has its profile.
//
//   - profile: the provisioning profile of the device.
//   - model: the model of the device; "" for any model of the profile.
func (c *Catalog) ForDevice(profile, model string) string {
	first := ""
	for _, n := range c.names {
		t := c.templates[n]
		if !slices.Contains(t.Profiles, profile) {
			continue
		}
		if model != "" && slices.ContainsFunc(t.Models, func(m string) bool { return strings.EqualFold(m, model) }) {
			return n
		}
		if first == "" {
			first = n
		}
	}
	return first
}
