package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Store is an open database with its dialect.
type Store struct {
	DB      *sql.DB
	Dialect *Dialect
}

// Open opens a database and checks the connection.
//
//   - database: the configuration name of the database, for example
//     "sqlite" or "mariadb".
//   - dsn: the data source name, in the format of the driver.
//
// The driver must be in the binary (refer to the package comment).
func Open(ctx context.Context, database, dsn string) (*Store, error) {
	d, err := LookupDialect(database)
	if err != nil {
		return nil, err
	}
	if d.dsn != nil {
		dsn = d.dsn(dsn)
	}
	db, err := sql.Open(d.Driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("store: %s: %w (is the driver in this binary?)", d.Name, err)
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: %s: %w", d.Name, err)
	}
	if d == SQLite {
		// SQLite permits one writer. One connection prevents "database
		// is locked" errors, and the store has little write load.
		db.SetMaxOpenConns(1)
	}
	return &Store{DB: db, Dialect: d}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.DB.Close() }

// Exec runs a statement with ? placeholders.
//
//   - query: SQL with ? placeholders; Exec changes them for the dialect.
//   - args: the parameters.
func (s *Store) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return s.DB.ExecContext(ctx, s.Dialect.Rebind(query), args...)
}

// Query runs a query with ? placeholders.
//
//   - query: SQL with ? placeholders; Query changes them for the dialect.
//   - args: the parameters.
func (s *Store) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return s.DB.QueryContext(ctx, s.Dialect.Rebind(query), args...)
}

// QueryRow runs a query that returns at most one row.
//
//   - query: SQL with ? placeholders; QueryRow changes them for the dialect.
//   - args: the parameters.
func (s *Store) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return s.DB.QueryRowContext(ctx, s.Dialect.Rebind(query), args...)
}

// Insert adds a row and returns its id. It does not use
// LastInsertId, because PostgreSQL and SQL Server do not give it.
//
//   - table: the table name, from code.
//   - cols: the column names, from code.
//   - args: one value for each column.
func (s *Store) Insert(ctx context.Context, table string, cols []string, args ...any) (int64, error) {
	d := s.Dialect
	q := "INSERT INTO " + d.Quote(table) + " ("
	vals := ""
	for i, c := range cols {
		if i > 0 {
			q += ", "
			vals += ", "
		}
		q += d.Quote(c)
		vals += "?"
	}
	var id int64
	switch d {
	case Postgres:
		err := s.QueryRow(ctx, q+") VALUES ("+vals+") RETURNING "+d.Quote("id"), args...).Scan(&id)
		return id, err
	case SQLServer:
		err := s.QueryRow(ctx, q+") OUTPUT INSERTED."+d.Quote("id")+" VALUES ("+vals+")", args...).Scan(&id)
		return id, err
	}
	res, err := s.Exec(ctx, q+") VALUES ("+vals+")", args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}
