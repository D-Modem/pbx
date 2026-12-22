package clients

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/clients/clientstest"
	"github.com/D-Modem/pbx/store"
	_ "github.com/D-Modem/pbx/store/sqlite"
)

// testStore opens an empty database with the D-PBX schema, a tenant
// and, with users, the users table of the BBS with three users:
// Sydney (sysop, password "pw"), pending (locked) and ext (external).
func testStore(t testing.TB, users bool) (*store.Store, int64) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, err := st.Tenant(ctx, "default", true)
	if err != nil {
		t.Fatal(err)
	}
	if !users {
		return st, tenant
	}
	err = clientstest.Make(ctx, st,
		clientstest.User{Name: "Sydney", Password: "pw", Sysop: true},
		clientstest.User{Name: "pending", Password: "pw", Locked: true},
		clientstest.User{Name: "ext", Password: NoPassword})
	if err != nil {
		t.Fatal(err)
	}
	return st, tenant
}

func init() { DummyCost = bcrypt.MinCost } // fast tests

func TestNoTable(t *testing.T) {
	st, tenant := testStore(t, false)
	if _, err := Open(context.Background(), st, tenant); !errors.Is(err, ErrNoTable) {
		t.Fatalf("got %v, want ErrNoTable", err)
	}
}

func TestCheck(t *testing.T) {
	st, tenant := testStore(t, true)
	ctx := context.Background()
	d, err := Open(ctx, st, tenant)
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.Check(ctx, "sydney", "pw") // the case of the name does not matter
	if err != nil || c.Name != "Sydney" || !c.Sysop || c.Created.Unix() != clientstest.Created || !c.LastLogin.IsZero() {
		t.Fatalf("check: %+v, %v", c, err)
	}
	for _, bad := range [][2]string{{"Sydney", "wrong"}, {"pending", "pw"}, {"ext", NoPassword}, {"nobody", "pw"}} {
		if _, err := d.Check(ctx, bad[0], bad[1]); !errors.Is(err, ErrLogin) {
			t.Errorf("%s/%s: %v, want ErrLogin", bad[0], bad[1], err)
		}
	}
	// The sysop accepts the sign-up.
	if err := d.SetLocked(ctx, "pending", false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Check(ctx, "pending", "pw"); err != nil {
		t.Errorf("after the unlock: %v", err)
	}
	if err := d.SetLocked(ctx, "nobody", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("lock of an unknown user: %v", err)
	}
}

func TestNumbers(t *testing.T) {
	st, tenant := testStore(t, true)
	ctx := context.Background()
	d, err := Open(ctx, st, tenant)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.AddNumber(ctx, "sydney", "+1 (555) 123-4567"); err != nil {
		t.Fatal(err)
	}
	if err := d.AddNumber(ctx, "ext", "+15551234567"); err == nil {
		t.Error("a number of two clients")
	}
	if err := d.AddNumber(ctx, "nobody", "5550000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a number of an unknown user: %v", err)
	}
	if err := d.AddNumber(ctx, "Sydney", "call me"); err == nil {
		t.Error("no error for a number with no digits")
	}
	if n, err := d.ByNumber(ctx, "+15551234567"); err != nil || n != "Sydney" {
		t.Errorf("by number: %q, %v", n, err)
	}
	if _, err := d.ByNumber(ctx, "5550000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown number: %v", err)
	}
	if n, ok := d.ClientOf(ctx, "+1-555-123-4567"); !ok || n != "Sydney" {
		t.Errorf("ClientOf: %q, %v", n, ok)
	}
	if _, ok := d.ClientOf(ctx, "anonymous"); ok {
		t.Error("ClientOf found a client for anonymous")
	}
	list, err := d.List(ctx)
	if err != nil || len(list) != 3 || list[0].Name != "ext" || len(list[2].Numbers) != 1 || list[2].Numbers[0] != "+15551234567" {
		t.Fatalf("list: %+v, %v", list, err)
	}
	if c, _ := d.Get(ctx, "SYDNEY"); c == nil || len(c.Numbers) != 1 {
		t.Errorf("get: %+v", c)
	}
	if err := d.RemoveNumber(ctx, "SYDNEY", "+1 555 123 4567"); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveNumber(ctx, "Sydney", "+15551234567"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second remove: %v", err)
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{"+1 (555) 123-4567": "+15551234567", "555.1234": "5551234", "1+2": "12", "+": "", "anonymous": ""} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

// BenchmarkCheck measures a PAP log-in: one query and one bcrypt
// compare at the cost of the stored hash (here the minimum, 4).
func BenchmarkCheck(b *testing.B) {
	st, tenant := testStore(b, true)
	ctx := context.Background()
	d, err := Open(ctx, st, tenant)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := d.Check(ctx, "Sydney", "pw"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestSessions(t *testing.T) {
	st, tenant := testStore(t, true)
	ctx := context.Background()
	d, err := Open(ctx, st, tenant)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)
	for i := range 3 {
		start := t0.Add(time.Duration(i) * time.Hour)
		s := Session{Client: "Sydney", Protocol: "ppp", Started: start, Ended: start.Add(10 * time.Minute), BytesIn: 100, BytesOut: 1000}
		if i == 2 {
			s.Caller, s.Address, s.Rate, s.Modulation, s.Link = "+15551234567", "10.77.0.10", "56000/41333", "V.92", "LAPM/V.42bis"
		}
		if err := d.AddSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.Sessions(ctx, "Sydney", 2)
	if err != nil || len(got) != 2 {
		t.Fatalf("sessions: %v, %v", got, err)
	}
	if s := got[0]; s.Rate != "56000/41333" || s.Modulation != "V.92" || s.Caller != "+15551234567" || s.Duration() != 10*time.Minute || !s.Started.Equal(t0.Add(2*time.Hour)) {
		t.Errorf("newest session: %+v", s)
	}
	if got[1].Rate != "" || got[1].Address != "" {
		t.Errorf("NULL columns: %+v", got[1])
	}
	u, err := d.Usage(ctx, "Sydney", t0.Add(30*time.Minute))
	if err != nil || u.Sessions != 2 || u.Time != 20*time.Minute || u.BytesIn != 200 || u.BytesOut != 2000 {
		t.Errorf("usage: %+v, %v", u, err)
	}
}
