package dnsprov

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
)

// DynDNS is the configuration of a service that uses the DynDNS2
// update protocol. The types "noip", "dynu" and "dyndns" set URL.
type DynDNS struct {
	// URL is the update address, for example
	// "https://dynupdate.no-ip.com/nic/update". The type "dyndns2"
	// needs it.
	URL      string `json:"url"`
	User     string `json:"user"`
	Password string `json:"password"`
}

// dynDNSURLs are the update addresses of the known services.
var dynDNSURLs = map[string]string{
	"dyndns2": "",
	"dyndns":  "https://members.dyndns.org/nic/update",
	"noip":    "https://dynupdate.no-ip.com/nic/update",
	"dynu":    "https://api.dynu.com/nic/update",
}

func init() {
	for name, u := range dynDNSURLs {
		Register(name, func(raw json.RawMessage) (Provider, error) {
			var c DynDNS
			if err := typed.Decode(raw, &c); err != nil {
				return nil, err
			}
			c.URL = cmp.Or(c.URL, u)
			if c.URL == "" || c.User == "" {
				return nil, errors.New("url and user are necessary")
			}
			return &dynDNS{cfg: c}, nil
		})
	}
}

// httpClient is the client of the HTTP providers. Tests replace it.
var httpClient = &http.Client{Timeout: 30 * time.Second}

// userAgent is the User-Agent of the requests. The DynDNS2 services
// refuse requests with no User-Agent.
const userAgent = "D-Modem - D-PBX - 1.0"

// dynDNS updates a name with the DynDNS2 protocol.
type dynDNS struct {
	cfg DynDNS
}

// dynDNSPermanent are the answers that a new try cannot repair.
var dynDNSPermanent = []string{"badauth", "!donator", "notfqdn", "nohost", "numhost", "abuse", "badagent", "badsys"}

// UpdateAddress sends one update with the addresses. It sends the IPv6
// address in "myipv6"; the services that do not know it ignore it.
func (d *dynDNS) UpdateAddress(ctx context.Context, name string, v4, v6 netip.Addr) error {
	q := url.Values{"hostname": {fqdn(name)}}
	if v4.IsValid() {
		q.Set("myip", v4.String())
	}
	if v6.IsValid() {
		q.Set("myipv6", v6.String())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.cfg.URL+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(d.cfg.User, d.cfg.Password)
	req.Header.Set("User-Agent", userAgent)
	body, err := doText(req)
	if err != nil {
		return err
	}
	// One line for each host name: "good 192.0.2.1" or "nochg 192.0.2.1".
	code, _, _ := strings.Cut(strings.TrimSpace(body), " ")
	switch {
	case code == "good" || code == "nochg":
		return nil
	case containsFold(dynDNSPermanent, code):
		return fmt.Errorf("%w: %s", ErrPermanent, code)
	default:
		return fmt.Errorf("dyndns: %s", strings.TrimSpace(body))
	}
}

// doText sends a request and returns the body of a 2xx answer. A 401 or
// 403 answer is a permanent error.
func doText(req *http.Request) (string, error) {
	res, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return "", fmt.Errorf("%w: %s %s", ErrPermanent, res.Status, strings.TrimSpace(string(b)))
	case res.StatusCode/100 != 2:
		return "", fmt.Errorf("%s: %s %s", req.URL.Host, res.Status, strings.TrimSpace(string(b)))
	}
	return string(b), nil
}

// containsFold tells if list has s, with no difference of case.
func containsFold(list []string, s string) bool {
	for _, l := range list {
		if strings.EqualFold(l, s) {
			return true
		}
	}
	return false
}
