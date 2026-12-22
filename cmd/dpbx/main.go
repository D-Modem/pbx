// Command dpbx is the D-PBX server.
//
// This is an early version. It lists the modules in the binary, it can
// make or update the database schema, and it can receive SIP calls with
// a static dialplan from a JSON file (-config).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/store"
)

func main() {
	list := flag.Bool("modules", false, "list the modules in this binary and stop")
	db := flag.String("db", "sqlite", "the database: sqlite, mysql, mariadb, postgres or sqlserver")
	dsn := flag.String("dsn", "dpbx.db", "the data source name of the database, in the format of its driver")
	migrate := flag.Bool("migrate", false, "make or update the database schema and stop")
	config := flag.String("config", "", "receive calls with the SIP and dialplan configuration in this JSON file")
	flag.Parse()

	switch {
	case *list:
		printModules(os.Stdout)
	case *migrate:
		if err := runMigrate(*db, *dsn); err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	case *config != "":
		cfg, err := readConfig(*config)
		if err == nil {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			reload := hangups()
			err = serve(ctx, cfg, slog.New(slog.NewTextHandler(os.Stderr, nil)), reload,
				func() (*fileConfig, error) { return readConfig(*config) })
			stop()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "dpbx: give -config, -modules or -migrate")
		os.Exit(2)
	}
}

// hangups returns a channel that gets a value for each SIGHUP: the
// signal to reload the configuration.
func hangups() <-chan struct{} {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGHUP)
	out := make(chan struct{}, 1)
	go func() {
		for range sig {
			select {
			case out <- struct{}{}:
			default: // a reload is waiting already
			}
		}
	}()
	return out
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
