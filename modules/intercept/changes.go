package intercept

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/jsonfile"
)

// Change is one changed number.
type Change struct {
	Old string `json:"old"` // the number that callers dial
	New string `json:"new"` // the number that they must dial now
	// Connect sends the caller to the new number after the message.
	Connect bool `json:"connect,omitempty"`
	// Until is the end of the message; zero for no end. After it, the
	// number has no change.
	Until time.Time `json:"until,omitzero"`
	Note  string    `json:"note,omitempty"`
}

// ErrNoChange tells that a number is not in the table.
var ErrNoChange = errors.New("intercept: no such changed number")

// Changes is the table of changed numbers in one JSON file. It is safe
// for concurrent use.
type Changes struct {
	path string
	mu   sync.Mutex
	by   map[string]Change // by Old
}

// OpenChanges reads the changed numbers of a file. A file that does
// not exist gives an empty table.
//
//   - path: the JSON file.
func OpenChanges(path string) (*Changes, error) {
	var list []Change
	if err := jsonfile.Read(path, &list); err != nil {
		return nil, err
	}
	c := &Changes{path: path, by: make(map[string]Change, len(list))}
	for _, ch := range list {
		if err := check(ch); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		c.by[ch.Old] = ch
	}
	return c, nil
}

// check refuses a change with a number that is empty or has other
// characters than 0-9, *, # and +, and a change to the same number.
func check(ch Change) error {
	for _, n := range []string{ch.Old, ch.New} {
		if n == "" || strings.Trim(n, "0123456789*#+") != "" {
			return fmt.Errorf("intercept: bad number %q", n)
		}
	}
	if ch.Old == ch.New {
		return fmt.Errorf("intercept: %s changes to itself", ch.Old)
	}
	return nil
}

// List returns the changes, sorted by the old number.
func (c *Changes) List() []Change {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Change, 0, len(c.by))
	for _, k := range slices.Sorted(maps.Keys(c.by)) {
		out = append(out, c.by[k])
	}
	return out
}

// Get returns the change of a number, if it has one that did not end.
//
//   - number: the dialled number.
//   - now: the current time.
func (c *Changes) Get(number string, now time.Time) (Change, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.by[number]
	if !ok || (!ch.Until.IsZero() && !now.Before(ch.Until)) {
		return Change{}, false
	}
	return ch, true
}

// Put adds or replaces a change and writes the file.
//
//   - ch: the change.
func (c *Changes) Put(ch Change) error {
	if err := check(ch); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	old, had := c.by[ch.Old]
	c.by[ch.Old] = ch
	if err := c.save(); err != nil {
		if had {
			c.by[ch.Old] = old
		} else {
			delete(c.by, ch.Old)
		}
		return err
	}
	return nil
}

// Delete removes the change of a number and writes the file.
//
//   - old: the old number.
func (c *Changes) Delete(old string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.by[old]
	if !ok {
		return ErrNoChange
	}
	delete(c.by, old)
	if err := c.save(); err != nil {
		c.by[old] = ch
		return err
	}
	return nil
}

// save writes the table. c.mu is held.
func (c *Changes) save() error {
	list := make([]Change, 0, len(c.by))
	for _, k := range slices.Sorted(maps.Keys(c.by)) {
		list = append(list, c.by[k])
	}
	return jsonfile.Write(c.path, list)
}
