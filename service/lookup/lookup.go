// Package lookup reads and writes records in the databases and services
// of a site: SQL, HTTP with JSON, and LDAP. Each source has a name in the
// configuration. The dialplan, the scripts and the event scripts use only
// the named sources, so that a script has no free network access.
//
// A record is a map of field names to text values, for example
// {"name": "Ada Lovelace", "account": "A-1001", "vip": "1"}.
package lookup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// Record is one record of a source: field names and text values.
type Record = map[string]string

// ErrNoSource tells that no source has the name.
var ErrNoSource = errors.New("lookup: no such source")

// ErrNoStore tells that a source cannot store records.
var ErrNoStore = errors.New("lookup: the source cannot store records")

// Config is the "lookups" object of the configuration.
type Config struct {
	// Sources are the named sources.
	Sources map[string]SourceConfig `json:"sources"`
	// Caller gives the caller names of the calls from trunks; nil for
	// none.
	Caller *CallerConfig `json:"caller"`
	// Events run scripts at the start and the end of each call; nil
	// for none.
	Events *EventsConfig `json:"events"`
}

// CallerConfig gives the caller names from a source.
type CallerConfig struct {
	Source string `json:"source"` // the source; the key is the caller number
	Field  string `json:"field"`  // the field of the name; default "name"
}

// EventsConfig names the event scripts. The files are in the script
// directory of app.starlark and app.lua; the extension (.star or .lua)
// selects the language.
type EventsConfig struct {
	Dir   string `json:"dir"`   // the script directory; default "scripts"
	Start string `json:"start"` // the script of the call start; empty for none
	End   string `json:"end"`   // the script of the call end; empty for none
}

// SourceConfig is one named source.
type SourceConfig struct {
	// Type is "sql", "http" or "ldap".
	Type string `json:"type"`

	// Database and DSN open an SQL database: "sqlite", "mysql",
	// "mariadb", "postgres" or "sqlserver", and the DSN of the driver.
	Database string `json:"database"`
	DSN      string `json:"dsn"`
	// Query reads one record. Each ? is the key. The columns are the
	// fields.
	Query string `json:"query"`
	// Insert writes a record. Each {field} is the value of the field,
	// sent as a parameter. Empty: the source cannot store.
	Insert string `json:"insert"`

	// URL reads one record with GET. {key} is the key, escaped.
	URL string `json:"url"`
	// Root is the path of the record in the answer, for example
	// "data.0"; empty for the whole answer. A list gives its first
	// item.
	Root string `json:"root"`
	// StoreURL gets a record by POST as a JSON object. Empty: the source
	// cannot store.
	StoreURL string `json:"store_url"`
	// Headers go with each request, for example an Authorization.
	Headers map[string]string `json:"headers"`

	// LDAP is the directory of an "ldap" source.
	LDAP *LDAPConfig `json:"ldap"`

	// Fields map the field names of the record to the columns, the
	// JSON paths ("customer.name") or the LDAP attributes. Empty: all
	// the columns or the top fields, with their own names.
	Fields map[string]string `json:"fields"`
	// Cache is the seconds that a record stays in memory; default 60,
	// -1 for no cache. A miss stays for the same time.
	Cache int `json:"cache"`
	// Timeout is the longest time of one request in seconds; default 3.
	Timeout int `json:"timeout"`
}

// LDAPConfig is the directory of an "ldap" source.
type LDAPConfig struct {
	URL          string `json:"url"`           // ldap://host or ldaps://host
	StartTLS     bool   `json:"starttls"`      // start TLS on ldap://
	BindDN       string `json:"bind_dn"`       // the service account; empty for anonymous
	BindPassword string `json:"bind_password"` // its password
	BaseDN       string `json:"base_dn"`       // where the search starts
	// Filter selects the record; {key} is the key, escaped. For
	// example "(|(telephoneNumber={key})(mobile={key}))".
	Filter string `json:"filter"`
}

// Validate checks the configuration and sets the defaults.
func (c *Config) Validate() error {
	for name, s := range c.Sources {
		if name == "" || strings.ContainsAny(name, " \t/") {
			return fmt.Errorf("lookups: source name %q cannot be empty or have spaces or /", name)
		}
		if err := s.validate(); err != nil {
			return fmt.Errorf("lookups: source %q: %w", name, err)
		}
		c.Sources[name] = s
	}
	if c.Caller != nil {
		if _, ok := c.Sources[c.Caller.Source]; !ok {
			return fmt.Errorf("lookups: caller: no source %q", c.Caller.Source)
		}
		if c.Caller.Field == "" {
			c.Caller.Field = "name"
		}
	}
	if e := c.Events; e != nil {
		if e.Dir == "" {
			e.Dir = "scripts"
		}
		for _, f := range []string{e.Start, e.End} {
			if f != "" && !strings.HasSuffix(f, ".star") && !strings.HasSuffix(f, ".lua") {
				return fmt.Errorf("lookups: events: %q is not a .star or a .lua file", f)
			}
		}
	}
	return nil
}

// validate checks one source and sets its defaults.
func (s *SourceConfig) validate() error {
	if s.Cache == 0 {
		s.Cache = 60
	}
	if s.Timeout <= 0 {
		s.Timeout = 3
	}
	switch s.Type {
	case "sql":
		if s.Database == "" || s.Query == "" || !strings.Contains(s.Query, "?") {
			return errors.New(`"sql" needs "database", "dsn" and a "query" with ? for the key`)
		}
	case "http":
		if !isHTTP(s.URL) || (s.StoreURL != "" && !isHTTP(s.StoreURL)) {
			return errors.New(`"http" needs a "url" (and a "store_url") with http:// or https://`)
		}
	case "ldap":
		if s.LDAP == nil || s.LDAP.URL == "" || !strings.Contains(s.LDAP.Filter, "{key}") {
			return errors.New(`"ldap" needs "ldap" with "url" and a "filter" with {key}`)
		}
	default:
		return fmt.Errorf("type %q is not sql, http or ldap", s.Type)
	}
	return nil
}

// isHTTP tells if a URL starts with http:// or https://.
func isHTTP(u string) bool {
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}

// source is a source of one type. The cache and the field map are the
// same for all types, in Set.
type source interface {
	// get reads the record of a key; nil for none.
	get(ctx context.Context, key string) (Record, error)
	// put writes a record; ErrNoStore if the source cannot.
	put(ctx context.Context, r Record) error
	// close frees the connections.
	close() error
}

// entry is a cached result: a record, or nil for a miss.
type entry struct {
	rec Record
	end time.Time
}

// maxCache is the most cached keys of one source. A full cache is
// cleared.
const maxCache = 10000

// named is a source with its configuration and cache.
type named struct {
	cfg   SourceConfig
	src   source
	mu    sync.Mutex
	cache map[string]entry
}

// Set is the named sources.
type Set struct {
	cfg     Config
	sources map[string]*named
	log     *slog.Logger
	now     func() time.Time
}

// New opens the sources of a configuration that passed Validate.
//
//   - ctx: the time to open the databases.
//   - cfg: the configuration.
//   - log: the log.
func New(ctx context.Context, cfg Config, log *slog.Logger) (*Set, error) {
	s := &Set{cfg: cfg, sources: map[string]*named{}, log: log, now: time.Now}
	for _, name := range slices.Sorted(maps.Keys(cfg.Sources)) {
		c := cfg.Sources[name]
		var src source
		var err error
		switch c.Type {
		case "sql":
			src, err = openSQL(ctx, c)
		case "http":
			src = newHTTP(c)
		case "ldap":
			src = newLDAP(c)
		}
		if err != nil {
			return nil, errors.Join(fmt.Errorf("lookups: source %q: %w", name, err), s.Close())
		}
		s.sources[name] = &named{cfg: c, src: src, cache: map[string]entry{}}
	}
	return s, nil
}

// Close closes all the sources.
func (s *Set) Close() error {
	var errs []error
	for _, n := range s.sources {
		errs = append(errs, n.src.close())
	}
	return errors.Join(errs...)
}

// Names returns the names of the sources, sorted.
func (s *Set) Names() []string { return slices.Sorted(maps.Keys(s.sources)) }

// Lookup returns the record of a key in a source, or nil if the source
// has no record. A copy of the record comes from the cache while it is
// fresh.
//
//   - ctx: the life of the request; the source timeout also applies.
//   - source: the name of the source.
//   - key: the key, for example a phone number or an account.
func (s *Set) Lookup(ctx context.Context, source, key string) (Record, error) {
	n, ok := s.sources[source]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoSource, source)
	}
	now := s.now()
	if n.cfg.Cache > 0 {
		n.mu.Lock()
		e, ok := n.cache[key]
		n.mu.Unlock()
		if ok && now.Before(e.end) {
			return maps.Clone(e.rec), nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(n.cfg.Timeout)*time.Second)
	defer cancel()
	rec, err := n.src.get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("lookup %s: %w", source, err)
	}
	rec = mapFields(rec, n.cfg.Fields)
	if n.cfg.Cache > 0 {
		n.mu.Lock()
		if len(n.cache) >= maxCache {
			clear(n.cache)
		}
		n.cache[key] = entry{rec: rec, end: now.Add(time.Duration(n.cfg.Cache) * time.Second)}
		n.mu.Unlock()
	}
	return maps.Clone(rec), nil
}

// Store writes a record to a source. It clears the cache of the source,
// so that the next lookup reads the new data.
//
//   - source: the name of the source.
//   - rec: the record.
func (s *Set) Store(ctx context.Context, source string, rec Record) error {
	n, ok := s.sources[source]
	if !ok {
		return fmt.Errorf("%w: %q", ErrNoSource, source)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(n.cfg.Timeout)*time.Second)
	defer cancel()
	if err := n.src.put(ctx, rec); err != nil {
		return fmt.Errorf("store %s: %w", source, err)
	}
	n.mu.Lock()
	clear(n.cache)
	n.mu.Unlock()
	return nil
}

// CallerName returns the caller name of a number from the caller source
// (core.CallerLookup). An error is in the log; the call goes on.
func (s *Set) CallerName(ctx context.Context, number string) (string, bool) {
	c := s.cfg.Caller
	if c == nil {
		return "", false
	}
	rec, err := s.Lookup(ctx, c.Source, number)
	if err != nil {
		s.log.Warn("lookups: caller name", "number", number, "err", err)
		return "", false
	}
	name := rec[c.Field]
	return name, name != ""
}

// mapFields returns the fields of a raw record with the names of the
// field map: each name takes the value of its column or path. An empty
// map keeps the raw record. A nil record stays nil.
func mapFields(raw Record, fields map[string]string) Record {
	if raw == nil || len(fields) == 0 {
		return raw
	}
	out := make(Record, len(fields))
	for name, from := range fields {
		if v, ok := raw[from]; ok {
			out[name] = v
		}
	}
	return out
}
