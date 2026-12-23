package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Config is the "backup" object of the configuration file: the
// backups that D-PBX makes while it runs, and the files of all
// backups.
type Config struct {
	// Dir is the folder of the automatic backups; empty for none.
	Dir string `json:"dir"`
	// Every is the hours between two automatic backups; default 24.
	Every int `json:"every"`
	// Keep is the number of automatic backups to keep; default 7.
	Keep int `json:"keep"`
	// Paths are the spool folders and files of each backup; default
	// DefaultPaths.
	Paths []string `json:"paths"`
	// Exclude are folders or files under Paths to leave out, for
	// example "/var/spool/dpbx/recordings".
	Exclude []string `json:"exclude"`
}

// Defaults sets the default values.
func (c *Config) Defaults() {
	if c.Every <= 0 {
		c.Every = 24
	}
	if c.Keep <= 0 {
		c.Keep = 7
	}
	if c.Paths == nil {
		c.Paths = DefaultPaths
	}
}

// filePrefix and fileSuffix make the names of the automatic backups:
// dpbx-20270105-030000.tar.gz. The time sorts as text.
const (
	filePrefix = "dpbx-"
	fileSuffix = ".tar.gz"
	fileTime   = "20060102-150405"
)

// Save writes one backup into dir, then removes the oldest backups of
// dir after keep. It returns the name of the new file.
//
//   - opts: the parts of the backup.
//   - keep: the backups to keep, the new one included.
func Save(ctx context.Context, dir string, keep int, opts Options) (string, Manifest, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", Manifest{}, fmt.Errorf("backup: %w", err)
	}
	name := filepath.Join(dir, filePrefix+time.Now().UTC().Format(fileTime)+fileSuffix)
	tmp := name + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", Manifest{}, fmt.Errorf("backup: %w", err)
	}
	m, err := Write(ctx, f, opts)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, name)
	}
	if err != nil {
		os.Remove(tmp)
		return "", m, err
	}
	return name, m, prune(dir, keep)
}

// prune removes the oldest automatic backups of dir after keep.
func prune(dir string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	var names []string
	for _, e := range entries {
		if n := e.Name(); e.Type().IsRegular() && strings.HasPrefix(n, filePrefix) && strings.HasSuffix(n, fileSuffix) {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var errs []error
	for len(names) > keep {
		errs = append(errs, os.Remove(filepath.Join(dir, names[0])))
		names = names[1:]
	}
	return errors.Join(errs...)
}

// Run makes a backup every cfg.Every hours until ctx ends. The first
// backup is one interval after the start.
//
//   - opts: returns the parts of each backup and a function that
//     releases them, for example closes the database.
func Run(ctx context.Context, cfg Config, opts func(ctx context.Context) (Options, func(), error), log *slog.Logger) {
	cfg.Defaults()
	t := time.NewTicker(time.Duration(cfg.Every) * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		o, release, err := opts(ctx)
		if err != nil {
			log.Error("backup: failed", "dir", cfg.Dir, "err", err)
			continue
		}
		name, m, err := Save(ctx, cfg.Dir, cfg.Keep, o)
		release()
		if err != nil {
			log.Error("backup: failed", "dir", cfg.Dir, "err", err)
			continue
		}
		log.Info("backup: saved", "file", name, "rows", m.Rows, "files", m.Files)
	}
}
