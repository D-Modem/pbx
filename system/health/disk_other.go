//go:build !linux

package health

import "errors"

// diskUsage is not available on this system.
func diskUsage(path string) (usage, error) {
	return usage{}, &pathError{path, errors.ErrUnsupported}
}

// clockSynced is not known on this system.
func clockSynced() (synced, known bool) { return false, false }
