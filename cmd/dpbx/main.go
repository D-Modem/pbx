// Command dpbx is the D-PBX server.
//
// It lists the modules in the binary, it makes or updates the database
// schema, and it receives SIP calls with the configuration of a JSON
// file (-config) and of the database. With "web" in the file, it serves
// the web GUI.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/store"
	"github.com/D-Modem/pbx/system/web"
)

func main() {
	list := flag.Bool("modules", false, "list the modules in this binary and stop")
	db := flag.String("db", "sqlite", "the database: sqlite, mysql, mariadb, postgres or sqlserver")
	dsn := flag.String("dsn", "dpbx.db", "the data source name of the database, in the format of its driver")
	migrate := flag.Bool("migrate", false, "make or update the database schema and stop")
	config := flag.String("config", "", "receive calls with the SIP and dialplan configuration in this JSON file")
	hash := flag.Bool("hash-password", false, "read a password from standard input, write its hash for web.password_hash and stop")
	newTok := flag.Bool("new-token", false, "write a new token for the control API and its hash for api.tokens, and stop")
	consoleFlag := flag.Bool("console", false, "with -config: show the full-screen console on this terminal (tty1 of the D-PBX distribution)")
	motdFlag := flag.Bool("motd", false, "write the message of the day for a shell log-in and stop: the machine, its load and the status of D-PBX (with -config: of that configuration)")
	runPPPFlag := flag.Bool("ppp", false, "with -config: run a PPP server on standard input and output, for the program of a modem profile")
	fetchPrompts := flag.String("fetch-prompts", "", `download open voice prompt sets (set IDs or languages, separated by commas, or "all"); "list" shows the sets and stops`)
	promptsDir := flag.String("prompts-dir", "", `with -fetch-prompts: the prompt folder (default: "dir" of "prompts" in -config, else "prompts")`)
	backupTo := flag.String("backup", "", `with -config: write a backup of the configuration, the database and the spool files to this .tar.gz file ("-" for standard output) and stop`)
	restoreFrom := flag.String("restore", "", "with -config: restore a backup file of -backup and stop. A missing configuration file comes from the backup.")
	replace := flag.Bool("replace", false, "with -restore: delete the rows that the database has before the restore")
	overwrite := flag.Bool("overwrite", false, "with -restore: replace the configuration file and the spool files that exist")
	flag.Parse()

	switch {
	case *list:
		printModules(os.Stdout)
	case *fetchPrompts != "":
		err := func() error {
			dir := *promptsDir
			if dir == "" && *config != "" {
				cfg, err := readConfig(*config)
				if err != nil {
					return err
				}
				if cfg.Prompts != nil {
					dir = cfg.Prompts.Dir
				}
			}
			if dir == "" {
				dir = prompt.DefaultDir
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runFetchPrompts(ctx, *fetchPrompts, dir, os.Stdout)
		}()
		if err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	case *newTok:
		if err := newToken(os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	case *hash:
		if err := hashPassword(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	case *migrate:
		if err := runMigrate(*db, *dsn); err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	case (*backupTo != "" || *restoreFrom != "") && *config != "":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		var err error
		if *backupTo != "" {
			err = runBackup(ctx, *config, *backupTo, os.Stderr)
		} else {
			err = runRestore(ctx, *config, *restoreFrom, *replace, *overwrite, os.Stderr)
		}
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	case *consoleFlag && *config != "":
		if err := runConsole(*config); err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	case *motdFlag:
		runMOTD(*config)
	case *runPPPFlag && *config != "":
		cfg, err := readConfig(*config)
		if err == nil {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			log := slog.New(slog.NewTextHandler(os.Stderr, nil))
			var cl *dirClients
			if cfg.PPP != nil && cfg.PPP.Clients {
				cl, err = openPPPClients(ctx, cfg.Store, cfg.PPP.Limits, log)
			}
			if err == nil {
				var pc pppClients // a nil *dirClients must be a nil interface
				if cl != nil {
					pc = cl
				}
				err = runPPP(ctx, cfg.PPP, pc, os.Stdin, os.Stdout, log)
				if cl != nil {
					cl.Close()
				}
			}
			stop()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	case *config != "":
		cfg, err := readConfig(*config)
		if err == nil {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			log := slog.New(slog.NewTextHandler(os.Stderr, nil))
			// A new installation first runs the setup wizard, which
			// writes the configuration file.
			if needsSetup(cfg) {
				switch err = runSetup(ctx, *config, cfg, log); {
				case err == nil:
					cfg, err = readConfig(*config)
				case ctx.Err() != nil: // stopped during the wizard
					cfg, err = nil, nil
				}
			}
			if err == nil && cfg != nil {
				reload := hangups()
				err = serve(ctx, cfg, log, reload, func() (*fileConfig, error) { return readConfig(*config) })
			}
			stop()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "dpbx:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "dpbx: give -config, -config with -ppp, -backup or -restore, -modules, -migrate, -hash-password, -new-token or -fetch-prompts")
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

// hashPassword reads one line (the password) and writes its bcrypt
// hash.
//
//   - in: the password, ended by a newline or the end of the input.
//   - out: where to write the hash.
func hashPassword(in io.Reader, out io.Writer) error {
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	pw := strings.TrimRight(line, "\r\n")
	if pw == "" {
		return errors.New("no password on standard input")
	}
	h, err := web.HashPassword(pw)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, h)
	return err
}

// newToken writes a new random token for the control API, and the
// hash of the token for "tokens" of the "api" object.
func newToken(out io.Writer) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	_, err := fmt.Fprintf(out, "token: %s\nhash:  %s\n", tok, api.HashToken(tok))
	return err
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
