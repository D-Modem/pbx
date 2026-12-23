package store

import (
	"slices"
	"testing"
)

// TestSchema checks that Schema adds the columns of later migrations
// to the tables of earlier ones, and does not change Migrations.
func TestSchema(t *testing.T) {
	tables := Schema(Migrations)
	i := slices.IndexFunc(tables, func(t Table) bool { return t.Name == "pbx_trunks" })
	if i < 0 {
		t.Fatal("no pbx_trunks")
	}
	has := func(tbl Table, col string) bool {
		return slices.ContainsFunc(tbl.Columns, func(c Column) bool { return c.Name == col })
	}
	if !has(tables[i], "transport") || !has(tables[i], "context") {
		t.Errorf("pbx_trunks lacks columns of migrations 2 and 3: %v", tables[i].Columns)
	}
	if has(Migrations[0].Tables[2], "transport") {
		t.Error("Schema changed Migrations")
	}
	if tables[0].Name != "pbx_tenants" {
		t.Errorf("first table %s; the tenants must come first", tables[0].Name)
	}
}
