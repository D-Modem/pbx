package ivr

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/phonebook"
)

// bookHost is a host with a fake speech engine and a phonebook.
type bookHost struct {
	*speaker
	*phonebook.Book
}

// TestDirectory checks one match, a list, the operator key, the last
// name option and no match.
func TestDirectory(t *testing.T) {
	book, err := phonebook.New([]module.Contact{
		{Name: "Ada Lovelace", Number: "201"},
		{Name: "Jasper Kay", Number: "202"},
		{Name: "Grace Hopper", Number: "203"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := bookHost{new(speaker), book}
	app := load(t, "app.directory", h)
	ctx := context.Background()
	dial := func(keys string, args ...string) (*module.Goto, *moduletest.MediaCall) {
		t.Helper()
		c := moduletest.NewMediaCall()
		done := make(chan error, 1)
		go func() { done <- app.Run(ctx, c, args) }()
		firstFrame(t, c)
		press(c, keys)
		g, _ := errors.AsType[*module.Goto](<-done)
		return g, c
	}

	// One match: J A S is Jasper.
	if g, _ := dial("527#", "context=office"); g == nil || g.Exten != "202" || g.Context != "office" {
		t.Errorf("one match: goto %+v", g)
	}
	if !slices.Contains(h.said(), "Calling Jasper Kay.") {
		t.Errorf("said %q", h.said())
	}
	// Two matches for 5 (J K L): the list, then key 1 for the first.
	c := moduletest.NewMediaCall()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx, c, nil) }()
	firstFrame(t, c)
	press(c, "5#")
	waitSaid(t, h.speaker, "For Ada Lovelace, press 1. For Jasper Kay, press 2.")
	press(c, "1")
	if g, ok := errors.AsType[*module.Goto](<-done); !ok || g.Exten != "201" {
		t.Errorf("list: goto %+v", g)
	}
	// 0 is the operator.
	if g, _ := dial("0#"); g == nil || g.Exten != "o" {
		t.Errorf("operator: goto %+v", g)
	}
	// "last": J A S is not a last name. No match, and no more tries.
	if g, c := dial("527#", "last", "tries=1"); g != nil || c.Cause != 16 {
		t.Errorf("last: goto %+v, cause %d", g, c.Cause)
	}
	if !slices.Contains(h.said(), "No name matches.") {
		t.Errorf("said %q", h.said())
	}
}

// waitSaid waits until the speech engine got a text.
func waitSaid(t *testing.T, s *speaker, text string) {
	t.Helper()
	for range 200 {
		if slices.Contains(s.said(), text) {
			return
		}
		sleep()
	}
	t.Fatalf("never said %q; said %q", text, s.said())
}

// sleep waits 10 ms.
func sleep() { <-time.After(10 * time.Millisecond) }
