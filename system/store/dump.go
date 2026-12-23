package store

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// Schema returns the tables of a list of migrations with all their
// columns, in the order that the migrations make them. A table that a
// migration of the list does not make is not in it.
//
//   - list: the migrations, for example Migrations.
func Schema(list []Migration) []Table {
	var out []Table
	index := map[string]int{}
	for _, m := range list {
		for _, t := range m.Tables {
			index[t.Name] = len(out)
			t.Columns = slices.Clone(t.Columns)
			out = append(out, t)
		}
		for _, a := range m.Add {
			if i, ok := index[a.Table]; ok {
				out[i].Columns = append(out[i].Columns, a.Columns...)
			}
		}
	}
	return out
}

// DumpHeader is the first line of a dump.
type DumpHeader struct {
	Format  int       `json:"format"`  // the format of the dump; now 1
	Version int       `json:"version"` // the schema version of the database
	Created time.Time `json:"created"`
}

// dumpLine is one row of a dump.
type dumpLine struct {
	Table string                     `json:"table"`
	Row   map[string]json.RawMessage `json:"row"`
}

// dumpFormat is the format that Dump writes and Load reads.
const dumpFormat = 1

// Dump writes all rows of the tables as JSON lines: a DumpHeader, then
// one line for each row. The values have the same form for all
// databases, so that Load can read a dump into a different database:
// numbers, true or false, strings, times in RFC 3339, and binary data
// in base64. It returns the number of rows.
//
//   - tables: the tables to dump, usually Schema(Migrations).
func (s *Store) Dump(ctx context.Context, w io.Writer, tables []Table) (int, error) {
	v, err := s.Version(ctx)
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriter(w)
	enc := json.NewEncoder(bw)
	if err := enc.Encode(DumpHeader{Format: dumpFormat, Version: v, Created: time.Now().UTC()}); err != nil {
		return 0, err
	}
	n := 0
	for _, t := range tables {
		c, err := s.dumpTable(ctx, enc, t)
		n += c
		if err != nil {
			return n, fmt.Errorf("store: dump %s: %w", t.Name, err)
		}
	}
	return n, bw.Flush()
}

// dumpTable writes the rows of one table, in the order of the first
// column (the id).
func (s *Store) dumpTable(ctx context.Context, enc *json.Encoder, t Table) (int, error) {
	cols := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		cols[i] = s.Dialect.Quote(c.Name)
	}
	rows, err := s.Query(ctx, "SELECT "+strings.Join(cols, ", ")+" FROM "+s.Dialect.Quote(t.Name)+" ORDER BY "+cols[0])
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	dest := make([]any, len(t.Columns))
	for i, c := range t.Columns {
		dest[i] = scanTarget(c.Type)
	}
	n := 0
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return n, err
		}
		line := dumpLine{Table: t.Name, Row: make(map[string]json.RawMessage, len(t.Columns))}
		for i, c := range t.Columns {
			if line.Row[c.Name], err = encodeValue(dest[i]); err != nil {
				return n, err
			}
		}
		if err := enc.Encode(line); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

// scanTarget returns a pointer that can scan a column of a type, NULL
// included.
func scanTarget(t ColType) any {
	switch t {
	case TypeID, TypeRef, TypeInt, TypeBigInt:
		return new(sql.NullInt64)
	case TypeBool:
		return new(sql.NullBool)
	case TypeTime:
		return new(sql.NullTime)
	case TypeBytes:
		return new([]byte)
	default:
		return new(sql.NullString)
	}
}

// encodeValue returns the JSON of a scanned value; null for NULL.
func encodeValue(p any) (json.RawMessage, error) {
	var v any
	switch x := p.(type) {
	case *sql.NullInt64:
		if x.Valid {
			v = x.Int64
		}
	case *sql.NullBool:
		if x.Valid {
			v = x.Bool
		}
	case *sql.NullTime:
		if x.Valid {
			v = x.Time.UTC().Format(time.RFC3339Nano)
		}
	case *[]byte:
		if *x != nil {
			v = base64.StdEncoding.EncodeToString(*x)
		}
	case *sql.NullString:
		if x.Valid {
			v = x.String
		}
	}
	return json.Marshal(v)
}

// decodeValue returns the value of a column from its JSON in a dump.
func decodeValue(t ColType, raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	switch t {
	case TypeID, TypeRef, TypeInt, TypeBigInt:
		var n int64
		err := json.Unmarshal(raw, &n)
		return n, err
	case TypeBool:
		var b bool
		err := json.Unmarshal(raw, &b)
		return b, err
	case TypeTime:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		return time.Parse(time.RFC3339Nano, s)
	case TypeBytes:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		return base64.StdEncoding.DecodeString(s)
	default:
		var s string
		err := json.Unmarshal(raw, &s)
		return s, err
	}
}

// ErrNotEmpty is the error of Load when a table has rows and replace
// is false.
var ErrNotEmpty = errors.New("store: the database has rows; restore into an empty database, or replace the rows")

// Load reads a dump of Dump into the tables, with the same ids. The
// schema of the database must be at the version of the dump or newer
// (Migrate first). All rows go in one transaction: on an error, the
// database does not change. It returns the number of rows.
//
//   - tables: the tables, usually Schema(Migrations). A row of a table
//     or column that is not in them is an error.
//   - replace: delete the rows of the tables first. If false and a
//     table has rows, Load returns ErrNotEmpty.
func (s *Store) Load(ctx context.Context, r io.Reader, tables []Table, replace bool) (int, error) {
	dec := json.NewDecoder(bufio.NewReader(r))
	var h DumpHeader
	if err := dec.Decode(&h); err != nil {
		return 0, fmt.Errorf("store: the dump has no header: %w", err)
	}
	if h.Format != dumpFormat {
		return 0, fmt.Errorf("store: dump format %d is not known", h.Format)
	}
	v, err := s.Version(ctx)
	if err != nil {
		return 0, err
	}
	if v < h.Version {
		return 0, fmt.Errorf("store: the dump has schema version %d and the database %d: update D-PBX first", h.Version, v)
	}
	byName := make(map[string]*Table, len(tables))
	for i := range tables {
		byName[tables[i].Name] = &tables[i]
	}

	// One connection, so that SET IDENTITY_INSERT of SQL Server stays
	// in effect, and one transaction for all rows.
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := s.clear(ctx, tx, tables, replace); err != nil {
		return 0, err
	}
	n, identity := 0, ""
	for {
		var line dumpLine
		if err := dec.Decode(&line); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return n, fmt.Errorf("store: dump row %d: %w", n+1, err)
		}
		t, ok := byName[line.Table]
		if !ok {
			return n, fmt.Errorf("store: the dump has the unknown table %q", line.Table)
		}
		if s.Dialect == SQLServer && identity != t.Name {
			// SQL Server permits an explicit id in one table at a time.
			if identity != "" {
				if _, err := tx.ExecContext(ctx, "SET IDENTITY_INSERT "+s.Dialect.Quote(identity)+" OFF"); err != nil {
					return n, err
				}
			}
			if _, err := tx.ExecContext(ctx, "SET IDENTITY_INSERT "+s.Dialect.Quote(t.Name)+" ON"); err != nil {
				return n, err
			}
			identity = t.Name
		}
		if err := s.insertRow(ctx, tx, t, line.Row); err != nil {
			return n, fmt.Errorf("store: restore %s: %w", t.Name, err)
		}
		n++
	}
	if identity != "" {
		if _, err := tx.ExecContext(ctx, "SET IDENTITY_INSERT "+s.Dialect.Quote(identity)+" OFF"); err != nil {
			return n, err
		}
	}
	if err := s.resetSequences(ctx, tx, tables); err != nil {
		return n, err
	}
	return n, tx.Commit()
}

// clear deletes the rows of the tables, in the reverse order so that
// no reference breaks, if replace is true. If replace is false, it
// returns ErrNotEmpty if a table has rows.
func (s *Store) clear(ctx context.Context, tx *sql.Tx, tables []Table, replace bool) error {
	for i := len(tables) - 1; i >= 0; i-- {
		name := s.Dialect.Quote(tables[i].Name)
		if replace {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+name); err != nil {
				return fmt.Errorf("store: clear %s: %w", tables[i].Name, err)
			}
			continue
		}
		var n int64
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+name).Scan(&n); err != nil {
			return fmt.Errorf("store: count %s: %w", tables[i].Name, err)
		}
		if n > 0 {
			return fmt.Errorf("%w (%s has %d rows)", ErrNotEmpty, tables[i].Name, n)
		}
	}
	return nil
}

// insertRow adds one row of a dump with its id.
func (s *Store) insertRow(ctx context.Context, tx *sql.Tx, t *Table, row map[string]json.RawMessage) error {
	cols := make([]string, 0, len(row))
	args := make([]any, 0, len(row))
	for name, raw := range row {
		i := slices.IndexFunc(t.Columns, func(c Column) bool { return c.Name == name })
		if i < 0 {
			return fmt.Errorf("unknown column %q", name)
		}
		v, err := decodeValue(t.Columns[i].Type, raw)
		if err != nil {
			return fmt.Errorf("column %s: %w", name, err)
		}
		cols = append(cols, s.Dialect.Quote(name))
		args = append(args, v)
	}
	q := "INSERT INTO " + s.Dialect.Quote(t.Name) + " (" + strings.Join(cols, ", ") + ") VALUES (" +
		strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", ") + ")"
	_, err := tx.ExecContext(ctx, s.Dialect.Rebind(q), args...)
	return err
}

// resetSequences sets the next id of each table after the ids of the
// dump. Only PostgreSQL needs it: the other databases follow the
// largest id that a row has.
func (s *Store) resetSequences(ctx context.Context, tx *sql.Tx, tables []Table) error {
	if s.Dialect != Postgres {
		return nil
	}
	for _, t := range tables {
		if len(t.Columns) == 0 || t.Columns[0].Type != TypeID {
			continue
		}
		q := fmt.Sprintf(`SELECT setval(pg_get_serial_sequence('%s', '%s'), COALESCE(MAX(%s), 0) + 1, false) FROM %s`,
			t.Name, t.Columns[0].Name, s.Dialect.Quote(t.Columns[0].Name), s.Dialect.Quote(t.Name))
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("store: sequence of %s: %w", t.Name, err)
		}
	}
	return nil
}
