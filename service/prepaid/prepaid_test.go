package prepaid

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// TestStore checks the accounts: add, the account of a user, top-up
// and charge, the file after a new Open, and the refused accounts.
func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prepaid.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Account{ID: "1234567890", PIN: "4321", Balance: 5000}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Account{ID: "bbs", Users: []string{"301", "302"}, Balance: 2000}, false); err != nil {
		t.Fatal(err)
	}
	if a, ok := s.OfUser("302"); !ok || a.ID != "bbs" {
		t.Errorf("OfUser: %+v %v", a, ok)
	}
	if b, err := s.Add("1234567890", -1250); err != nil || b != 3750 {
		t.Errorf("charge: %d %v", b, err)
	}
	if b, _ := s.Add("1234567890", 10000); b != 13750 {
		t.Errorf("top-up: %d", b)
	}
	// Put with keepBalance changes the other fields only.
	if err := s.Put(Account{ID: "bbs", Users: []string{"301"}, Balance: 1}, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.OfUser("302"); ok {
		t.Error("user 302 stays after its removal")
	}

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := s2.Get("1234567890"); a.Balance != 13750 || a.PIN != "4321" {
		t.Errorf("after Open: %+v", a)
	}
	if a, _ := s2.Get("bbs"); a.Balance != 2000 {
		t.Errorf("kept balance: %+v", a)
	}

	for _, bad := range []Account{{ID: ""}, {ID: "x y"}, {ID: "c", PIN: "12a"}, {ID: "d", Users: []string{"301"}}} {
		if err := s2.Put(bad, false); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if _, err := s2.Add("none", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Add to none: %v", err)
	}
	if err := s2.Delete("bbs"); err != nil || len(s2.List()) != 1 {
		t.Errorf("Delete: %v, %d accounts", err, len(s2.List()))
	}
}

// TestUsable checks the balance, the end date and Disabled.
func TestUsable(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		a    Account
		want bool
	}{
		{Account{Balance: 1}, true},
		{Account{Balance: 0}, false},
		{Account{Balance: 5, Disabled: true}, false},
		{Account{Balance: 5, Expires: now.Add(time.Hour)}, true},
		{Account{Balance: 5, Expires: now}, false},
	} {
		if got := c.a.Usable(now); got != c.want {
			t.Errorf("%+v: %v, want %v", c.a, got, c.want)
		}
	}
}
