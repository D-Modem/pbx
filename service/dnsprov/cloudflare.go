package dnsprov

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/miekg/dns"

	"github.com/D-Modem/pbx/internal/typed"
)

// Cloudflare is the configuration of the Cloudflare DNS API.
type Cloudflare struct {
	// Token is an API token with the permission Zone.DNS:Edit.
	Token string `json:"token"`
	// Zone is the zone name, for example "example.net"; default: the
	// zone of each name, from the API.
	Zone string `json:"zone"`
	// URL is the API address; default
	// "https://api.cloudflare.com/client/v4".
	URL string `json:"url"`
}

func init() {
	Register("cloudflare", func(raw json.RawMessage) (Provider, error) {
		var c Cloudflare
		if err := typed.Decode(raw, &c); err != nil {
			return nil, err
		}
		if c.Token == "" {
			return nil, errors.New("token is necessary")
		}
		c.URL = strings.TrimSuffix(cmp.Or(c.URL, "https://api.cloudflare.com/client/v4"), "/")
		return &cloudflare{cfg: c, zones: map[string]string{}}, nil
	})
}

// cloudflare changes records with the Cloudflare API.
type cloudflare struct {
	cfg   Cloudflare
	mu    sync.Mutex
	zones map[string]string // the zone ID of each zone name
}

// cfRecord is a DNS record of the API.
type cfRecord struct {
	ID      string         `json:"id,omitempty"`
	Type    string         `json:"type"`
	Name    string         `json:"name"`
	Content string         `json:"content,omitempty"`
	Data    map[string]any `json:"data,omitempty"` // SRV and NAPTR
	TTL     int            `json:"ttl"`
	Proxied *bool          `json:"proxied,omitempty"`
}

// call sends one request and decodes "result" of the answer into out.
//
//   - method, path: the request, with the path after the API address.
//   - in: the JSON body, or nil.
//   - out: a pointer for "result", or nil.
func (c *cloudflare) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.URL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	text, err := doText(req)
	if err != nil {
		return err
	}
	var res struct {
		Success bool            `json:"success"`
		Errors  []cfError       `json:"errors"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		return fmt.Errorf("cloudflare: %w", err)
	}
	if !res.Success {
		return fmt.Errorf("cloudflare: %v", res.Errors)
	}
	if out != nil {
		return json.Unmarshal(res.Result, out)
	}
	return nil
}

// cfError is an error of the API.
type cfError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e cfError) String() string { return fmt.Sprintf("%d %s", e.Code, e.Message) }

// zoneID returns the ID of the zone of a name. With no Zone setting, it
// asks for each parent of the name, from the longest, until the API
// knows one.
func (c *cloudflare) zoneID(ctx context.Context, name string) (string, error) {
	cands := []string{c.cfg.Zone}
	if c.cfg.Zone == "" {
		cands = nil
		labels := strings.Split(fqdn(name), ".")
		for i := 0; i < len(labels)-1; i++ {
			cands = append(cands, strings.Join(labels[i:], "."))
		}
	} else if !inZone(name, c.cfg.Zone) {
		return "", fmt.Errorf("%w: %s is not in the zone %s", ErrPermanent, name, c.cfg.Zone)
	}
	for _, z := range cands {
		z = fqdn(z)
		c.mu.Lock()
		id, ok := c.zones[z]
		c.mu.Unlock()
		if ok {
			return id, nil
		}
		var zones []struct {
			ID string `json:"id"`
		}
		if err := c.call(ctx, http.MethodGet, "/zones?"+url.Values{"name": {z}}.Encode(), nil, &zones); err != nil {
			return "", err
		}
		if len(zones) > 0 {
			c.mu.Lock()
			c.zones[z] = zones[0].ID
			c.mu.Unlock()
			return zones[0].ID, nil
		}
	}
	return "", fmt.Errorf("%w: cloudflare has no zone for %s", ErrPermanent, name)
}

// list returns the records of one name and type.
func (c *cloudflare) list(ctx context.Context, zone, name, rtype string) ([]cfRecord, error) {
	q := url.Values{"type": {rtype}, "name": {fqdn(name)}, "per_page": {"100"}}
	var recs []cfRecord
	err := c.call(ctx, http.MethodGet, "/zones/"+zone+"/dns_records?"+q.Encode(), nil, &recs)
	return recs, err
}

// SetRecords replaces the records of one name and type. It changes the
// old records in place, adds the records that are more, and removes the
// old records that are more, so that a name with one record always has
// an answer.
func (c *cloudflare) SetRecords(ctx context.Context, name, rtype string, values []string, ttl int) error {
	zone, err := c.zoneID(ctx, name)
	if err != nil {
		return err
	}
	old, err := c.list(ctx, zone, name, rtype)
	if err != nil {
		return err
	}
	for i, v := range values {
		rec, err := cfNew(name, rtype, v, ttl)
		if err != nil {
			return err
		}
		if i < len(old) {
			err = c.call(ctx, http.MethodPut, "/zones/"+zone+"/dns_records/"+old[i].ID, rec, nil)
		} else {
			err = c.call(ctx, http.MethodPost, "/zones/"+zone+"/dns_records", rec, nil)
		}
		if err != nil {
			return err
		}
	}
	for _, r := range old[min(len(values), len(old)):] {
		if err := c.call(ctx, http.MethodDelete, "/zones/"+zone+"/dns_records/"+r.ID, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// DeleteRecords removes the records of one name and type.
func (c *cloudflare) DeleteRecords(ctx context.Context, name, rtype string) error {
	return c.SetRecords(ctx, name, rtype, nil, 0)
}

// cfNew makes the API record of one value. SRV and NAPTR records have
// their fields in "data".
func cfNew(name, rtype, value string, ttl int) (cfRecord, error) {
	off := false
	rec := cfRecord{Type: rtype, Name: fqdn(name), TTL: max(ttl, 60)}
	if rtype == "A" || rtype == "AAAA" || rtype == "CNAME" {
		rec.Proxied = &off // DNS only: SIP and RTP cannot go through the proxy
	}
	rr, err := parseRR(name, rtype, value, ttl)
	if err != nil {
		return rec, err
	}
	switch r := rr.(type) {
	case *dns.SRV:
		rec.Data = map[string]any{"priority": r.Priority, "weight": r.Weight, "port": r.Port, "target": fqdn(r.Target)}
	case *dns.NAPTR:
		rec.Data = map[string]any{"order": r.Order, "preference": r.Preference, "flags": r.Flags,
			"service": r.Service, "regex": r.Regexp, "replacement": fqdn(r.Replacement)}
	case *dns.TXT:
		rec.Content = strings.Join(r.Txt, "")
	default:
		rec.Content = value
	}
	return rec, nil
}

// parseRR parses one record from its data, as in a zone file.
func parseRR(name, rtype, value string, ttl int) (dns.RR, error) {
	if rtype == "TXT" && !strings.HasPrefix(value, `"`) {
		value = strconvQuote(value)
	}
	rr, err := dns.NewRR(fmt.Sprintf("%s %d IN %s %s", dns.Fqdn(fqdn(name)), max(ttl, 1), rtype, value))
	if err != nil {
		return nil, fmt.Errorf("%w: %s %s %q: %v", ErrPermanent, name, rtype, value, err)
	}
	return rr, nil
}

// strconvQuote quotes a TXT value for a zone file.
func strconvQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
