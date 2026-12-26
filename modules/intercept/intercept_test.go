package intercept

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// testHost gives a configuration and records the texts that the app
// says.
type testHost struct {
	moduletest.Host
	cfg   string
	mu    sync.Mutex
	texts []string
}

func (h *testHost) Decode(v any) error { return json.Unmarshal([]byte(h.cfg), v) }
func (h *testHost) Speak(_ context.Context, text string) ([]int16, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.texts = append(h.texts, text)
	return make([]int16, 160), nil
}

// setup loads app.intercept with one changed number to 5550199, and
// 5550111 to 5550122 with connect.
func setup(t *testing.T) (*App, *testHost) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "changed.json")
	h := &testHost{cfg: fmt.Sprintf(`{"file": %q, "repeat": 1, "messages": {"blocked": "No calls to {number}."}}`, file)}
	a := new(App)
	if err := a.Provision(h); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []Change{{Old: "5550100", New: "5550199"}, {Old: "5550111", New: "5550122", Connect: true}} {
		if err := a.Changes().Put(ch); err != nil {
			t.Fatal(err)
		}
	}
	return a, h
}

// TestIntercept checks the message and the cause of each kind, and the
// connect of a changed number.
func TestIntercept(t *testing.T) {
	a, h := setup(t)
	for _, tc := range []struct {
		args  []string
		cause int
		text  string
		jump  string
	}{
		{[]string{"auto", "5550123"}, 1, "The number you have dialed, 5, 5, 5, 0, 1, 2, 3, is not in service. Please check the number and dial again.", ""},
		{[]string{"auto", "5550100"}, 22, "The number you have dialed, 5, 5, 5, 0, 1, 0, 0, has been changed. The new number is 5, 5, 5, 0, 1, 9, 9.", ""},
		{[]string{"blocked", "900"}, 21, "No calls to 9, 0, 0.", ""},
		{[]string{"congestion"}, 34, "All circuits are busy now. Please try your call again later.", ""},
		{[]string{"auto", "5550111"}, 0, "", "5550122"},
	} {
		h.texts = nil
		call := moduletest.NewMediaCall()
		err := a.Run(context.Background(), call, tc.args)
		if tc.jump != "" {
			g, ok := errors.AsType[*module.Goto](err)
			if !ok || g.Exten != tc.jump {
				t.Errorf("%v: %v, want a goto to %s", tc.args, err, tc.jump)
			}
			continue
		}
		if err != nil || call.Cause != tc.cause || !call.Answered {
			t.Errorf("%v: err %v, cause %d, answered %v", tc.args, err, call.Cause, call.Answered)
		}
		if len(h.texts) != 1 || h.texts[0] != tc.text {
			t.Errorf("%v: said %q", tc.args, h.texts)
		}
	}
	for _, bad := range [][]string{nil, {"nope", "1"}, {"changed", "5550123"}} {
		if err := a.Run(context.Background(), moduletest.NewMediaCall(), bad); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}

// TestChanges checks the table: the end time, a reload from the file,
// a delete and the refused numbers.
func TestChanges(t *testing.T) {
	file := filepath.Join(t.TempDir(), "changed.json")
	c, err := OpenChanges(file)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := c.Put(Change{Old: "201", New: "301", Until: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Get("201", now); !ok {
		t.Error("201 before the end: no change")
	}
	if _, ok := c.Get("201", now.Add(2*time.Hour)); ok {
		t.Error("201 after the end: change")
	}
	c2, err := OpenChanges(file)
	if err != nil || len(c2.List()) != 1 || c2.List()[0].New != "301" {
		t.Fatalf("reload: %v %v", c2.List(), err)
	}
	for _, bad := range []Change{{Old: "201", New: "201"}, {Old: "", New: "1"}, {Old: "20<1", New: "1"}} {
		if c.Put(bad) == nil {
			t.Errorf("%+v passed", bad)
		}
	}
	if err := c.Delete("201"); err != nil || len(c.List()) != 0 {
		t.Errorf("delete: %v %v", err, c.List())
	}
	if !errors.Is(c.Delete("201"), ErrNoChange) {
		t.Error("delete again: no ErrNoChange")
	}
}
