// Command screenshots serves the web GUI with demonstration data, for
// the screenshots of the documentation. shoot.js opens the pages and
// saves the images. The data is not real: the names, numbers and
// addresses are examples.
//
// Usage:
//
//	go run ./scripts/screenshots -addr 127.0.0.1:8099
//
// The administrator log-in is "admin" with the password "demo". The
// portal log-in is "nightowl" with the password "demo".
package main

import (
	"context"
	"flag"
	"log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/D-Modem/pbx/service/metrics"

	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/service/clients"
	"github.com/D-Modem/pbx/service/clients/clientstest"
	"github.com/D-Modem/pbx/system/store"
	_ "github.com/D-Modem/pbx/system/store/sqlite" // the SQLite driver
	"github.com/D-Modem/pbx/system/web"
)

// main makes a database in a temporary folder, fills it and serves the
// GUI until the process stops.
func main() {
	addr := flag.String("addr", "127.0.0.1:8099", "the listen address")
	flag.Parse()
	ctx := context.Background()

	dir, err := os.MkdirTemp("", "dpbx-demo")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	st, err := store.Open(ctx, "sqlite", filepath.Join(dir, "demo.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		log.Fatal(err)
	}
	tenant, err := st.Tenant(ctx, "default", true)
	if err != nil {
		log.Fatal(err)
	}
	if err := fill(ctx, st, tenant); err != nil {
		log.Fatal(err)
	}
	dirc, err := fillClients(ctx, st, tenant)
	if err != nil {
		log.Fatal(err)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("demo"), bcrypt.MinCost)
	if err != nil {
		log.Fatal(err)
	}
	now := time.Now()
	gui, err := web.New(web.Config{Addr: *addr, PasswordHash: string(hash), Portal: true}, web.Deps{
		Store: st, Tenant: tenant, Clients: dirc,
		Limits:     &clients.Limits{Default: clients.Limit{MinutesDay: 120, SessionsDay: 6, MBMonth: 500}},
		Log:        slog.New(slog.NewTextHandler(os.Stderr, nil)),
		Reload:     func(context.Context) error { return nil },
		Registered: registered(now),
		Calls:      func() []web.Call { return calls(now) },
		EndCall:    func(string) bool { return true },
		Wallboard:  func() metrics.Snapshot { return wallboard(now) },
	})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("serving the demonstration GUI on http://%s/", *addr)
	log.Fatal(http.ListenAndServe(*addr, gui))
}

// fill adds the extensions, trunks and routes.
//
//   - st: the database.
//   - tenant: the tenant of the rows.
func fill(ctx context.Context, st *store.Store, tenant int64) error {
	exts := []store.Extension{
		{Number: "201", Name: "Front desk", SIPUser: "201", SIPSecret: "x", Profile: "grandstream-dect", Enabled: true},
		{Number: "202", Name: "Workshop", SIPUser: "202", SIPSecret: "x", Profile: "grandstream-dect", Enabled: true, PIN: "1234"},
		{Number: "301", Name: "BBS node 1", SIPUser: "vg204-1", SIPSecret: "x", Profile: "cisco-vg204", ModemSafe: true, Enabled: true},
		{Number: "302", Name: "BBS node 2", SIPUser: "vg204-2", SIPSecret: "x", Profile: "cisco-vg204", ModemSafe: true, Enabled: true},
		{Number: "303", Name: "Fax", SIPUser: "vg204-3", SIPSecret: "x", Profile: "cisco-vg204", ModemSafe: true, Enabled: true},
		{Number: "304", Name: "Spare line", SIPUser: "vg204-4", SIPSecret: "x", Profile: "cisco-vg204", Enabled: false},
	}
	for _, e := range exts {
		if _, err := st.AddExtension(ctx, tenant, e); err != nil {
			return err
		}
	}
	trunks := []store.Trunk{
		{Name: "pstn", Host: "sip.example.net", Transport: "tls", User: "acct1001", Password: "x", Register: true, Expires: 600,
			Codecs: []string{"PCMU", "PCMA"}, Allow: []string{"1"}, Deny: []string{"1900", "1976"}, MaxCalls: 8, MaxCallsHour: 60,
			ModemSafe: true, Enabled: true},
		{Name: "backup", Host: "sip2.example.org", Transport: "udp", User: "pbx", Password: "x", Codecs: []string{"PCMU"},
			MaxCalls: 2, Enabled: true},
	}
	for _, t := range trunks {
		if _, err := st.AddTrunk(ctx, tenant, t); err != nil {
			return err
		}
	}
	routes := []store.Route{
		{Direction: store.DirectionLocal, Pattern: "_2XX", App: "app.dial", Enabled: true},
		{Direction: store.DirectionLocal, Pattern: "_1NXXNXXXXXX", App: "app.dial", Args: []string{"trunk=pstn"}, Enabled: true},
		{Direction: store.DirectionLocal, Pattern: "9901", App: "app.milliwatt", Enabled: true},
		{Direction: store.DirectionLocal, Pattern: "9950", App: "app.clock", Enabled: true},
		{Direction: store.DirectionIncoming, Pattern: "15552230100", App: "app.worker", Args: []string{"bbs"}, Enabled: true},
		{Direction: store.DirectionIncoming, Pattern: "15552230101", App: "app.worker", Args: []string{"ppp"}, Enabled: true},
		{Direction: store.DirectionIncoming, Pattern: "15552230102", App: "app.ivr", Args: []string{"main"}, Enabled: true},
	}
	for _, r := range routes {
		if _, err := st.AddRoute(ctx, tenant, r); err != nil {
			return err
		}
	}
	return nil
}

// fillClients adds the users of the BBS, their phone numbers, their
// past sessions and the sessions in progress.
//
// It returns the client directory.
//
//   - st: the database.
//   - tenant: the tenant of the clients.
func fillClients(ctx context.Context, st *store.Store, tenant int64) (*clients.Directory, error) {
	clients.DummyCost = bcrypt.MinCost
	err := clientstest.Make(ctx, st,
		clientstest.User{Name: "sysop", Password: "demo", Sysop: true},
		clientstest.User{Name: "nightowl", Password: "demo"},
		clientstest.User{Name: "packetrat", Password: "demo"},
		clientstest.User{Name: "zmodem", Password: "demo"},
		clientstest.User{Name: "newcaller", Password: "demo", Locked: true})
	if err != nil {
		return nil, err
	}
	d, err := clients.Open(ctx, st, tenant)
	if err != nil {
		return nil, err
	}
	for name, loc := range map[string]string{"sysop": "Basement", "nightowl": "Springfield", "packetrat": "Shelbyville", "zmodem": "Capital City"} {
		if _, err := st.Exec(ctx, "UPDATE users SET location = ?, logins = ?, last_login = ? WHERE name = ?",
			loc, len(name)*7, time.Now().Add(-time.Duration(len(name))*time.Hour).Unix(), name); err != nil {
			return nil, err
		}
	}
	for name, num := range map[string]string{"nightowl": "+15552234567", "packetrat": "+15553345678", "zmodem": "+15554456789"} {
		if err := d.AddNumber(ctx, name, num); err != nil {
			return nil, err
		}
	}
	// Past sessions of nightowl, for the portal.
	now := time.Now()
	for i := 1; i <= 6; i++ {
		start := now.Add(-time.Duration(i) * 9 * time.Hour)
		s := clients.Session{Client: "nightowl", Caller: "+15552234567", Protocol: "ppp", Address: "10.64.0.12",
			Started: start, Ended: start.Add(time.Duration(10+i*7) * time.Minute),
			Rate: "49333/31200", Modulation: "V.90", Link: "LAPM/V.42bis", BytesIn: int64(i) * 310_000, BytesOut: int64(i) * 2_400_000}
		if err := d.AddSession(ctx, s); err != nil {
			return nil, err
		}
	}
	// The sessions in progress, for the online page.
	online := []clients.Session{
		{Client: "nightowl", Caller: "+15552234567", Protocol: "ppp", Address: "10.64.0.12", Started: now.Add(-23 * time.Minute),
			Rate: "50666/31200", Modulation: "V.90", Link: "LAPM/V.42bis"},
		{Client: "packetrat", Caller: "+15553345678", Protocol: "ppp", Address: "10.64.0.13", Started: now.Add(-71 * time.Minute),
			Rate: "28800", Modulation: "V.34", Link: "LAPM/V.42bis"},
	}
	for i, s := range online {
		id, err := d.GoOnline(ctx, s, "pbx1", 4100+i)
		if err != nil {
			return nil, err
		}
		if _, err := d.Beat(ctx, id, int64(i+1)*840_000, int64(i+1)*6_900_000); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// registered returns the registrations of the extensions that are
// online in the demonstration.
//
//   - now: the time of the start.
func registered(now time.Time) func(string) (web.Registration, bool) {
	regs := map[string]string{"201": "192.0.2.21", "202": "192.0.2.21", "vg204-1": "192.0.2.40", "vg204-2": "192.0.2.40", "vg204-3": "192.0.2.40"}
	return func(user string) (web.Registration, bool) {
		ip, ok := regs[user]
		if !ok {
			return web.Registration{}, false
		}
		return web.Registration{Contact: "sip:" + user + "@" + ip + ":5060", Source: ip + ":5060", Expires: now.Add(50 * time.Minute)}, true
	}
}

// calls returns the calls that run in the demonstration.
//
//   - now: the time of the start.
func calls(now time.Time) []web.Call {
	return []web.Call{
		{ID: "a84f1c02@pbx1", From: "+15552234567", Trunk: "pstn", Dest: "15552230101", App: "app.worker", Start: now.Add(-23 * time.Minute)},
		{ID: "77d0e9b3@pbx1", From: "+15553345678", Trunk: "pstn", Dest: "15552230101", App: "app.worker", Start: now.Add(-71 * time.Minute)},
		{ID: "c1e6a510@pbx1", From: "201", Dest: "202", App: "app.dial", Start: now.Add(-3 * time.Minute)},
		{ID: "0b93f2d7@pbx1", From: "202", Dest: "9950", App: "app.clock", Start: now.Add(-20 * time.Second)},
	}
}

// wallboard returns the demonstration state of the wallboard.
//
//   - now: the time of the snapshot.
func wallboard(now time.Time) metrics.Snapshot {
	return metrics.Snapshot{
		Time: now, Calls: 9, ByOrigin: map[string]int{metrics.OriginTrunk: 5, metrics.OriginUser: 4},
		Registrations: 23,
		Queues: []metrics.Queue{
			{Name: "sales", Waiting: 1, Longest: 18 * time.Second, Members: 3, Busy: 2},
			{Name: "support", Waiting: 3, Longest: 84 * time.Second, Members: 4, Busy: 4},
		},
		Conferences: []metrics.Conference{{Name: "staff", Members: 4}},
		Today:       metrics.Today{Calls: 212, Inbound: 147, Answered: 139, Missed: 8, AvgAnswer: 11 * time.Second, LongestAnswer: 96 * time.Second, AvgMOS: 4.31, PoorCalls: 2},
	}
}
