package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/D-Modem/pbx/service/ldapdir"
)

// directorySetting is the console.DirectorySetting of a configuration
// file. It changes only the "ldap" object of the file: the other
// objects, their order and their format stay as they are.
type directorySetting struct{ path string }

// Load returns the "ldap" object of the file, and false if the file has
// none.
func (s directorySetting) Load() (ldapdir.Config, bool, error) {
	cfg, err := readConfig(s.path)
	if err != nil || cfg.LDAP == nil {
		return ldapdir.Config{}, false, err
	}
	return *cfg.LDAP, true, nil
}

// Test reads the users of the directory with c and tells how many
// there are and how many of them have an extension.
//
//   - ctx: the time limit of the test.
//   - c: the setting to test. The file does not change.
func (s directorySetting) Test(ctx context.Context, c ldapdir.Config) (string, error) {
	return checkDirectory(ctx, c)
}

// checkDirectory reads the users of a directory and tells how many
// there are and how many of them have an extension.
//
//   - ctx: the time limit of the test.
//   - c: the setting of the directory.
func checkDirectory(ctx context.Context, c ldapdir.Config) (string, error) {
	d, err := ldapdir.New(c)
	if err != nil {
		return "", err
	}
	users, err := d.Users(ctx)
	if err != nil {
		return "", err
	}
	ext := 0
	for _, u := range users {
		if u.Number != "" {
			ext++
		}
	}
	return fmt.Sprintf("The connection is good. The directory has %d users; %d of them have an extension.", len(users), ext), nil
}

// Save writes c as the "ldap" object of the file, or removes the
// object when on is false. It writes a new file and then renames it,
// so a failure does not leave half a file.
//
//   - c: the setting.
//   - on: false removes the directory from the file.
func (s directorySetting) Save(c ldapdir.Config, on bool) error {
	old, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var val []byte
	if on {
		if val, err = json.MarshalIndent(c, "  ", "  "); err != nil {
			return err
		}
	}
	return saveTopKey(s.path, old, "ldap", val)
}

// saveAssetTag sets the "asset_tag" key of a configuration file. An
// empty tag removes the key.
//
//   - path: the configuration file.
//   - tag: the new asset tag.
func saveAssetTag(path, tag string) error {
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var val []byte
	if tag != "" {
		if val, err = json.Marshal(tag); err != nil {
			return err
		}
	}
	return saveTopKey(path, old, "asset_tag", val)
}

// saveTopKey sets one top-level key of a configuration file, checks
// that the result is still a valid configuration, and writes it.
//
//   - path: the configuration file.
//   - old: the current bytes of the file.
//   - key: the top-level key.
//   - val: the JSON value; nil removes the key.
func saveTopKey(path string, old []byte, key string, val []byte) error {
	b, err := setTopKey(old, key, val)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	// The new file must still be a valid configuration.
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&fileConfig{}); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return replaceFile(path, b)
}

// setTopKey sets one key of the top JSON object of a document and
// keeps the other bytes as they are.
//
//   - doc: the document; its top value must be an object.
//   - key: the key to set.
//   - val: the new value; nil removes the key.
func setTopKey(doc []byte, key string, val []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("the file is not a JSON object")
	}
	open := int(dec.InputOffset()) // just after '{'
	prevEnd := -1                  // the end of the value before; -1: none
	for dec.More() {
		before := int(dec.InputOffset())
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		keyStart := before + bytes.IndexByte(doc[before:], '"')
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		end := int(dec.InputOffset())
		if t != key {
			prevEnd = end
			continue
		}
		start := end - len(raw)
		switch {
		case val != nil: // replace the value only
			return splice(doc, start, end, val), nil
		case prevEnd >= 0: // remove ", key: value"
			return splice(doc, prevEnd, end, nil), nil
		case dec.More(): // the first key: remove "key: value, "
			next := end + bytes.IndexByte(doc[end:], '"')
			return splice(doc, keyStart, next, nil), nil
		default: // the only key
			closing := end + bytes.IndexByte(doc[end:], '}')
			return splice(doc, open, closing, []byte("\n")), nil
		}
	}
	if val == nil {
		return doc, nil
	}
	ins := []byte(fmt.Sprintf("\n  %q: %s", key, val))
	if prevEnd < 0 {
		closing := open + bytes.IndexByte(doc[open:], '}')
		return splice(doc, open, closing, append(ins, '\n')), nil
	}
	return splice(doc, prevEnd, prevEnd, append([]byte{','}, ins...)), nil
}

// splice returns doc with the bytes from start to end replaced by with.
func splice(doc []byte, start, end int, with []byte) []byte {
	return slices.Concat(doc[:start], with, doc[end:])
}

// replaceFile writes b to a new file beside path, with the mode of
// path, and renames it to path.
func replaceFile(path string, b []byte) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".dpbx-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no effect after the rename
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(st.Mode().Perm()); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
