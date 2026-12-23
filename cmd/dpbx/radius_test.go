package main

import (
	"context"
	"log/slog"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/clients"
	"github.com/D-Modem/pbx/service/clients/clientstest"
	"github.com/D-Modem/pbx/service/radius"
	"github.com/D-Modem/pbx/system/store"
)

// testDirectory returns a client directory in a new SQLite database
// with the user "caller" and the password "secret".
func testDirectory(t *testing.T) *clients.Directory {
	t.Helper()
	clients.DummyCost = 4
	ctx := context.Background()
	sc := &storeConfig{Database: "sqlite", DSN: filepath.Join(t.TempDir(), "dpbx.db")}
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
	if err := clientstest.Make(ctx, st, clientstest.User{Name: "caller", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	d, st2, err := openClients(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st2.Close() })
	return d
}

// TestRADIUSHandler checks the log-in, the accounting, the online list,
// the disconnect and the end of idle sessions.
func TestRADIUSHandler(t *testing.T) {
	ctx := context.Background()
	d := testDirectory(t)
	rc := &radiusConfig{Limits: &clients.Limits{Default: clients.Limit{MinutesDay: 10, MBMonth: 1}}}
	h := newRADIUSHandler(ctx, d, rc, nil, slog.New(slog.DiscardHandler))
	var mu sync.Mutex
	var kicked []string
	h.disconnect = func(_ context.Context, nas netip.Addr, _ *radius.Client, attrs []radius.Attr) error {
		mu.Lock()
		defer mu.Unlock()
		for _, a := range attrs {
			if a.Type == radius.AttrAcctSessionID {
				kicked = append(kicked, string(a.Value))
			}
		}
		return nil
	}
	nasClient := &radius.Client{Prefix: netip.MustParsePrefix("10.0.0.0/8"), Secret: []byte("0123456789abcdef")}
	from := netip.MustParseAddrPort("10.0.0.2:4000")
	req := func(code byte, attrs ...radius.Attr) *radius.Request {
		return &radius.Request{Packet: &radius.Packet{Code: code, Attrs: attrs}, Client: nasClient, From: from}
	}
	str := func(t byte, s string) radius.Attr { return radius.Attr{Type: t, Value: []byte(s)} }
	num := func(t byte, n uint32) radius.Attr {
		return radius.Attr{Type: t, Value: []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}}
	}

	// Access.
	r := req(radius.CodeAccessRequest, str(radius.AttrUserName, "caller"))
	r.Password = "secret"
	resp := h.Access(ctx, r)
	if to, ok := resp.Uint32(radius.AttrSessionTimeout); resp.Code != radius.CodeAccessAccept || !ok || to != 600 {
		t.Fatalf("accept: code %d, Session-Timeout %d", resp.Code, to)
	}
	r.Password = "wrong"
	if resp := h.Access(ctx, r); resp.Code != radius.CodeAccessReject {
		t.Errorf("wrong password: code %d", resp.Code)
	}

	// Two sessions start; one goes over the data limit.
	for _, id := range []string{"s1", "s2"} {
		h.Accounting(ctx, req(radius.CodeAccountingRequest, num(radius.AttrAcctStatusType, radius.AcctStart),
			str(radius.AttrUserName, "caller"), str(radius.AttrAcctSessionID, id), num(radius.AttrFramedProtocol, 1),
			str(radius.AttrCallingStationID, "5551234"), num(radius.AttrFramedIPAddress, 0x0a4d000a)))
	}
	list, err := d.ListOnline(ctx, clients.OnlineStale)
	if err != nil || len(list) != 2 || list[0].Protocol != "ppp" || list[0].Address != "10.77.0.10" || list[0].Host != "radius:10.0.0.2" {
		t.Fatalf("online: %+v, %v", list, err)
	}
	h.Accounting(ctx, req(radius.CodeAccountingRequest, num(radius.AttrAcctStatusType, radius.AcctInterim),
		str(radius.AttrUserName, "caller"), str(radius.AttrAcctSessionID, "s1"), num(radius.AttrAcctOutputOctets, 2_000_000)))
	h.tick(ctx)
	h.tick(ctx) // only one disconnect for each session
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(kicked) != 1 || kicked[0] != "s1" {
		t.Errorf("disconnect over the data limit: %v", kicked)
	}
	mu.Unlock()

	// A sysop ends s2 (s1 has a disconnect already).
	list, _ = d.ListOnline(ctx, clients.OnlineStale)
	for _, o := range list {
		if err := d.Kick(ctx, o.ID); err != nil {
			t.Fatal(err)
		}
	}
	h.tick(ctx)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(kicked) != 2 || kicked[1] != "s2" {
		t.Errorf("disconnect by a sysop: %v", kicked)
	}
	mu.Unlock()

	// s1 stops: it goes to the usage history.
	h.Accounting(ctx, req(radius.CodeAccountingRequest, num(radius.AttrAcctStatusType, radius.AcctStop),
		str(radius.AttrUserName, "caller"), str(radius.AttrAcctSessionID, "s1"), num(radius.AttrAcctSessionTime, 90),
		num(radius.AttrAcctOutputOctets, 2_000_000), num(radius.AttrAcctOutputGigawords, 1)))
	got, err := d.Sessions(ctx, "caller", 5)
	if err != nil || len(got) != 1 || got[0].BytesOut != 1<<32+2_000_000 || got[0].Duration().Round(time.Second) != 90*time.Second {
		t.Fatalf("sessions after stop: %+v, %v", got, err)
	}

	// The NAS restarts: s2 ends.
	h.Accounting(ctx, req(radius.CodeAccountingRequest, num(radius.AttrAcctStatusType, radius.AcctOn)))
	if list, _ := d.ListOnline(ctx, clients.OnlineStale); len(list) != 0 {
		t.Errorf("online after Accounting-On: %+v", list)
	}
	if got, _ := d.Sessions(ctx, "caller", 5); len(got) != 2 {
		t.Errorf("sessions after Accounting-On: %d", len(got))
	}

	// A session with no accounting for the idle time ends.
	h.idle = time.Millisecond
	h.Accounting(ctx, req(radius.CodeAccountingRequest, num(radius.AttrAcctStatusType, radius.AcctStart),
		str(radius.AttrUserName, "caller"), str(radius.AttrAcctSessionID, "s3")))
	time.Sleep(5 * time.Millisecond)
	h.tick(ctx)
	if got, _ := d.Sessions(ctx, "caller", 5); len(got) != 3 {
		t.Errorf("sessions after idle: %d", len(got))
	}
}

// TestRADIUSConfig checks the client list of the configuration.
func TestRADIUSConfig(t *testing.T) {
	rc := &radiusConfig{Clients: []radiusClientConfig{{Address: "192.168.1.7", Secret: "0123456789abcdef"}, {Address: "10.1.2.3/8", Secret: "0123456789abcdef", DisconnectPort: 3799}}}
	cl, err := rc.radiusClients()
	if err != nil || cl[0].Prefix.String() != "192.168.1.7/32" || cl[1].Prefix.String() != "10.0.0.0/8" || cl[1].DisconnectPort != 3799 {
		t.Fatalf("clients: %+v, %v", cl, err)
	}
	for _, bad := range []radiusConfig{{}, {Clients: []radiusClientConfig{{Address: "x", Secret: "0123456789abcdef"}}}, {Clients: []radiusClientConfig{{Address: "10.0.0.1", Secret: "short"}}}} {
		if _, err := bad.radiusClients(); err == nil {
			t.Errorf("no error for %+v", bad)
		}
	}
}
