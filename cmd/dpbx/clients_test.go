package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/D-Modem/pbx/clients"
	"github.com/D-Modem/pbx/clients/clientstest"
	"github.com/D-Modem/pbx/store"
)

// TestClientCheck checks the PAP check of "dpbx -ppp" against the users
// table of the BBS in a SQLite file.
func TestClientCheck(t *testing.T) {
	clients.DummyCost = 4
	ctx := context.Background()
	sc := &storeConfig{Database: "sqlite", DSN: filepath.Join(t.TempDir(), "dpbx.db")}
	if _, _, err := openClients(ctx, nil); err == nil {
		t.Error("no error with no store")
	}
	st, err := store.Open(ctx, sc.Database, sc.DSN)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Tenant(ctx, "default", true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openClients(ctx, sc); err == nil {
		t.Error("no error with no users table")
	}
	if err := clientstest.Make(ctx, st, clientstest.User{Name: "caller", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	check, closeDB, err := clientCheck(ctx, sc, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	if !check("caller", "secret") || check("caller", "wrong") || check("nobody", "secret") {
		t.Error("the check does not agree with the users table")
	}
}
