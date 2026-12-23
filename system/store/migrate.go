package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Migration is one numbered change to the schema.
type Migration struct {
	Version int
	Name    string
	Tables  []Table                   // tables to make
	Add     []Addition                // columns to add to tables that exist
	SQL     func(d *Dialect) []string // more statements after the tables; nil for none
}

// Addition is columns that a migration adds to a table. Each column
// must permit NULL, so that the rows that the table has already need no
// value.
type Addition struct {
	Table   string
	Columns []Column
}

// statements returns all the statements of a migration for a dialect.
//
//   - d: the dialect.
func (m Migration) statements(d *Dialect) []string {
	var out []string
	for _, t := range m.Tables {
		out = append(out, d.CreateTable(t)...)
	}
	for _, a := range m.Add {
		for _, c := range a.Columns {
			out = append(out, d.AddColumn(a.Table, c))
		}
	}
	if m.SQL != nil {
		out = append(out, m.SQL(d)...)
	}
	return out
}

// schemaTable records the migrations that the database has.
var schemaTable = Table{
	Name: "pbx_schema",
	Columns: []Column{
		{Name: "version", Type: TypeInt, Unique: true},
		{Name: "name", Type: TypeString},
		{Name: "applied", Type: TypeTime},
	},
}

// TableExists tells if the database has a table.
//
//   - name: the table name, for example "users".
func (s *Store) TableExists(ctx context.Context, name string) (bool, error) {
	var one int
	err := s.DB.QueryRowContext(ctx, s.Dialect.tableExists, name).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: find %s: %w", name, err)
	}
	return true, nil
}

// Version returns the highest migration in the database, or 0 if the
// database has no D-PBX schema.
func (s *Store) Version(ctx context.Context) (int, error) {
	ok, err := s.TableExists(ctx, schemaTable.Name)
	if err != nil || !ok {
		return 0, err
	}
	var v *int
	if err := s.QueryRow(ctx, "SELECT MAX("+s.Dialect.Quote("version")+") FROM "+s.Dialect.Quote(schemaTable.Name)).Scan(&v); err != nil {
		return 0, err
	}
	if v == nil {
		return 0, nil
	}
	return *v, nil
}

// Migrate applies the migrations that the database does not have, in
// order. Each migration is one transaction. On MySQL and MariaDB a DDL
// statement commits at once, so a failed migration can be applied in
// part; the error tells which migration failed.
//
//   - list: the migrations, in increasing version order. Use
//     Migrations for the D-PBX schema.
func (s *Store) Migrate(ctx context.Context, list []Migration) error {
	have, err := s.Version(ctx)
	if err != nil {
		return err
	}
	if have == 0 {
		for _, stmt := range s.Dialect.CreateTable(schemaTable) {
			if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("store: make %s: %w", schemaTable.Name, err)
			}
		}
	}
	for _, m := range list {
		if m.Version <= have {
			continue
		}
		if err := s.apply(ctx, m); err != nil {
			return fmt.Errorf("store: migration %d (%s): %w", m.Version, m.Name, err)
		}
	}
	return nil
}

// apply runs one migration and records it, in one transaction.
//
//   - m: the migration.
func (s *Store) apply(ctx context.Context, m Migration) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range m.statements(s.Dialect) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%w\n%s", err, stmt)
		}
	}
	d := s.Dialect
	q := d.Rebind("INSERT INTO " + d.Quote(schemaTable.Name) + " (" + d.Quote("version") + ", " + d.Quote("name") + ", " + d.Quote("applied") + ") VALUES (?, ?, ?)")
	if _, err := tx.ExecContext(ctx, q, m.Version, m.Name, time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit()
}
