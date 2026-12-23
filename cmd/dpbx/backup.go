package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/D-Modem/pbx/system/backup"
	"github.com/D-Modem/pbx/system/store"
)

// backupConfig returns the "backup" object of cfg with its defaults.
func backupConfig(cfg *fileConfig) backup.Config {
	var bc backup.Config
	if cfg.Backup != nil {
		bc = *cfg.Backup
	}
	bc.Defaults()
	return bc
}

// openBackupStore opens the database of cfg for a backup or a restore;
// nil if cfg has no "store". The caller closes it.
func openBackupStore(ctx context.Context, cfg *fileConfig) (*store.Store, error) {
	if cfg.Store == nil {
		return nil, nil
	}
	return store.Open(ctx, cfg.Store.Database, cfg.Store.DSN)
}

// runBackup writes a backup of the configuration file, the database
// and the spool files to out ("-" for standard output).
//
//   - configPath: the configuration file (-config).
func runBackup(ctx context.Context, configPath, out string, stderr io.Writer) error {
	cfg, err := readConfig(configPath)
	if err != nil {
		return err
	}
	s, err := openBackupStore(ctx, cfg)
	if err != nil {
		return err
	}
	if s != nil {
		defer s.Close()
	}
	bc := backupConfig(cfg)
	opts := backup.Options{Config: configPath, Store: s, Paths: bc.Paths, Exclude: bc.Exclude}
	var m backup.Manifest
	if out == "-" {
		m, err = backup.Write(ctx, os.Stdout, opts)
	} else {
		m, err = writeBackupFile(ctx, out, opts)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "dpbx: backup %s: configuration, %d database rows, %d files\n", out, m.Rows, m.Files)
	return nil
}

// writeBackupFile writes a backup to a new file with mode 0600, through
// a temporary file so that a failure leaves no half backup.
func writeBackupFile(ctx context.Context, name string, opts backup.Options) (backup.Manifest, error) {
	tmp := name + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return backup.Manifest{}, err
	}
	m, err := backup.Write(ctx, f, opts)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, name)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return m, err
}

// runRestore restores a backup. If the configuration file is missing,
// it comes from the backup first; then the database rows go into the
// database of that configuration, and the spool files go to their
// paths.
//
//   - configPath: the configuration file (-config).
//   - in: the backup file.
//   - replace: delete the rows that the database has.
//   - overwrite: replace the configuration file and spool files that
//     exist.
func runRestore(ctx context.Context, configPath, in string, replace, overwrite bool, stderr io.Writer) error {
	open := func() (*os.File, error) { return os.Open(in) }
	if _, err := os.Stat(configPath); errors.Is(err, os.ErrNotExist) || overwrite {
		f, err := open()
		if err != nil {
			return err
		}
		res, err := backup.Restore(ctx, f, backup.RestoreOptions{Config: configPath, Overwrite: true})
		f.Close()
		if err != nil {
			return err
		}
		if res.Config != "" {
			fmt.Fprintf(stderr, "dpbx: restored the configuration to %s\n", res.Config)
		}
	}
	cfg, err := readConfig(configPath)
	if err != nil {
		return err
	}
	s, err := openBackupStore(ctx, cfg)
	if err != nil {
		return err
	}
	if s != nil {
		defer s.Close()
		if err := s.Migrate(ctx, store.Migrations); err != nil {
			return err
		}
	}
	f, err := open()
	if err != nil {
		return err
	}
	defer f.Close()
	bc := backupConfig(cfg)
	res, err := backup.Restore(ctx, f, backup.RestoreOptions{Store: s, Replace: replace, Files: true, Overwrite: overwrite, Allow: bc.Paths})
	if err != nil {
		return err
	}
	if s == nil && res.Manifest.Store != "" {
		fmt.Fprintln(stderr, `dpbx: the configuration has no "store": the database rows of the backup are not restored`)
	}
	fmt.Fprintf(stderr, "dpbx: restored %d database rows and %d files; %d files were there already\n", res.Rows, res.Files, res.Skipped)
	return nil
}

// startBackups makes the automatic backups of cfg until ctx ends, if
// "backup" has a "dir".
func startBackups(ctx context.Context, cfg *fileConfig, log *slog.Logger) {
	if cfg.Backup == nil || cfg.Backup.Dir == "" || cfg.path == "" {
		return
	}
	bc := backupConfig(cfg)
	go backup.Run(ctx, bc, func(ctx context.Context) (backup.Options, func(), error) {
		// The database opens for each backup, and closes after it.
		s, err := openBackupStore(ctx, cfg)
		if err != nil {
			return backup.Options{}, nil, err
		}
		release := func() {}
		if s != nil {
			release = func() { s.Close() }
		}
		return backup.Options{Config: cfg.path, Store: s, Paths: bc.Paths, Exclude: bc.Exclude}, release, nil
	}, log)
}
