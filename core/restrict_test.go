package core

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
)

// roomRule restricts the user "test" to the context "lobby".
type roomRule struct{}

// UserContext returns "lobby" for "test".
func (roomRule) UserContext(user string) (string, bool) { return "lobby", user == "test" }

// TestRestrictor routes the call of a restricted user in the context of
// the restrictor.
func TestRestrictor(t *testing.T) {
	d, err := NewDialplan(map[string]Target{"600": {App: "app.echo"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.SetContexts(map[string]Context{"lobby": {Routes: map[string]Target{"600": {App: "app.echo"}}}}); err != nil {
		t.Fatal(err)
	}
	d.SetRestrictor(roomRule{})
	call := &pipeCall{pipe: media.NewPipe(media.G711u20, 1)}
	done := make(chan error, 1)
	go func() { done <- d.Route(context.Background(), call, "600") }()
	for deadline := time.Now().Add(5 * time.Second); len(d.Calls()) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the call is not in Calls")
		}
	}
	if c := d.Calls()[0]; c.Context != "lobby" {
		t.Errorf("context %q, want lobby", c.Context)
	}
	d.EndCall("test")
	<-done
	d.SetRestrictor(nil)
}
