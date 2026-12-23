// Package clientstest makes the users table of the BBS in a test
// database, for the tests of the packages that use package clients.
package clientstest

import (
	"context"

	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/system/store"
)

// usersTable is the users table of the BBS for SQLite: the columns that
// package clients reads, with the types of the BBS.
const usersTable = `CREATE TABLE users (
	id         INTEGER PRIMARY KEY,
	name       TEXT COLLATE NOCASE NOT NULL UNIQUE,
	password   TEXT NOT NULL,
	location   TEXT NOT NULL DEFAULT '',
	sysop      INTEGER NOT NULL DEFAULT FALSE,
	locked     INTEGER NOT NULL DEFAULT FALSE,
	created    INTEGER NOT NULL,
	last_login INTEGER NOT NULL DEFAULT 0,
	logins     INTEGER NOT NULL DEFAULT 0,
	level      INTEGER NOT NULL DEFAULT 20
)`

// User is a row to add.
type User struct {
	Name     string
	Password string // the clear password; "!" for an external account
	Sysop    bool
	Locked   bool
}

// Created is the creation time of the users, in Unix seconds.
const Created = 1766000000

// Make makes the users table in a SQLite database and adds the users.
// The password hashes have the lowest bcrypt cost, for fast tests.
//
//   - st: a SQLite database.
//   - users: the users to add.
func Make(ctx context.Context, st *store.Store, users ...User) error {
	if _, err := st.Exec(ctx, usersTable); err != nil {
		return err
	}
	for _, u := range users {
		hash := u.Password
		if hash != "!" {
			h, err := bcrypt.GenerateFromPassword([]byte(u.Password), bcrypt.MinCost)
			if err != nil {
				return err
			}
			hash = string(h)
		}
		_, err := st.Exec(ctx, "INSERT INTO users (name, password, sysop, locked, created) VALUES (?, ?, ?, ?, ?)", u.Name, hash, u.Sysop, u.Locked, Created)
		if err != nil {
			return err
		}
	}
	return nil
}
