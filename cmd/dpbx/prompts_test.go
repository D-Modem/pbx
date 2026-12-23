package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/media/prompt"
)

// TestFetchPromptsList checks that "-fetch-prompts list" shows the
// catalogue with the licenses, and that an unknown set is an error.
func TestFetchPromptsList(t *testing.T) {
	var b strings.Builder
	if err := runFetchPrompts(context.Background(), "list", t.TempDir(), &b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"asterisk-core-en", "CC-BY-SA-3.0", "debian-de", "GPL-2.0"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the list has no %q:\n%s", want, b.String())
		}
	}
	if runFetchPrompts(context.Background(), "klingon", t.TempDir(), io.Discard) == nil {
		t.Error("no error for an unknown set")
	}
}

// TestPromptsConfig checks that no "prompts" object and no default
// folder give no prompts, and that an object gives a library.
func TestPromptsConfig(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Chdir(t.TempDir())
	if prompts(nil, log) != nil {
		t.Error("prompts with no object and no folder")
	}
	if prompts(&prompt.LibraryConfig{Dir: t.TempDir()}, log) == nil {
		t.Error("no prompts for an object")
	}
}
