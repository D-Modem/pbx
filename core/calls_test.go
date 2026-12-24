package core

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module/moduletest"
)

// pipeCall is a call with an empty pipe as its media, so that app.echo
// runs until its context ends.
type pipeCall struct {
	moduletest.Call
	pipe *media.Pipe
}

// Media returns the pipe.
func (c *pipeCall) Media() media.Endpoint { return c.pipe }

// TestDialplanCalls lists a running call and ends it.
func TestDialplanCalls(t *testing.T) {
	d, err := NewDialplan(map[string]Target{"600": {App: "app.echo"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	call := &pipeCall{pipe: media.NewPipe(media.G711u20, 1)}
	done := make(chan error, 1)
	go func() { done <- d.Route(context.Background(), call, "600") }()

	var calls []CallInfo
	for deadline := time.Now().Add(5 * time.Second); len(calls) == 0; calls = d.Calls() {
		if time.Now().After(deadline) {
			t.Fatal("the call is not in Calls")
		}
		time.Sleep(time.Millisecond)
	}
	if c := calls[0]; c.ID != "test" || c.Dest != "600" || c.App != "app.echo" || c.From != "test" || !c.Authenticated {
		t.Fatalf("call %+v", c)
	}
	if d.EndCall("other") {
		t.Error("EndCall found a call that does not exist")
	}
	if !d.EndCall("test") {
		t.Fatal("EndCall did not find the call")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the app did not stop after EndCall")
	}
	if n := len(d.Calls()); n != 0 {
		t.Fatalf("%d calls after the end, want 0", n)
	}
}

// TestDialplanRedirect moves a running call to a new number, and the
// call goes on there.
func TestDialplanRedirect(t *testing.T) {
	d, err := NewDialplan(map[string]Target{"600": {App: "app.echo"}, "601": {App: "app.echo"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	call := &pipeCall{pipe: media.NewPipe(media.G711u20, 1)}
	done := make(chan error, 1)
	go func() { done <- d.Route(context.Background(), call, "600") }()

	// waitDest waits until the call runs the route of dest.
	waitDest := func(dest string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			if calls := d.Calls(); len(calls) == 1 && calls[0].Dest == dest {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the call does not run %s: %+v", dest, d.Calls())
			}
		}
	}
	waitDest("600")
	if d.Redirect("other", "", "601") {
		t.Error("Redirect found a call that does not exist")
	}
	if !d.Redirect("test", "", "601") {
		t.Fatal("Redirect did not find the call")
	}
	waitDest("601")
	d.EndCall("test")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not stop after EndCall")
	}
}
