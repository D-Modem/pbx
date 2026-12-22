package store

import "strings"

// Column is one column of a table.
type Column struct {
	Name       string
	Type       ColType
	Null       bool   // permits NULL; the default is NOT NULL
	Unique     bool   // a unique constraint on this column alone
	References string // for TypeRef: the referenced table; the column is its "id"
}

// Index is an index on one or more columns.
type Index struct {
	Name    string
	Columns []string
	Unique  bool
}

// Table is a table definition that each dialect can make.
type Table struct {
	Name    string
	Columns []Column
	Indexes []Index
}

// CreateTable returns the statements that make a table and its indexes.
//
//   - t: the table definition.
func (d *Dialect) CreateTable(t Table) []string {
	var b strings.Builder
	b.WriteString("CREATE TABLE ")
	b.WriteString(d.Quote(t.Name))
	b.WriteString(" (")
	for i, c := range t.Columns {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(d.Quote(c.Name))
		b.WriteByte(' ')
		b.WriteString(d.types[c.Type])
		if c.Type == TypeID {
			continue // the type has its own PRIMARY KEY
		}
		if !c.Null {
			b.WriteString(" NOT NULL")
		}
		if c.Unique {
			b.WriteString(" UNIQUE")
		}
		if c.References != "" {
			b.WriteString(" REFERENCES ")
			b.WriteString(d.Quote(c.References))
			b.WriteString(" (" + d.Quote("id") + ")")
		}
	}
	b.WriteByte(')')

	stmts := []string{b.String()}
	for _, ix := range t.Indexes {
		stmts = append(stmts, d.createIndex(t.Name, ix))
	}
	return stmts
}

// createIndex returns the statement that makes one index.
//
//   - table: the table name.
//   - ix: the index.
func (d *Dialect) createIndex(table string, ix Index) string {
	cols := make([]string, len(ix.Columns))
	for i, c := range ix.Columns {
		cols[i] = d.Quote(c)
	}
	kind := "INDEX"
	if ix.Unique {
		kind = "UNIQUE INDEX"
	}
	return "CREATE " + kind + " " + d.Quote(ix.Name) + " ON " + d.Quote(table) + " (" + strings.Join(cols, ", ") + ")"
}

// AddColumn returns the statement that adds a column to a table. The
// column must permit NULL, so that the rows that the table has already
// need no value.
//
//   - table: the table name.
//   - c: the column. Null must be true.
func (d *Dialect) AddColumn(table string, c Column) string {
	add := " ADD COLUMN "
	if d == SQLServer {
		add = " ADD "
	}
	return "ALTER TABLE " + d.Quote(table) + add + d.Quote(c.Name) + " " + d.types[c.Type]
}
