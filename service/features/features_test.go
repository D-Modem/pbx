package features

import (
	"context"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
	_ "github.com/D-Modem/pbx/system/store/sqlite"
)

// check sets, reads and clears the settings of a user in f.
func check(t *testing.T, f module.Features) {
	t.Helper()
	ctx := context.Background()
	if got, err := f.UserFeatures(ctx, "201"); err != nil || got != (module.UserFeatures{}) {
		t.Fatalf("new user: %+v, %v", got, err)
	}
	want := module.UserFeatures{DND: true, ForwardBusy: "202", ForwardNoAnswer: "15551230000"}
	for range 2 { // the second time changes the row
		if err := f.SetUserFeatures(ctx, "201", want); err != nil {
			t.Fatal(err)
		}
		if got, err := f.UserFeatures(ctx, "201"); err != nil || got != want {
			t.Fatalf("got %+v, %v; want %+v", got, err, want)
		}
		want.DND = false
	}
	if got, _ := f.UserFeatures(ctx, "202"); got != (module.UserFeatures{}) {
		t.Fatalf("another user got %+v", got)
	}
	if err := f.SetUserFeatures(ctx, "201", module.UserFeatures{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.UserFeatures(ctx, "201"); got != (module.UserFeatures{}) {
		t.Fatalf("after clear: %+v", got)
	}
}

// TestMemory checks the memory settings.
func TestMemory(t *testing.T) { check(t, new(Memory)) }

// TestStore checks the settings in SQLite, and that two tenants have
// separate settings.
func TestStore(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	a, _ := st.Tenant(ctx, "a", true)
	b, _ := st.Tenant(ctx, "b", true)
	check(t, NewStore(st, a))
	if err := NewStore(st, b).SetUserFeatures(ctx, "201", module.UserFeatures{DND: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := NewStore(st, a).UserFeatures(ctx, "201"); got.DND {
		t.Fatal("tenant a sees the setting of tenant b")
	}
}
