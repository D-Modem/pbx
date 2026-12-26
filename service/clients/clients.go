// Package clients is the client directory of D-PBX: the users of the
// D-Modem BBS. The BBS, dmodem-login and D-PBX use the same "users"
// table, so that a caller has one account for all services.
//
// The BBS owns the users table ("bbs init" makes it). This package
// reads it, checks passwords, and locks or unlocks accounts. It keeps
// only the phone numbers of the clients in its own table,
// pbx_client_numbers.
package clients

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/system/store"
)

// NoPassword is the password of an external account: an account that
// only an upstream menu (dmodem-login) logs in. It never matches a
// password.
const NoPassword = "!"

// Errors of the directory.
var (
	// ErrNotFound tells that the user is not in the directory.
	ErrNotFound = errors.New("clients: no such user")
	// ErrLogin tells that a log-in is not correct: the user is not
	// known, the account is locked or external, or the password is
	// wrong. It does not tell which, so that a caller cannot find the
	// user names.
	ErrLogin = errors.New("clients: incorrect log-in")
	// ErrNoTable tells that the database has no users table.
	ErrNoTable = errors.New(`clients: the database has no "users" table; make it with "bbs init"`)
)

// Client is one user of the BBS.
type Client struct {
	ID        int64
	Name      string
	Location  string
	Sysop     bool
	Locked    bool // a locked account cannot log in; a sign-up that waits for the sysop is locked
	External  bool // the account has no password (NoPassword)
	Level     int  // the access level of the BBS, 0 to 255
	Created   time.Time
	LastLogin time.Time // zero if never
	Logins    int
	Numbers   []string // the phone numbers of the client, from pbx_client_numbers
}

// Directory reads the clients from a database.
type Directory struct {
	st     *store.Store
	tenant int64
	dummy  []byte // a hash to compare with when the user is not known
}

// DummyCost is the bcrypt cost of the hash that Check compares with
// when the user is not known. It is the cost of the BBS, so that an
// unknown user takes as long as a known user.
var DummyCost = 12

// userCols are the columns of the users table that Directory reads.
const userCols = "id, name, password, location, sysop, locked, created, last_login, logins, level"

// Open checks that the database has the users table and returns the
// directory.
//
//   - st: the database. It must have the D-PBX schema (migration 4).
//   - tenant: the tenant of the phone numbers.
func Open(ctx context.Context, st *store.Store, tenant int64) (*Directory, error) {
	ok, err := st.TableExists(ctx, "users")
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNoTable
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("not a password"), DummyCost)
	if err != nil {
		return nil, err
	}
	return &Directory{st: st, tenant: tenant, dummy: dummy}, nil
}

// scanClient reads one row of userCols. It returns the password hash
// too.
func scanClient(row interface{ Scan(...any) error }) (*Client, string, error) {
	var c Client
	var hash string
	var created, last int64
	err := row.Scan(&c.ID, &c.Name, &hash, &c.Location, &c.Sysop, &c.Locked, &created, &last, &c.Logins, &c.Level)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	c.Created, c.External = unix(created), hash == NoPassword
	if last != 0 {
		c.LastLogin = unix(last)
	}
	return &c, hash, nil
}

// unix converts a time of the BBS (Unix seconds) to a time.
func unix(s int64) time.Time { return time.Unix(s, 0).UTC() }

// get reads one user and its hash, without the numbers.
func (d *Directory) get(ctx context.Context, name string) (*Client, string, error) {
	return scanClient(d.st.QueryRow(ctx, "SELECT "+userCols+" FROM users WHERE name = ?", name))
}

// Get returns a client with its numbers.
//
//   - name: the user name. The case agrees with the rules of the BBS
//     table (the BBS ignores the case).
func (d *Directory) Get(ctx context.Context, name string) (*Client, error) {
	c, _, err := d.get(ctx, name)
	if err != nil {
		return nil, err
	}
	nums, err := d.numbers(ctx, c.Name)
	if err != nil {
		return nil, err
	}
	c.Numbers = nums[c.Name]
	return c, nil
}

// Check returns the client if the password is correct and the account
// can log in. It takes about the same time if the user is not known,
// so that the time does not tell which user names exist.
//
//   - name: the user name.
//   - password: the password, in clear text (PAP).
func (d *Directory) Check(ctx context.Context, name, password string) (*Client, error) {
	c, hash, err := d.get(ctx, name)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if c == nil || c.External || c.Locked {
		bcrypt.CompareHashAndPassword(d.dummy, []byte(password))
		return nil, ErrLogin
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return nil, ErrLogin
	}
	return c, nil
}

// Login checks the password of a client, as Check does, and returns
// the phone numbers of the client (module.Logins).
//
//   - name: the user name.
//   - password: the password, in clear text.
func (d *Directory) Login(ctx context.Context, name, password string) ([]string, error) {
	c, err := d.Check(ctx, name, password)
	if err != nil {
		return nil, err
	}
	nums, err := d.numbers(ctx, c.Name)
	return nums[c.Name], err
}

// List returns all clients with their numbers, in the order of their
// names.
func (d *Directory) List(ctx context.Context) ([]Client, error) {
	rows, err := d.st.Query(ctx, "SELECT "+userCols+" FROM users ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Client
	for rows.Next() {
		c, _, err := scanClient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	nums, err := d.numbers(ctx, "")
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Numbers = nums[out[i].Name]
	}
	return out, nil
}

// SetLocked locks or unlocks an account. Unlock a sign-up to accept
// it.
//
//   - name: the user name.
//   - locked: the new state.
func (d *Directory) SetLocked(ctx context.Context, name string, locked bool) error {
	res, err := d.st.Exec(ctx, "UPDATE users SET locked = ? WHERE name = ?", locked, name)
	return oneRow(res, err)
}

// oneRow returns ErrNotFound if a statement changed no row.
func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

// numbers returns the phone numbers by client name.
//
//   - name: one client, or "" for all.
func (d *Directory) numbers(ctx context.Context, name string) (map[string][]string, error) {
	q, args := "SELECT client, number FROM pbx_client_numbers WHERE tenant_id = ?", []any{d.tenant}
	if name != "" {
		q, args = q+" AND client = ?", append(args, name)
	}
	rows, err := d.st.Query(ctx, q+" ORDER BY client, number", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var c, n string
		if err := rows.Scan(&c, &n); err != nil {
			return nil, err
		}
		out[c] = append(out[c], n)
	}
	return out, rows.Err()
}

// AddNumber links a phone number to a client. A number can belong to
// one client only.
//
//   - name: the user name. The client must exist.
//   - number: the phone number (Normalize).
func (d *Directory) AddNumber(ctx context.Context, name, number string) error {
	n := Normalize(number)
	if n == "" {
		return fmt.Errorf("clients: %q is not a phone number", number)
	}
	c, _, err := d.get(ctx, name)
	if err != nil {
		return err
	}
	_, err = d.st.Insert(ctx, "pbx_client_numbers", []string{"tenant_id", "client", "number", "created"}, d.tenant, c.Name, n, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("clients: number %s: %w (does another client have it?)", n, err)
	}
	return nil
}

// RemoveNumber removes a phone number from a client.
//
//   - name: the user name.
//   - number: the phone number.
func (d *Directory) RemoveNumber(ctx context.Context, name, number string) error {
	c, _, err := d.get(ctx, name) // the name as the users table has it
	if err != nil {
		return err
	}
	res, err := d.st.Exec(ctx, "DELETE FROM pbx_client_numbers WHERE tenant_id = ? AND client = ? AND number = ?", d.tenant, c.Name, Normalize(number))
	return oneRow(res, err)
}

// ByNumber returns the name of the client that has a phone number, or
// ErrNotFound.
//
//   - number: the caller ID.
func (d *Directory) ByNumber(ctx context.Context, number string) (string, error) {
	var name string
	err := d.st.QueryRow(ctx, "SELECT client FROM pbx_client_numbers WHERE tenant_id = ? AND number = ?", d.tenant, Normalize(number)).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

// ClientOf returns the client of a phone number (module.Clients). An
// error of the database counts as no client.
//
//   - number: the caller ID.
func (d *Directory) ClientOf(ctx context.Context, number string) (string, bool) {
	if Normalize(number) == "" {
		return "", false
	}
	name, err := d.ByNumber(ctx, number)
	return name, err == nil
}

// Normalize returns a phone number with only its digits, and a "+" if
// the number starts with one. It returns "" if there are no digits.
//
//   - number: for example "+1 (555) 123-4567".
func Normalize(number string) string {
	var b strings.Builder
	for i, r := range strings.TrimSpace(number) {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		}
	}
	if s := b.String(); strings.Trim(s, "+") != "" {
		return s
	}
	return ""
}
