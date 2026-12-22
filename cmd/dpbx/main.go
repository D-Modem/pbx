// Command dpbx is the D-PBX server.
//
// This is an early version. It lists the modules in the binary and it
// can make or update the database schema. The call core comes in phase
// 1 of the roadmap (docs/details.md).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/store"
)

func main() {
	list := flag.Bool("modules", false, "list the modules in this binary and stop")
	db := flag.String("db", "sqlite", "the database: sqlite, mysql, mariadb, postgres or sqlserver")
	dsn := flag.String("dsn", "dpbx.db", "the data source name of the database, in the format of its driver")
	migrate := flag.Bool("migrate", false, "make or update the database schema and stop")
	flag.Parse()

	switch {
	case *list:
		printModules(os.Stdout)
	case *migrate:
		if err := runMigrate(*db, *dsn); err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "dpbx: the call core is not ready yet; use -modules or -migrate")
		os.Exit(2)
	}
}

// printModules writes one line for each registered module.
//
//   - w: where to write the list.
func printModules(w io.Writer) {
	for _, info := range module.List("") {
		fmt.Fprintf(w, "%-8s %s\n", info.Kind(), info.ID)
	}
}

// runMigrate opens the database and applies the migrations that it does
// not have.
//
//   - db: the database name, for store.Open.
//   - dsn: its DSN.
func runMigrate(db, dsn string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, err := store.Open(ctx, db, dsn)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.Migrate(ctx, store.Migrations); err != nil {
		return err
	}
	v, err := s.Version(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("dpbx: the %s schema is at version %d\n", s.Dialect.Name, v)
	return nil
}
