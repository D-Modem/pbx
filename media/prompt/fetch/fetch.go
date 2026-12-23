// Package fetch downloads open voice prompt sets, for example the
// sounds of the Asterisk project, into the prompt folder of D-PBX
// (prompt.Library). It keeps the license and credit files of each set,
// and writes an attribution file for each set and a NOTICE.txt file for
// the folder.
//
// The sets are not part of D-PBX and are not in its source or its
// binary. Each set has its own license (see Catalogue).
package fetch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tts"
	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/system/sandbox"
)

// Limits on the downloads, against a broken or hostile server.
const (
	maxArchive = 256 << 20 // the largest archive
	maxFile    = 16 << 20  // the largest file in an archive
)

// ManifestFile and NoticeFile are the files that Fetch writes in the
// root of the prompt folder. LicenseDir is the folder, in each language
// folder, of the license files of the sets.
const (
	ManifestFile = "prompts.json"
	NoticeFile   = "NOTICE.txt"
	LicenseDir   = "licenses"
)

// Installed is the record of one installed set in ManifestFile.
type Installed struct {
	ID         string    `json:"id"`
	Language   string    `json:"language"`
	Title      string    `json:"title"`
	Voice      string    `json:"voice"`
	Copyright  string    `json:"copyright"`
	License    string    `json:"license"`
	LicenseURL string    `json:"license_url"`
	Source     string    `json:"source"`
	SHA256     string    `json:"sha256"`
	Converted  bool      `json:"converted"` // GSM files became WAV files
	Note       string    `json:"note,omitempty"`
	Prompts    int       `json:"prompts"`
	Fetched    time.Time `json:"fetched"`
}

// Fetcher downloads and installs sets. The zero value works: it uses
// http.DefaultClient and ffmpeg.
type Fetcher struct {
	// Client makes the downloads; nil uses http.DefaultClient.
	Client *http.Client
	// ConvertGSM decodes a GSM 06.10 file to 16-bit samples at 8000
	// Hz; nil uses FFmpegGSM.
	ConvertGSM func(ctx context.Context, gsm []byte) ([]int16, error)
	// Log gets one line for each step; nil for none.
	Log io.Writer
	// Now gives the time of the records; nil uses time.Now.
	Now func() time.Time
}

// Fetch downloads one set, checks its hash, and installs its prompts in
// dir/<language>/ as WAV files. A prompt that is already there is
// replaced. Then it updates ManifestFile and NoticeFile.
//
//   - dir: the root of the prompt folder (prompt.LibraryConfig.Dir).
//   - set: the set, from Catalogue.
func (f *Fetcher) Fetch(ctx context.Context, dir string, set Set) (Installed, error) {
	if set.Format == GSM && f.ConvertGSM == nil {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			return Installed{}, fmt.Errorf("fetch: %s has GSM files: install ffmpeg to convert them", set.ID)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Installed{}, err
	}
	f.logf("%s: download %.1f MB from %s", set.ID, float64(set.Size)/1e6, set.URL)
	archive, err := f.download(ctx, dir, set)
	if err != nil {
		return Installed{}, err
	}
	defer os.Remove(archive)

	n, err := f.extract(ctx, archive, filepath.Join(dir, set.Language), set)
	if err != nil {
		return Installed{}, err
	}
	rec := record(set, n, f.now())
	if err := writeFile(filepath.Join(dir, set.Language, LicenseDir, set.ID, "ATTRIBUTION.txt"), []byte(attribution(rec))); err != nil {
		return Installed{}, err
	}
	if err := updateManifest(dir, rec); err != nil {
		return Installed{}, err
	}
	f.logf("%s: %d prompts in %s", set.ID, n, filepath.Join(dir, set.Language))
	return rec, nil
}

// download writes the archive of a set to a temporary file in dir and
// checks its hash. It returns the name of the file.
func (f *Fetcher) download(ctx context.Context, dir string, set Set) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, set.URL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "dpbx-fetch-prompts")
	client := f.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch: %s: %w", set.ID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch: %s: %s: %s", set.ID, set.URL, resp.Status)
	}

	tmp, err := os.CreateTemp(dir, ".download-*.tar.gz")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxArchive+1))
	err = errors.Join(err, tmp.Close())
	switch {
	case err != nil:
	case n > maxArchive:
		err = fmt.Errorf("fetch: %s: the archive is larger than %d MB", set.ID, maxArchive>>20)
	case hex.EncodeToString(h.Sum(nil)) != set.SHA256:
		err = fmt.Errorf("fetch: %s: the SHA-256 hash of the archive is not %s: the file on the server changed", set.ID, set.SHA256)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// gsmJob is one GSM file to convert after the archive is read.
type gsmJob struct {
	dst string
	gsm []byte
}

// extract installs the prompts and the license files of the archive
// in langDir. It returns the number of prompts.
func (f *Fetcher) extract(ctx context.Context, archive, langDir string, set Set) (int, error) {
	file, err := os.Open(archive)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return 0, fmt.Errorf("fetch: %s: %w", set.ID, err)
	}
	tr := tar.NewReader(gz)
	licenses := filepath.Join(langDir, LicenseDir, set.ID)
	count := 0
	var jobs []gsmJob
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("fetch: %s: %w", set.ID, err)
		}
		if hdr.Typeflag != tar.TypeReg || strings.Contains(hdr.Name, "..") {
			continue // folders, links, other entries and unsafe paths are not used
		}
		if hdr.Size > maxFile {
			return 0, fmt.Errorf("fetch: %s: %s is larger than %d MB", set.ID, hdr.Name, maxFile>>20)
		}
		name := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if base := path.Base(name); isDoc(base) && prompt.ValidName(base) {
			b, err := io.ReadAll(tr)
			if err == nil {
				err = writeFile(filepath.Join(licenses, base), b)
			}
			if err != nil {
				return 0, err
			}
			continue
		}
		rel, ok := promptName(set, name)
		if !ok {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return 0, fmt.Errorf("fetch: %s: %w", set.ID, err)
		}
		dst := filepath.Join(langDir, filepath.FromSlash(rel)) + ".wav"
		count++
		if set.Format == GSM {
			jobs = append(jobs, gsmJob{dst: dst, gsm: b})
			continue
		}
		if _, _, err := wav.Decode(bytes.NewReader(b)); err != nil {
			return 0, fmt.Errorf("fetch: %s: %s: %w", set.ID, name, err)
		}
		if err := writeFile(dst, b); err != nil {
			return 0, err
		}
	}
	if len(jobs) > 0 {
		f.logf("%s: convert %d GSM files to WAV", set.ID, len(jobs))
	}
	return count, f.convert(ctx, jobs)
}

// convert runs the GSM jobs, one for each processor at a time.
func (f *Fetcher) convert(ctx context.Context, jobs []gsmJob) error {
	conv := f.ConvertGSM
	if conv == nil {
		conv = FFmpegGSM
	}
	work := make(chan gsmJob)
	errs := make(chan error, len(jobs))
	var wg sync.WaitGroup
	for range min(runtime.NumCPU(), max(len(jobs), 1)) {
		wg.Go(func() {
			for j := range work {
				errs <- convertOne(ctx, conv, j)
			}
		})
	}
	for _, j := range jobs {
		work <- j
	}
	close(work)
	wg.Wait()
	close(errs)
	var all []error
	for err := range errs {
		all = append(all, err)
	}
	return errors.Join(all...)
}

// convertOne decodes one GSM file and writes it as WAV.
func convertOne(ctx context.Context, conv func(context.Context, []byte) ([]int16, error), j gsmJob) error {
	s, err := conv(ctx, j.gsm)
	if err != nil {
		return fmt.Errorf("fetch: convert %s: %w", j.dst, err)
	}
	var b bytes.Buffer
	if err := wav.Encode(&b, s, tts.Rate); err != nil {
		return err
	}
	return writeFile(j.dst, b.Bytes())
}

// FFmpegGSM decodes a GSM 06.10 file with ffmpeg, to 16-bit samples at
// 8000 Hz.
func FFmpegGSM(ctx context.Context, gsm []byte) ([]int16, error) {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error",
		"-f", "gsm", "-i", "pipe:0", "-f", "s16le", "-ac", "1", "-ar", "8000", "pipe:1")
	cmd.Stdin = bytes.NewReader(gsm)
	defer sandbox.Apply(cmd, sandbox.Media)()
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	b := out.Bytes()
	s := make([]int16, len(b)/2)
	for i := range s {
		s[i] = int16(uint16(b[2*i]) | uint16(b[2*i+1])<<8)
	}
	return s, nil
}

// promptName returns the prompt name of an audio file of the archive,
// and false if the file is not a prompt of the set.
func promptName(set Set, name string) (string, bool) {
	if path.Ext(name) != "."+string(set.Format) {
		return "", false
	}
	rest, ok := strings.CutPrefix(name, set.Strip)
	if !ok {
		return "", false
	}
	rest = strings.TrimSuffix(rest, path.Ext(rest))
	if set.Drop != "" {
		parts := strings.Split(rest, "/")
		folders := slices.DeleteFunc(parts[:len(parts)-1], func(p string) bool { return p == set.Drop })
		rest = strings.Join(append(folders, parts[len(parts)-1]), "/")
	}
	return rest, prompt.ValidName(rest) && !strings.HasPrefix(rest, LicenseDir+"/")
}

// docPrefixes are the starts of the names of license, credit and text
// files that Fetch keeps with a set.
var docPrefixes = []string{"license", "licence", "licencia", "copying", "credits", "changes", "readme", "leeme", "missing"}

// isDoc tells if a file of an archive is a license, a credit or a text
// file of the set.
func isDoc(base string) bool {
	low := strings.ToLower(base)
	if ext := path.Ext(low); ext == ".txt" || ext == ".pdf" {
		return true
	}
	for _, p := range docPrefixes {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}

// record makes the manifest record of an installed set.
func record(set Set, prompts int, now time.Time) Installed {
	return Installed{
		ID: set.ID, Language: set.Language, Title: set.Title, Voice: set.Voice,
		Copyright: set.Copyright, License: set.License.Name, LicenseURL: set.License.URL,
		Source: set.URL, SHA256: set.SHA256, Converted: set.Format == GSM, Note: set.Note,
		Prompts: prompts, Fetched: now.UTC().Truncate(time.Second),
	}
}

// attribution returns the attribution text of one set.
func attribution(r Installed) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", r.ID, r.Title)
	fmt.Fprintf(&b, "  Voice: %s\n", r.Voice)
	fmt.Fprintf(&b, "  %s\n", r.Copyright)
	fmt.Fprintf(&b, "  License: %s <%s>\n", r.License, r.LicenseURL)
	fmt.Fprintf(&b, "  Source: %s\n", r.Source)
	fmt.Fprintf(&b, "  SHA-256: %s\n", r.SHA256)
	fmt.Fprintf(&b, "  Folder: %s (%d prompts; license files in %s/%s/%s)\n", r.Language, r.Prompts, r.Language, LicenseDir, r.ID)
	if r.Converted {
		b.WriteString("  Changes: the GSM 06.10 files were converted to 16-bit WAV files at 8000 Hz. The words and the voice did not change.\n")
	} else {
		b.WriteString("  Changes: none.\n")
	}
	if r.Note != "" {
		fmt.Fprintf(&b, "  Note: %s\n", r.Note)
	}
	return b.String()
}

// noticeHead is the start of NoticeFile.
const noticeHead = `Voice prompts in this folder
============================

"dpbx -fetch-prompts" downloaded these prompt sets. They are not part of
D-PBX, and the D-PBX licenses do not apply to them. Each set has its own
license, below. The license and credit files of each set are in
<language>/licenses/<set>/.

When you give these files to other persons, give them this file and the
license files too. Do not remove the names of the voice artists and the
license holders.

`

// updateManifest adds or replaces a record in ManifestFile and writes
// NoticeFile again from all the records.
func updateManifest(dir string, rec Installed) error {
	var all []Installed
	b, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(b, &all); err != nil {
			return fmt.Errorf("fetch: %s: %w", ManifestFile, err)
		}
	}
	all = slices.DeleteFunc(all, func(r Installed) bool { return r.ID == rec.ID })
	all = append(all, rec)
	slices.SortFunc(all, func(a, b Installed) int {
		return strings.Compare(a.Language+"\x00"+a.ID, b.Language+"\x00"+b.ID)
	})
	out, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, ManifestFile), append(out, '\n')); err != nil {
		return err
	}
	var notice strings.Builder
	notice.WriteString(noticeHead)
	for _, r := range all {
		notice.WriteString(attribution(r))
		notice.WriteString("\n")
	}
	return writeFile(filepath.Join(dir, NoticeFile), []byte(notice.String()))
}

// writeFile writes a file through a temporary file and a rename, so
// that a call never reads half a prompt.
func writeFile(dst string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	err = errors.Join(err, tmp.Chmod(0o644), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// now returns the time of the records.
func (f *Fetcher) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// logf writes one progress line.
func (f *Fetcher) logf(format string, args ...any) {
	if f.Log != nil {
		fmt.Fprintf(f.Log, format+"\n", args...)
	}
}
