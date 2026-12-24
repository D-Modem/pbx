// Package typed reads configuration objects that select their kind with
// a "type" field, for example {"type": "cloudflare", "token": "..."}.
// Each kind registers a constructor in a Registry.
package typed

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
)

// Registry has the constructors of the kinds of one interface.
type Registry[T any] struct {
	what string // the name of the interface, for errors, for example "dns provider"
	mu   sync.Mutex
	m    map[string]func(json.RawMessage) (T, error)
}

// NewRegistry returns an empty registry.
//
//   - what: the name of the interface, for errors.
func NewRegistry[T any](what string) *Registry[T] {
	return &Registry[T]{what: what, m: map[string]func(json.RawMessage) (T, error){}}
}

// Register adds a kind. Call it in init.
//
//   - name: the value of "type".
//   - f: makes a value from the whole object, "type" included.
func (r *Registry[T]) Register(name string, f func(json.RawMessage) (T, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[name] = f
}

// Names returns the kinds, in sorted order.
func (r *Registry[T]) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.m))
	for n := range r.m {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Open reads "type" from raw and calls the constructor of that kind.
func (r *Registry[T]) Open(raw json.RawMessage) (T, error) {
	var zero T
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return zero, fmt.Errorf("%s: %w", r.what, err)
	}
	r.mu.Lock()
	f, ok := r.m[head.Type]
	r.mu.Unlock()
	if !ok {
		return zero, fmt.Errorf("%s: type %q is not one of %v", r.what, head.Type, r.Names())
	}
	v, err := f(raw)
	if err != nil {
		return zero, fmt.Errorf("%s %s: %w", r.what, head.Type, err)
	}
	return v, nil
}

// Decode decodes raw into v. A field that v does not have is an error,
// so that a typing error in the file does not go unseen. The "type"
// field is always allowed.
func Decode(raw json.RawMessage, v any) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	delete(m, "type")
	b, _ := json.Marshal(m)
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}
