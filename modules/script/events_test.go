package script

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// memLookups keeps the stored records and gives one record.
type memLookups struct {
	mu     sync.Mutex
	stored []map[string]string
}

// Lookup returns a record for the key "+1555" of "crm".
func (m *memLookups) Lookup(_ context.Context, source, key string) (map[string]string, error) {
	if source == "crm" && key == "+1555" {
		return map[string]string{"name": "Ada", "vip": "1"}, nil
	}
	return nil, nil
}

// Store keeps a record.
func (m *memLookups) Store(_ context.Context, source string, r map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r["_source"] = source
	m.stored = append(m.stored, r)
	return nil
}

// TestEvents runs a Starlark and a Lua event script that read a record
// and store a note, and refuses a builtin that needs a call.
func TestEvents(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"end.star": `rec = lookup("crm", caller["from"])
if rec and rec["vip"] == "1":
    store("notes", {"number": caller["from"], "name": rec["name"], "seconds": caller["seconds"], "vip": True})
`,
		"end.lua": `local rec = lookup("crm", caller.from)
if rec ~= nil then store("notes", {number = caller.from, name = rec.name, seconds = caller.seconds}) end
`,
		"bad.star": `say("hello")`,
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := &memLookups{}
	ev, err := NewEvents(dir, 5*time.Second, m, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"from": "+1555", "seconds": 42}
	for _, f := range []string{"end.star", "end.lua"} {
		if err := ev.Run(context.Background(), f, data); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if len(m.stored) != 2 {
		t.Fatalf("%v", m.stored)
	}
	for _, r := range m.stored {
		if r["_source"] != "notes" || r["number"] != "+1555" || r["name"] != "Ada" || r["seconds"] != "42" {
			t.Errorf("%v", r)
		}
	}
	if m.stored[0]["vip"] != "true" {
		t.Errorf("vip %q", m.stored[0]["vip"])
	}
	if err := ev.Run(context.Background(), "bad.star", data); err == nil || !strings.Contains(err.Error(), "no call") {
		t.Errorf("bad.star: %v", err)
	}
	if err := ev.Run(context.Background(), "x.py", data); err == nil {
		t.Error("a .py file ran")
	}
}
