// Package backup makes and restores backups of D-PBX: the
// configuration file, the rows of the database, and the spool files
// (voicemail, recordings, wake-up calls, hot-desk log-ins). A backup is
// one .tar.gz file. The database rows are in a portable form
// (store.Dump), so a backup of one database can restore into another,
// for example from SQLite to PostgreSQL.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/D-Modem/pbx/system/store"
)

// The names in the archive.
const (
	manifestName = "MANIFEST.json"
	configName   = "config.json"
	storeName    = "store.jsonl"
	filesDir     = "files/" // then the absolute path of each file, with no leading "/"
)

// format is the format of the archive that Write makes.
const format = 1

// DefaultPaths are the spool folders of a backup with no paths.
var DefaultPaths = []string{"/var/spool/dpbx"}

// Manifest is the first file of a backup. It tells what the backup has.
type Manifest struct {
	Format  int       `json:"format"`
	Created time.Time `json:"created"`
	Config  bool      `json:"config"` // the backup has the configuration file
	Store   string    `json:"store"`  // the database of the dump, for example "sqlite"; empty for none
	Rows    int       `json:"rows"`   // the rows of the dump
	Paths   []string  `json:"paths"`  // the folders and files of the backup, as absolute paths
	Files   int       `json:"files"`  // the files under the paths
}

// Options are what a backup has.
type Options struct {
	// Config is the configuration file; empty for none.
	Config string
	// Store is the database; nil for none.
	Store *store.Store
	// Paths are the folders and files to keep. Missing paths are
	// skipped.
	Paths []string
	// Exclude are folders or files under Paths to leave out, for
	// example the call recordings.
	Exclude []string
}

// Write writes a backup to w as .tar.gz. The backup has secrets (SIP
// passwords and PINs): keep it where only the administrator can read
// it.
func Write(ctx context.Context, w io.Writer, o Options) (Manifest, error) {
	m := Manifest{Format: format, Created: time.Now().UTC(), Config: o.Config != ""}
	paths, err := absAll(o.Paths)
	if err != nil {
		return m, err
	}
	exclude, err := absAll(o.Exclude)
	if err != nil {
		return m, err
	}
	m.Paths = paths

	// The database and the file list come first, so that the manifest
	// at the start of the archive has the counts. The dump goes to a
	// temporary file: the call records can be large.
	var dump *os.File
	if o.Store != nil {
		m.Store = o.Store.Dialect.Name
		if dump, err = os.CreateTemp("", "dpbx-dump-*.jsonl"); err != nil {
			return m, fmt.Errorf("backup: %w", err)
		}
		defer func() { dump.Close(); os.Remove(dump.Name()) }()
		if m.Rows, err = o.Store.Dump(ctx, dump, store.Schema(store.Migrations)); err != nil {
			return m, err
		}
	}
	files, err := listFiles(paths, exclude)
	if err != nil {
		return m, err
	}
	m.Files = len(files)

	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	b, _ := json.MarshalIndent(m, "", " ")
	if err := addBytes(tw, manifestName, b, m.Created); err != nil {
		return m, err
	}
	if o.Config != "" {
		b, err := os.ReadFile(o.Config)
		if err != nil {
			return m, fmt.Errorf("backup: %w", err)
		}
		if err := addBytes(tw, configName, b, m.Created); err != nil {
			return m, err
		}
	}
	if dump != nil {
		if err := addStream(tw, storeName, dump, m.Created); err != nil {
			return m, err
		}
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return m, err
		}
		if err := addFile(tw, f); err != nil {
			return m, err
		}
	}
	if err := tw.Close(); err != nil {
		return m, err
	}
	return m, gz.Close()
}

// absAll returns the clean absolute form of each path.
func absAll(paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		a, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("backup: %w", err)
		}
		out = append(out, a)
	}
	return out, nil
}

// under tells if p is the folder dir or a path in it.
func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// listFiles returns the regular files under the paths, not under an
// excluded path. Links and special files are skipped.
func listFiles(paths, exclude []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, root := range paths {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) && p == root {
				return nil // a missing path has no files
			}
			if err != nil {
				return err
			}
			for _, x := range exclude {
				if under(p, x) {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
			}
			if d.Type().IsRegular() && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("backup: %w", err)
		}
	}
	return out, nil
}

// addBytes adds a file with the data b, mode 0600.
func addBytes(tw *tar.Writer, name string, b []byte, mod time.Time) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(b)), ModTime: mod, Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err := tw.Write(b)
	return err
}

// addStream adds the data of a temporary file from its start, mode
// 0600.
func addStream(tw *tar.Writer, name string, f *os.File, mod time.Time) error {
	size, err := f.Seek(0, io.SeekCurrent)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: mod, Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err = io.CopyN(tw, f, size)
	return err
}

// addFile adds a file of the disk under filesDir. A file that is gone
// is skipped, because the spool changes while D-PBX runs.
func addFile(tw *tar.Writer, p string) error {
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	h := &tar.Header{
		Name: filesDir + strings.TrimPrefix(filepath.ToSlash(p), "/"), Typeflag: tar.TypeReg,
		Mode: int64(st.Mode().Perm()), Size: st.Size(), ModTime: st.ModTime(),
	}
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	// A file that grows while it is copied keeps the size of the header.
	_, err = io.CopyN(tw, f, st.Size())
	if err != nil {
		return fmt.Errorf("backup: %s: %w", p, err)
	}
	return nil
}

// RestoreOptions are where a restore puts the parts of a backup.
type RestoreOptions struct {
	// Config is where the configuration file goes; empty to skip it.
	// If the file exists and Overwrite is false, it goes to
	// Config + ".restored".
	Config string
	// Store is the database for the rows; nil to skip them. Migrate it
	// first.
	Store *store.Store
	// Replace deletes the rows that the database has. Without it, a
	// database with rows is an error.
	Replace bool
	// Files restores the spool files. Root, if set, is put before each
	// path, for example to look at a backup in another folder.
	Files bool
	Root  string
	// Allow, if set, are the only folders that files can go to, for
	// example the paths of the configuration. A backup names its own
	// paths, so a changed backup could name others.
	Allow []string
	// Overwrite replaces files that exist. Without it, they stay.
	Overwrite bool
}

// Restored tells what a restore did.
type Restored struct {
	Manifest Manifest
	Config   string // the file that got the configuration; empty for none
	Rows     int    // the rows that went into the database
	Files    int    // the files that were written
	Skipped  int    // the files that were there already
}

// open reads the manifest at the start of a backup. It returns the
// reader of the archive at the next entry.
//
//   - r: the .tar.gz file.
func open(r io.Reader) (*tar.Reader, Manifest, error) {
	var m Manifest
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, m, fmt.Errorf("backup: not a backup: %w", err)
	}
	tr := tar.NewReader(gz)
	h, err := tr.Next()
	if err != nil || h.Name != manifestName {
		return nil, m, errors.New("backup: not a backup: no manifest")
	}
	if err := json.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&m); err != nil {
		return nil, m, fmt.Errorf("backup: manifest: %w", err)
	}
	if m.Format != format {
		return nil, m, fmt.Errorf("backup: format %d is not known", m.Format)
	}
	return tr, m, nil
}

// ReadManifest reads only the manifest of a backup, for example to show
// what a backup has before a restore.
//
//   - r: the .tar.gz file.
func ReadManifest(r io.Reader) (Manifest, error) {
	_, m, err := open(r)
	return m, err
}

// Restore reads a backup of Write and restores the parts of o.
func Restore(ctx context.Context, r io.Reader, o RestoreOptions) (Restored, error) {
	var res Restored
	tr, m, err := open(r)
	if err != nil {
		return res, err
	}
	res.Manifest = m
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return res, nil
		}
		if err != nil {
			return res, fmt.Errorf("backup: %w", err)
		}
		if strings.Contains(h.Name, "..") {
			// No entry of Write has "..": the archive was changed.
			return res, fmt.Errorf("backup: %s has \"..\"", h.Name)
		}
		switch {
		case h.Name == configName && o.Config != "":
			if res.Config, err = restoreConfig(tr, o); err != nil {
				return res, err
			}
		case h.Name == storeName && o.Store != nil:
			if res.Rows, err = o.Store.Load(ctx, tr, store.Schema(store.Migrations), o.Replace); err != nil {
				return res, err
			}
		case strings.HasPrefix(h.Name, filesDir) && o.Files:
			wrote, err := restoreFile(tr, h, res.Manifest.Paths, o)
			if err != nil {
				return res, err
			}
			if wrote {
				res.Files++
			} else {
				res.Skipped++
			}
		}
	}
}

// restoreConfig writes the configuration file and returns its name.
func restoreConfig(r io.Reader, o RestoreOptions) (string, error) {
	name := o.Config
	if _, err := os.Stat(name); err == nil && !o.Overwrite {
		name += ".restored"
	}
	return name, writeFile(name, r, 0o600)
}

// restoreFile writes one spool file. It refuses a path that is not
// under a path of the manifest, so that a changed archive cannot write
// in other places. It returns false if the file exists and Overwrite
// is false.
func restoreFile(r io.Reader, h *tar.Header, paths []string, o RestoreOptions) (bool, error) {
	if h.Typeflag != tar.TypeReg {
		return false, fmt.Errorf("backup: %s is not a regular file", h.Name)
	}
	p := "/" + strings.TrimPrefix(h.Name, filesDir)
	if path.Clean(p) != p {
		return false, fmt.Errorf("backup: %s is not a clean path", h.Name)
	}
	p = filepath.FromSlash(p)
	if !underAny(p, paths) {
		return false, fmt.Errorf("backup: %s is outside the paths of the backup", p)
	}
	if o.Allow != nil && !underAny(p, o.Allow) {
		return false, fmt.Errorf("backup: %s is outside the paths of the configuration", p)
	}
	dst := p
	if o.Root != "" {
		dst = filepath.Join(o.Root, p)
	}
	if _, err := os.Lstat(dst); err == nil && !o.Overwrite {
		return false, nil
	}
	return true, writeFile(dst, r, fs.FileMode(h.Mode).Perm())
}

// underAny tells if p is under one of the folders.
func underAny(p string, dirs []string) bool {
	for _, d := range dirs {
		if under(p, filepath.Clean(d)) {
			return true
		}
	}
	return false
}

// writeFile writes a file through a new file and a rename, so that a
// failure does not leave half a file. It makes the folders.
func writeFile(name string, r io.Reader, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	tmp := name + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, name)
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("backup: %s: %w", name, err)
	}
	return nil
}
