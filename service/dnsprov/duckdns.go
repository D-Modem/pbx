package dnsprov

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/D-Modem/pbx/internal/typed"
)

// DuckDNS is the configuration of DuckDNS. It sets the addresses and
// the TXT record of names below duckdns.org.
type DuckDNS struct {
	Token string `json:"token"`
	// URL is the update address; default "https://www.duckdns.org/update".
	URL string `json:"url"`
}

func init() {
	Register("duckdns", func(raw json.RawMessage) (Provider, error) {
		var c DuckDNS
		if err := typed.Decode(raw, &c); err != nil {
			return nil, err
		}
		if c.Token == "" {
			return nil, errors.New("token is necessary")
		}
		c.URL = cmp.Or(c.URL, "https://www.duckdns.org/update")
		return &duckDNS{cfg: c}, nil
	})
}

// duckDNS sends updates to DuckDNS.
type duckDNS struct {
	cfg DuckDNS
}

// duckDomain returns the subdomain of a name below duckdns.org: "pbx"
// for "pbx.duckdns.org" and for "_acme-challenge.pbx.duckdns.org".
func duckDomain(name string) (string, error) {
	n := strings.TrimSuffix(fqdn(name), ".duckdns.org")
	if n == fqdn(name) || n == "" {
		return "", fmt.Errorf("%w: %s is not below duckdns.org", ErrPermanent, name)
	}
	parts := strings.Split(n, ".")
	return parts[len(parts)-1], nil
}

// update sends one update request.
func (d *duckDNS) update(ctx context.Context, name string, q url.Values) error {
	dom, err := duckDomain(name)
	if err != nil {
		return err
	}
	q.Set("domains", dom)
	q.Set("token", d.cfg.Token)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.cfg.URL+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	body, err := doText(req)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(strings.TrimSpace(body), "OK") {
		return fmt.Errorf("duckdns: %s", strings.TrimSpace(body)) // "KO": a bad token or domain
	}
	return nil
}

// UpdateAddress sets the addresses.
func (d *duckDNS) UpdateAddress(ctx context.Context, name string, v4, v6 netip.Addr) error {
	q := url.Values{}
	if v4.IsValid() {
		q.Set("ip", v4.String())
	}
	if v6.IsValid() {
		q.Set("ipv6", v6.String())
	}
	return d.update(ctx, name, q)
}

// SetRecords sets the TXT record. DuckDNS has one TXT record for each
// subdomain, so only the first value is kept.
func (d *duckDNS) SetRecords(ctx context.Context, name, rtype string, values []string, _ int) error {
	if rtype != "TXT" || len(values) == 0 {
		return ErrNotSupported
	}
	return d.update(ctx, name, url.Values{"txt": {values[0]}})
}

// DeleteRecords clears the TXT record.
func (d *duckDNS) DeleteRecords(ctx context.Context, name, rtype string) error {
	if rtype != "TXT" {
		return ErrNotSupported
	}
	return d.update(ctx, name, url.Values{"txt": {""}, "clear": {"true"}})
}
