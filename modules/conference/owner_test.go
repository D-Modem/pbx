package conference

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module/moduletest"
)

// TestOwner checks the changes of a room owner: only the owner sees
// and changes the room, a new PIN works on the phone, a locked room
// refuses callers, and the file keeps the changes.
func TestOwner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	file := filepath.Join(t.TempDir(), "conference.json")
	cfg := Config{File: file, Rooms: map[string]RoomConfig{
		"ann": {Owner: "201", PIN: "1111", Quiet: true},
		"bob": {Owner: "202"},
		"all": {},
	}}
	a := newApp(cfg)
	if got := a.Owned("201"); len(got) != 1 || got[0].Name != "ann" || got[0].PIN != "1111" {
		t.Fatalf("owned by 201: %+v", got)
	}
	if a.Owned("") != nil {
		t.Fatal("rooms with no owner are owned by the empty user")
	}
	if err := a.SetPIN("202", "ann", "2222"); !errors.Is(err, errNotOwner) {
		t.Fatalf("202 changed the PIN of 201: %v", err)
	}
	for _, bad := range []string{"12", "12345678901234", "12a4"} {
		if err := a.SetPIN("201", "ann", bad); err == nil {
			t.Errorf("PIN %q: no error", bad)
		}
	}
	if err := a.SetPIN("201", "ann", "2468"); err != nil {
		t.Fatal(err)
	}

	// The new PIN opens the room.
	c, _ := start(ctx, a, "ann")
	time.Sleep(300 * time.Millisecond)
	for _, k := range "2468#" {
		press(c, byte(k))
	}
	waitMembers(t, a, "ann", 1)
	if got := a.Owned("201"); len(got[0].Members) != 1 {
		t.Fatalf("members: %+v", got[0].Members)
	}

	// A locked room refuses a new caller.
	if err := a.SetLocked("201", "ann", true); err != nil {
		t.Fatal(err)
	}
	c2 := moduletest.NewMediaCall()
	if err := a.Run(ctx, c2, []string{"ann"}); !errors.Is(err, errLocked) || c2.Cause != causeRejected {
		t.Fatalf("locked room: %v, cause %d", err, c2.Cause)
	}

	// A new instance reads the file.
	b := &App{cfg: cfg}
	if err := b.loadState(); err != nil {
		t.Fatal(err)
	}
	if got := b.Owned("201"); !got[0].Locked || got[0].PIN != "2468" {
		t.Fatalf("after a restart: %+v", got[0])
	}
}
