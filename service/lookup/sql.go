package lookup

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"

	"github.com/D-Modem/pbx/system/store"
)

// sqlSource reads records with a query and writes them with an insert.
type sqlSource struct {
	db     *store.Store
	query  string
	keys   int      // the number of ? in the query
	insert string   // the insert with ? in place of each {field}
	fields []string // the field of each ? of the insert
}

// fieldRE finds the {field} parts of an insert.
var fieldRE = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

// openSQL opens the database of a source. The drivers are the drivers
// of the store (system/store).
func openSQL(ctx context.Context, c SourceConfig) (*sqlSource, error) {
	db, err := store.Open(ctx, c.Database, c.DSN)
	if err != nil {
		return nil, err
	}
	s := &sqlSource{db: db, query: c.Query, keys: strings.Count(c.Query, "?")}
	if c.Insert != "" {
		for _, m := range fieldRE.FindAllStringSubmatch(c.Insert, -1) {
			s.fields = append(s.fields, m[1])
		}
		s.insert = fieldRE.ReplaceAllString(c.Insert, "?")
	}
	return s, nil
}

// get runs the query with the key for each ? and returns the first row.
func (s *sqlSource) get(ctx context.Context, key string) (Record, error) {
	args := make([]any, s.keys)
	for i := range args {
		args[i] = key
	}
	rows, err := s.db.Query(ctx, s.query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		return nil, rows.Err()
	}
	vals := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	rec := make(Record, len(cols))
	for i, c := range cols {
		if vals[i].Valid {
			rec[c] = vals[i].String
		}
	}
	return rec, nil
}

// put runs the insert with the fields of the record. A field that the
// record does not have is NULL.
func (s *sqlSource) put(ctx context.Context, r Record) error {
	if s.insert == "" {
		return ErrNoStore
	}
	args := make([]any, len(s.fields))
	for i, f := range s.fields {
		if v, ok := r[f]; ok {
			args[i] = v
		}
	}
	if _, err := s.db.Exec(ctx, s.insert, args...); err != nil {
		return fmt.Errorf("insert: %w", err)
	}
	return nil
}

// close closes the database.
func (s *sqlSource) close() error { return s.db.Close() }
