package cluster

import (
	"bytes"
	"encoding/json"
	"time"
)

// Entry is one item of the shared state, for example one SIP
// registration. The nodes copy each entry to all other nodes. When two
// nodes change the same entry, the change with the later At wins.
type Entry struct {
	// Kind is the type of the entry, for example "sip.reg".
	Kind string `json:"kind"`
	// Key names the entry in its kind, for example the SIP user.
	Key string `json:"key"`
	// Value is the data of the entry. A nil value removes the entry.
	Value json.RawMessage `json:"value,omitempty"`
	// At is the time of the change on the node that made it.
	At time.Time `json:"at"`
	// Expires is the time when all nodes forget the entry. A removed
	// entry stays until Expires, so that an older copy cannot bring it
	// back.
	Expires time.Time `json:"expires"`
}

// Removed tells if the entry removes its key.
func (e Entry) Removed() bool { return e.Value == nil }

// entryKey names an entry in a table.
type entryKey struct{ kind, key string }

// table is the shared state of one node. The caller locks it.
type table map[entryKey]Entry

// apply adds or replaces an entry if it is newer than the current
// entry of its key. It returns false for an old or expired entry.
//
//   - e: the entry.
//   - now: the current time.
func (t table) apply(e Entry, now time.Time) bool {
	if !e.Expires.After(now) {
		return false
	}
	k := entryKey{e.Kind, e.Key}
	if cur, ok := t[k]; ok {
		switch {
		case e.At.Before(cur.At):
			return false
		case e.At.Equal(cur.At):
			// Two nodes changed the entry at the same time. All nodes
			// keep the larger value, so that they agree.
			if bytes.Compare(e.Value, cur.Value) <= 0 {
				return false
			}
		}
	}
	t[k] = e
	return true
}

// snapshot returns the entries that did not expire.
func (t table) snapshot(now time.Time) []Entry {
	out := make([]Entry, 0, len(t))
	for _, e := range t {
		if e.Expires.After(now) {
			out = append(out, e)
		}
	}
	return out
}

// prune removes the expired entries.
func (t table) prune(now time.Time) {
	for k, e := range t {
		if !e.Expires.After(now) {
			delete(t, k)
		}
	}
}
