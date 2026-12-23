package core

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/D-Modem/pbx/module"
)

// TestInbox opens an inbox, gives it a message, and closes it.
func TestInbox(t *testing.T) {
	sw := NewSwitch(slog.New(slog.DiscardHandler))
	got := make(chan module.Text, 1)
	closeInbox, err := sw.OpenInbox("tty-1", func(t module.Text) { got <- t })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sw.OpenInbox("tty-1", func(module.Text) {}); !errors.Is(err, module.ErrInboxTaken) {
		t.Errorf("second open: %v", err)
	}
	if !sw.TakeText("tty-1", module.Text{Body: "hi"}) || (<-got).Body != "hi" {
		t.Error("no message")
	}
	closeInbox()
	closeInbox()
	if sw.TakeText("tty-1", module.Text{}) {
		t.Error("a closed inbox took a message")
	}
}
