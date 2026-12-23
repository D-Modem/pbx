package screen

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
)

// CNAMConfig is a caller name service over HTTP.
type CNAMConfig struct {
	// URL is the address of the lookup. "{number}" becomes the number
	// in E.164 form, for example
	// "https://cnam.example.com/v1/{number}?key=secret". The answer is
	// the name as plain text, or JSON with a "name" field.
	URL string `json:"url"`
	// Timeout is the longest time of a lookup in milliseconds; default
	// 1500. The caller waits for it.
	Timeout int `json:"timeout,omitempty"`
	// Cache is how long a name stays in the cache, in hours; default
	// 24.
	Cache int `json:"cache,omitempty"`
}

// maxCache is the most names in the cache. When it is full, the cache
// starts again empty.
const maxCache = 10000

// cnam looks up caller names and keeps them in a cache.
type cnam struct {
	cfg     CNAMConfig
	client  *http.Client
	timeout time.Duration
	ttl     time.Duration

	mu    sync.Mutex
	cache map[string]cached
}

// cached is one name in the cache; "" is a number with no name.
type cached struct {
	name    string
	expires time.Time
}

// newCNAM checks the configuration of a CNAM service.
func newCNAM(cfg CNAMConfig) (*cnam, error) {
	u, err := url.Parse(strings.ReplaceAll(cfg.URL, "{number}", "x"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.Contains(cfg.URL, "{number}") {
		return nil, fmt.Errorf("screen: cnam url %q is not an http or https address with {number}", cfg.URL)
	}
	c := &cnam{cfg: cfg, cache: map[string]cached{},
		timeout: time.Duration(cfg.Timeout) * time.Millisecond, ttl: time.Duration(cfg.Cache) * time.Hour}
	if c.timeout <= 0 {
		c.timeout = 1500 * time.Millisecond
	}
	if c.ttl <= 0 {
		c.ttl = 24 * time.Hour
	}
	c.client = &http.Client{Timeout: c.timeout}
	return c, nil
}

// lookup returns the name of a number, from the cache or the service.
// A failure gives "" and is not cached, so that the next call tries
// again.
func (c *cnam) lookup(ctx context.Context, num string, log *slog.Logger) string {
	now := time.Now()
	c.mu.Lock()
	e, ok := c.cache[num]
	c.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.name
	}
	name, err := c.fetch(ctx, num)
	if err != nil {
		log.Warn("screen: CNAM lookup", "err", err)
		return ""
	}
	c.mu.Lock()
	if len(c.cache) >= maxCache {
		c.cache = map[string]cached{}
	}
	c.cache[num] = cached{name, now.Add(c.ttl)}
	c.mu.Unlock()
	return name
}

// fetch asks the service for a name.
func (c *cnam) fetch(ctx context.Context, num string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	addr := strings.ReplaceAll(c.cfg.URL, "{number}", url.PathEscape(num))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return "", err
	}
	res, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s", strings.ReplaceAll(err.Error(), addr, "the cnam url")) // the url can have a key
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	switch {
	case err != nil:
		return "", err
	case res.StatusCode == http.StatusNotFound:
		return "", nil // no name for this number
	case res.StatusCode/100 != 2:
		return "", fmt.Errorf("the service answered %s", res.Status)
	}
	text := strings.TrimSpace(string(body))
	var js struct {
		Name string `json:"name"`
	}
	if strings.HasPrefix(text, "{") && json.Unmarshal(body, &js) == nil {
		text = js.Name
	}
	return clean(text), nil
}

// clean keeps a name short and printable: at most 32 characters, with
// no control characters, quotes or angle brackets (they would break a
// SIP display name).
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("\"<>\\", r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(strings.TrimSpace(s)); len(r) > 32 {
		s = string(r[:32])
	}
	return strings.TrimSpace(s)
}
