package module

import (
	"errors"
	"log/slog"
	"slices"
	"testing"
)

// fake is a test module that records its lifecycle calls.
type fake struct {
	id    string
	calls []string
	fail  string // the lifecycle step that returns an error
}

func (f *fake) ModuleInfo() Info { return Info{ID: f.id} }

func (f *fake) step(name string) error {
	f.calls = append(f.calls, name)
	if f.fail == name {
		return errors.New(name + " failed")
	}
	return nil
}

func (f *fake) Provision(Host) error { return f.step("provision") }
func (f *fake) Validate() error      { return f.step("validate") }
func (f *fake) Close() error         { return f.step("close") }

// nopHost is a Host with no configuration.
type nopHost struct{}

func (nopHost) Logger() *slog.Logger { return slog.Default() }
func (nopHost) Decode(any) error     { return nil }

// register adds a fake module for one test and removes it after.
func register(t *testing.T, f *fake) {
	t.Helper()
	Register(Info{ID: f.id, New: func() Module { return f }})
	t.Cleanup(func() { unregister(f.id) })
}

func TestRegisterLookupList(t *testing.T) {
	register(t, &fake{id: "app.b"})
	register(t, &fake{id: "app.a"})
	register(t, &fake{id: "service.c"})

	if _, ok := Lookup("app.a"); !ok {
		t.Fatal("Lookup(app.a): not found")
	}
	var got []string
	for _, i := range List(KindApp) {
		got = append(got, i.ID)
	}
	if want := []string{"app.a", "app.b"}; !slices.Equal(got, want) {
		t.Fatalf("List(app) = %v, want %v", got, want)
	}
}

func TestRegisterRejects(t *testing.T) {
	register(t, &fake{id: "app.dup"})
	newFn := func() Module { return nil }
	for _, tc := range []struct {
		name string
		info Info
	}{
		{"duplicate", Info{ID: "app.dup", New: newFn}},
		{"no dot", Info{ID: "echo", New: newFn}},
		{"empty name", Info{ID: "app.", New: newFn}},
		{"unknown kind", Info{ID: "codec.g729", New: newFn}},
		{"no New", Info{ID: "app.nonew"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("Register did not panic")
				}
			}()
			Register(tc.info)
		})
	}
}

func TestLoadLifecycle(t *testing.T) {
	for _, tc := range []struct {
		fail    string
		want    []string
		wantErr bool
	}{
		{"", []string{"provision", "validate"}, false},
		{"provision", []string{"provision"}, true},
		{"validate", []string{"provision", "validate", "close"}, true},
	} {
		t.Run("fail="+tc.fail, func(t *testing.T) {
			f := &fake{id: "service.life", fail: tc.fail}
			register(t, f)
			_, err := Load(f.id, nopHost{})
			if (err != nil) != tc.wantErr {
				t.Fatalf("Load error = %v, want error %v", err, tc.wantErr)
			}
			if !slices.Equal(f.calls, tc.want) {
				t.Fatalf("calls = %v, want %v", f.calls, tc.want)
			}
		})
	}
	if _, err := Load("app.missing", nopHost{}); err == nil {
		t.Fatal("Load of a missing module: no error")
	}
}

// TestAnswerInbox checks the inbox address and the short answers.
func TestAnswerInbox(t *testing.T) {
	if got := AnswerInbox("+1 (555) 123-4567"); got != "answer-15551234567" {
		t.Errorf("inbox %q", got)
	}
	for body, want := range map[string]bool{"4": true, " 9\n": true, "0": false, "10": false, "yes": false, "": false} {
		if IsAnswer(body) != want {
			t.Errorf("IsAnswer(%q) is %v", body, !want)
		}
	}
}
