// Package jsonfile reads and writes the JSON state files of the apps,
// for example the wake-up calls and the hotel rooms. A write goes to a
// new file first and then replaces the old file, so that a crash
// cannot leave half a file.
package jsonfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Read decodes a JSON file into v. A file that does not exist leaves v
// as it is and is not an error.
func Read(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// Write encodes v as JSON and replaces the file with it. It makes the
// folder of the file if necessary.
func Write(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o750)
	}
	if err == nil {
		tmp := path + ".new"
		if err = os.WriteFile(tmp, b, 0o640); err == nil {
			err = os.Rename(tmp, path)
		}
	}
	return err
}
