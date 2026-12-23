package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/D-Modem/pbx/ldapdir"
	isdnch "github.com/D-Modem/pbx/modules/isdn"
	"github.com/D-Modem/pbx/store"
	"github.com/D-Modem/pbx/web"
)

// setupCodeFile holds the setup code while the wizard runs, for the
// console. Only root can read it.
const setupCodeFile = "/run/dpbx/setup-code"

// needsSetup tells if the configuration needs the setup wizard: it has
// a web GUI with no administrator password.
func needsSetup(cfg *fileConfig) bool { return cfg.Web != nil && cfg.Web.PasswordHash == "" }

// runSetup serves the setup wizard on the address of the web GUI until
// the person finishes it. Then the caller reads the configuration file
// again and starts D-PBX.
//
//   - ctx: the life of the wizard.
//   - path: the configuration file.
//   - cfg: the configuration in the file.
//   - log: the logger.
func runSetup(ctx context.Context, path string, cfg *fileConfig, log *slog.Logger) error {
	addr, err := onNetwork(cfg.Networks, cfg.Web.Network, cfg.Web.Addr, "127.0.0.1:8080")
	if err != nil {
		return err
	}
	code := web.NewSetupCode()
	if err := os.MkdirAll(filepath.Dir(setupCodeFile), 0o755); err == nil {
		if err := os.WriteFile(setupCodeFile, []byte(code+"\n"), 0o600); err != nil {
			log.Warn("dpbx: setup code file", "err", err)
		}
	}
	defer os.Remove(setupCodeFile)
	w, err := web.NewSetup(cfg.Web.Secure, code, setupDeps{path: path, run: runOutput}, log)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Warn("dpbx: the setup wizard waits: open the web GUI and type the setup code", "addr", addr, "code", code)
	return w.Serve(ctx, l)
}

// runOutput runs a program and returns its output and error output.
func runOutput(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// setupDeps is the web.SetupDeps of dpbx.
type setupDeps struct {
	path string
	// run runs a program and returns its output; a test replaces it.
	run func(ctx context.Context, name string, args ...string) (string, error)
	// dahdiDir is the folder of the DAHDI settings; default /etc/dahdi.
	dahdiDir string
}

// Spans runs dahdi_scan. With no DAHDI tools, the machine has no spans.
func (d setupDeps) Spans(ctx context.Context) ([]web.Span, error) {
	if _, err := exec.LookPath("dahdi_scan"); err != nil && d.dahdiDir == "" {
		return nil, nil
	}
	out, err := d.run(ctx, "dahdi_scan")
	if err != nil {
		return nil, fmt.Errorf("dahdi_scan: %v: %s", err, strings.TrimSpace(out))
	}
	return parseDAHDIScan(out), nil
}

// parseDAHDIScan reads the output of dahdi_scan: a block for each
// span, with a "[N]" line and then "key=value" lines.
func parseDAHDIScan(out string) []web.Span {
	var spans []web.Span
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			n, _ := strconv.Atoi(line[1 : len(line)-1])
			spans = append(spans, web.Span{Number: n})
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || len(spans) == 0 {
			continue
		}
		sp := &spans[len(spans)-1]
		switch k {
		case "description":
			sp.Description = v
		case "type":
			sp.Type = v
		case "alarms":
			sp.Alarms = v
		case "basechan":
			sp.BaseChan, _ = strconv.Atoi(v)
		case "totchans":
			sp.Channels, _ = strconv.Atoi(v)
		case "port":
			sp.Ports = append(sp.Ports, v)
		}
	}
	return spans
}

// FetchFirmware runs dahdi-fw-get, which downloads the firmware of the
// cards and of their echo canceller modules.
func (d setupDeps) FetchFirmware(ctx context.Context) (string, error) {
	return d.run(ctx, "dahdi-fw-get")
}

// TestDatabase opens the database and closes it.
func (setupDeps) TestDatabase(ctx context.Context, database, dsn string) error {
	s, err := openNewStore(ctx, database, dsn)
	if err != nil {
		return err
	}
	return s.Close()
}

// dataDir is the folder of the data of D-PBX. The wizard makes the
// folder of a new SQLite file only in it.
const dataDir = "/var/lib/dpbx"

// openNewStore opens a database. For a SQLite file in dataDir, it
// first makes the folder of the file. Another folder must exist.
func openNewStore(ctx context.Context, database, dsn string) (*store.Store, error) {
	if database == "sqlite" && !strings.Contains(dsn, ":") {
		dir := filepath.Dir(filepath.Clean(dsn))
		if dir == dataDir || strings.HasPrefix(dir, dataDir+"/") {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return nil, err
			}
		}
	}
	return store.Open(ctx, database, dsn)
}

// TestDirectory reads the users of the directory.
func (setupDeps) TestDirectory(ctx context.Context, c ldapdir.Config) (string, error) {
	return checkDirectory(ctx, c)
}

// Finish applies the result of the wizard. It changes the database
// first and the configuration file last, so that a failure leaves the
// wizard in place and the person can try again.
func (d setupDeps) Finish(ctx context.Context, r web.SetupResult) error {
	cfg, err := readConfig(d.path)
	if err != nil {
		return err
	}
	// 1. The database and the first user.
	s, err := openNewStore(ctx, r.Database, r.DSN)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.Migrate(ctx, store.Migrations); err != nil {
		return err
	}
	sc := storeConfig{Database: r.Database, DSN: r.DSN}
	if cfg.Store != nil {
		sc.Tenant = cfg.Store.Tenant
	}
	tenant, err := s.Tenant(ctx, tenantName(&sc), true)
	if err != nil {
		return err
	}
	if r.User != nil {
		// A second try after a failure must not add the user again.
		have, err := s.ListExtensions(ctx, tenant)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(have, func(e store.Extension) bool { return e.Number == r.User.Number }) {
			if _, err := s.AddExtension(ctx, tenant, *r.User); err != nil {
				return fmt.Errorf("the first user: %w", err)
			}
		}
	}
	// 2. The cards.
	if r.EchoCanceller != "" {
		if err := d.configureDAHDI(ctx, r.EchoCanceller, len(r.ISDN) > 0); err != nil {
			return err
		}
	}
	// 3. The configuration file.
	wc := *cfg.Web
	wc.User, wc.PasswordHash = r.AdminUser, r.PasswordHash
	keys := map[string]any{"web": wc, "store": sc}
	if r.LDAP != nil {
		keys["ldap"] = r.LDAP
	}
	if len(r.ISDN) > 0 {
		ic := isdnch.Config{}
		if cfg.ISDN != nil {
			ic = *cfg.ISDN
		}
		for _, sp := range r.ISDN {
			// A span of the same name, from a try before, is replaced.
			ic.Spans = slices.DeleteFunc(ic.Spans, func(c isdnch.SpanConfig) bool { return c.Name == sp.Name })
			ic.Spans = append(ic.Spans, isdnch.SpanConfig{Name: sp.Name, Type: sp.Type, Side: sp.Side,
				Channel: sp.Channel, Law: sp.Law})
		}
		keys["isdn"] = ic
	}
	return writeTopKeys(d.path, keys)
}

// writeTopKeys sets keys of the top object of the configuration file,
// checks the new file and writes it.
//
//   - path: the configuration file.
//   - keys: the values by key; each value goes in as indented JSON.
func writeTopKeys(path string, keys map[string]any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// A fixed order, so that a new file always looks the same.
	for _, k := range []string{"web", "store", "ldap", "isdn"} {
		v, ok := keys[k]
		if !ok {
			continue
		}
		val, err := json.MarshalIndent(v, "  ", "  ")
		if err != nil {
			return err
		}
		if b, err = setTopKey(b, k, val); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&fileConfig{}); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return replaceFile(path, b)
}

// echoCan finds the echo_can line of genconf_parameters.
var echoCan = regexp.MustCompile(`(?m)^#?\s*echo_can\s.*$`)

// dchan finds the D channel lines of system.conf.
var dchan = regexp.MustCompile(`(?m)^dchan=`)

// configureDAHDI writes the settings of the cards: it sets the echo
// canceller in genconf_parameters, runs dahdi_genconf, gives the D
// channels to the HDLC driver for D-PBX (hardhdlc), and loads the
// result with dahdi_cfg.
//
//   - ctx: the time limit.
//   - ec: the echo canceller: "oslec", "mg2" or "none".
//   - isdn: the spans are ISDN lines of D-PBX.
func (d setupDeps) configureDAHDI(ctx context.Context, ec string, isdn bool) error {
	dir := d.dahdiDir
	if dir == "" {
		dir = "/etc/dahdi"
	}
	params := filepath.Join(dir, "genconf_parameters")
	b, err := os.ReadFile(params)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	line := "echo_can\t" + ec
	if echoCan.Match(b) {
		b = echoCan.ReplaceAll(b, []byte(line))
	} else {
		b = append(b, []byte(line+"\n")...)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(params, b, 0o644); err != nil {
		return err
	}
	if out, err := d.run(ctx, "dahdi_genconf", "system"); err != nil {
		return fmt.Errorf("dahdi_genconf: %v: %s", err, strings.TrimSpace(out))
	}
	if isdn {
		sys := filepath.Join(dir, "system.conf")
		b, err := os.ReadFile(sys)
		if err != nil {
			return err
		}
		if err := os.WriteFile(sys, dchan.ReplaceAll(b, []byte("hardhdlc=")), 0o644); err != nil {
			return err
		}
	}
	if out, err := d.run(ctx, "dahdi_cfg", "-vv"); err != nil {
		return fmt.Errorf("dahdi_cfg: %v: %s", err, strings.TrimSpace(out))
	}
	return nil
}
