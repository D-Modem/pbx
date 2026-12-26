// Package prepaid keeps the balances of prepaid accounts: calling cards
// and the accounts of users, for example dial-up clients and payphones.
// app.prepaid takes the cost of each call from the balance. The
// accounts are in a JSON file, which each change writes again.
package prepaid

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/jsonfile"
)

// Account is one prepaid account. The money values are in 1/1000 of
// the currency, as module.Tariff.Cost gives them.
type Account struct {
	// ID is the card number that a caller keys, or a name for an
	// account of users.
	ID string `json:"id"`
	// PIN is the PIN of a calling card; empty for an account that only
	// Users can use.
	PIN string `json:"pin,omitempty"`
	// Users are the local users and clients whose calls use this
	// account with no card number and no PIN.
	Users []string `json:"users,omitempty"`
	// Balance is the money that is left.
	Balance int64 `json:"balance"`
	// Expires is the end of the account; zero for none.
	Expires time.Time `json:"expires,omitzero"`
	// Disabled stops all calls of the account.
	Disabled bool `json:"disabled,omitempty"`
	// Note is a text for the sysop.
	Note string `json:"note,omitempty"`
}

// Usable tells if a call can use the account now.
//
//   - now: the current time.
func (a Account) Usable(now time.Time) bool {
	return !a.Disabled && a.Balance > 0 && (a.Expires.IsZero() || now.Before(a.Expires))
}

// Errors of the store.
var (
	ErrNotFound = errors.New("prepaid: no such account")
	ErrExists   = errors.New("prepaid: the account exists")
)

// Store is the accounts of one file. It is safe for concurrent use.
type Store struct {
	path string
	mu   sync.Mutex
	by   map[string]*Account // by ID
	user map[string]string   // the user to the ID of its account
}

// Open reads the accounts of a file. A file that does not exist gives
// no accounts.
//
//   - path: the JSON file.
func Open(path string) (*Store, error) {
	var list []Account
	if err := jsonfile.Read(path, &list); err != nil {
		return nil, err
	}
	s := &Store{path: path, by: map[string]*Account{}, user: map[string]string{}}
	for _, a := range list {
		if err := s.add(a); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return s, nil
}

// check refuses an account with an empty ID, a PIN that is not digits,
// or a user of another account. s.mu is held.
func (s *Store) check(a Account) error {
	if a.ID == "" || strings.ContainsAny(a.ID, " \t\r\n") {
		return fmt.Errorf("prepaid: bad account ID %q", a.ID)
	}
	if strings.Trim(a.PIN, "0123456789") != "" {
		return fmt.Errorf("prepaid: the PIN of %s is not digits", a.ID)
	}
	for _, u := range a.Users {
		if id, ok := s.user[u]; ok && id != a.ID {
			return fmt.Errorf("prepaid: user %s is in accounts %s and %s", u, id, a.ID)
		}
	}
	return nil
}

// add puts an account in the maps. s.mu is held, or the store is new.
func (s *Store) add(a Account) error {
	if err := s.check(a); err != nil {
		return err
	}
	if _, ok := s.by[a.ID]; ok {
		return fmt.Errorf("%w: %s", ErrExists, a.ID)
	}
	s.by[a.ID] = &a
	for _, u := range a.Users {
		s.user[u] = a.ID
	}
	return nil
}

// save writes all accounts to the file. s.mu is held.
func (s *Store) save() error {
	ids := slices.Sorted(maps.Keys(s.by))
	list := make([]Account, len(ids))
	for i, id := range ids {
		list[i] = *s.by[id]
	}
	return jsonfile.Write(s.path, list)
}

// List returns a copy of all accounts, sorted by ID.
func (s *Store) List() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Account, 0, len(s.by))
	for _, id := range slices.Sorted(maps.Keys(s.by)) {
		out = append(out, *s.by[id])
	}
	return out
}

// Get returns a copy of an account.
//
//   - id: the ID of the account.
func (s *Store) Get(id string) (Account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.by[id]
	if !ok {
		return Account{}, false
	}
	return *a, true
}

// OfUser returns a copy of the account of a user.
//
//   - user: the local user or client.
func (s *Store) OfUser(user string) (Account, bool) {
	s.mu.Lock()
	id, ok := s.user[user]
	s.mu.Unlock()
	if !ok {
		return Account{}, false
	}
	return s.Get(id)
}

// Put adds an account, or replaces the account with the same ID. The
// balance of a replaced account stays unless keepBalance is false.
//
//   - a: the account.
//   - keepBalance: keep the balance of the account in the store.
func (s *Store) Put(a Account, keepBalance bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, had := s.by[a.ID]
	if had {
		if keepBalance {
			a.Balance = old.Balance
		}
		s.remove(a.ID)
	}
	if err := s.add(a); err != nil {
		if had {
			s.add(*old) // put the old account back
		}
		return err
	}
	return s.save()
}

// remove takes an account out of the maps. s.mu is held.
func (s *Store) remove(id string) {
	if a, ok := s.by[id]; ok {
		for _, u := range a.Users {
			delete(s.user, u)
		}
		delete(s.by, id)
	}
}

// Delete removes an account.
//
//   - id: the ID of the account.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.by[id]; !ok {
		return ErrNotFound
	}
	s.remove(id)
	return s.save()
}

// Add changes the balance of an account by an amount: a top-up when it
// is positive, a charge when it is negative. A charge can make the
// balance negative, because a call can end a little after its limit.
// It returns the new balance.
//
//   - id: the ID of the account.
//   - amount: in 1/1000 of the currency.
func (s *Store) Add(id string, amount int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.by[id]
	if !ok {
		return 0, ErrNotFound
	}
	a.Balance += amount
	return a.Balance, s.save()
}
