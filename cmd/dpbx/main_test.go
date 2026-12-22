package main

import (
	"strings"
	"testing"
)

// TestPrintModules checks that the built-in modules are in the list.
func TestPrintModules(t *testing.T) {
	var b strings.Builder
	printModules(&b)
	if !strings.Contains(b.String(), "app.echo") {
		t.Fatalf("app.echo is not in the list:\n%s", b.String())
	}
}

// TestRunMigrate makes a new SQLite database twice.
func TestRunMigrate(t *testing.T) {
	dsn := t.TempDir() + "/dpbx.db"
	for range 2 {
		if err := runMigrate("sqlite", dsn); err != nil {
			t.Fatal(err)
		}
	}
}
