package main

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/D-Modem/pbx/protocol/ppp"
	"github.com/D-Modem/pbx/service/clients"
	"github.com/D-Modem/pbx/service/clients/clientstest"
	"github.com/D-Modem/pbx/system/store"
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

	cl, err := openPPPClients(ctx, sc, nil, slog.New(slog.DiscardHandler))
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

	// The online list.
	cl.ctx = ctx
	s := n.session(time.Time{})
	id := cl.GoOnline(s)
	if id == 0 || cl.Beat(id, 1, 2) {
		t.Fatalf("online: id %d", id)
	}
	if list, err := cl.d.ListOnline(ctx, clients.OnlineStale); err != nil || len(list) != 1 || list[0].PID != os.Getpid() {
		t.Fatalf("online list: %+v, %v", list, err)
	}
	if err := cl.d.Kick(ctx, id); err != nil || !cl.Beat(id, 1, 2) {
		t.Errorf("kick: %v", err)
	}
	cl.GoOffline(id)

	// The limits refuse a client who used them, and give the rest.
	cl.ctx = ctx
	cl.limits = &clients.Limits{Default: clients.Limit{SessionsDay: 1}}
	if cl.Check("caller", "secret") {
		t.Error("the check accepts a client over the session limit")
	}
	cl.limits = &clients.Limits{Default: clients.Limit{MinutesDay: 10}}
	if !cl.Check("caller", "secret") {
		t.Fatal("the check refuses a client under the limit")
	}
	if a := cl.Allowance("caller"); !a.HasTime || a.Time > 9*time.Minute || a.Time < 8*time.Minute {
		t.Errorf("allowance: %+v", a)
	}
}

// TestEnforce checks that a session ends when the client used its
// time or its data.
func TestEnforce(t *testing.T) {
	cl := &fakeClients{}
	log := slog.New(slog.DiscardHandler)
	for name, a := range map[string]clients.Allowance{
		"time":  {Time: 20 * time.Millisecond, HasTime: true},
		"bytes": {Bytes: 1, HasBytes: true},
	} {
		l := upLink(t, cl)
		l.BytesIn.Add(10)
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { enforce(ctx, l, a, nil, stop, 10*time.Millisecond, log); close(done) }()
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Errorf("%s: the session did not end", name)
		}
		<-done
	}

	// With bytes left, the session continues.
	l := upLink(t, cl)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	ended := false
	beats := 0
	enforce(ctx, l, clients.Allowance{Bytes: 1 << 30, HasBytes: true}, func() bool { beats++; return false }, func() { ended = true }, 10*time.Millisecond, log)
	if ended || beats == 0 {
		t.Errorf("the session ended with bytes left (%v), or no beat (%d)", ended, beats)
	}

	// A sysop ends the session.
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	enforce(ctx, l, clients.Allowance{}, func() bool { return true }, stop, 10*time.Millisecond, log)
	if ctx.Err() == nil {
		t.Error("a kick did not end the session")
	}
}

// fakeClients accepts the user "caller" with the password "secret".
type fakeClients struct{}

func (fakeClients) Check(user, pw string) bool         { return user == "caller" && pw == "secret" }
func (fakeClients) Record(clients.Session)             {}
func (fakeClients) Allowance(string) clients.Allowance { return clients.Allowance{} }
func (fakeClients) GoOnline(clients.Session) int64     { return 0 }
func (fakeClients) Beat(int64, int64, int64) bool      { return false }
func (fakeClients) GoOffline(int64)                    {}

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
