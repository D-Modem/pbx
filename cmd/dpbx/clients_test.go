package main

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/D-Modem/pbx/clients"
	"github.com/D-Modem/pbx/clients/clientstest"
	"github.com/D-Modem/pbx/ppp"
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

	cl, err := openPPPClients(ctx, sc, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	if !cl.Check("caller", "secret") || cl.Check("caller", "wrong") || cl.Check("nobody", "secret") {
		t.Error("the check does not agree with the users table")
	}

	// A session goes to the usage history, also after the call context
	// ended.
	t.Setenv("DMODEM_RATE", "56000/41333")
	t.Setenv("DMODEM_PROTOCOL", "LAPM")
	t.Setenv("DMODEM_COMPRESSION", "V.42bis")
	n := &tunNet{link: upLink(t, cl), started: time.Now().Add(-time.Minute)}
	cctx, cancel := context.WithCancel(ctx)
	cl.ctx = cctx
	cancel()
	cl.Record(n.session(time.Now()))
	got, err := cl.d.Sessions(ctx, "caller", 5)
	if err != nil || len(got) != 1 || got[0].Rate != "56000/41333" || got[0].Link != "LAPM/V.42bis" || got[0].Protocol != "ppp" {
		t.Fatalf("sessions: %+v, %v", got, err)
	}
}

// upLink brings up a PPP link with the PAP check of cl and the user
// "caller", and returns the server side.
func upLink(t *testing.T, cl pppClients) *ppp.Link {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	up := make(chan *ppp.Link, 1)
	local, remote := netip.MustParseAddr("10.77.0.1"), netip.MustParseAddr("10.77.0.10")
	go ppp.Serve(ctx, a, ppp.Config{Auth: ppp.AuthPAP, Check: check(cl), Local: local, Remote: remote, OnUp: func(l *ppp.Link) { up <- l }})
	go ppp.Serve(ctx, b, ppp.Config{User: "caller", Password: "secret"})
	select {
	case l := <-up:
		return l
	case <-time.After(10 * time.Second):
		t.Fatal("the link did not come up")
	}
	return nil
}
