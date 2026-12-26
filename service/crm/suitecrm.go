package crm

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// SuiteCRMConfig is the "suitecrm" object: an OAuth2 client of the V8
// API of SuiteCRM (Admin, OAuth2 Clients and Tokens) with the client
// credentials grant.
type SuiteCRMConfig struct {
	// URL is the address of the API, for example
	// "https://crm.acme.com/legacy" for SuiteCRM 8 or
	// "https://crm.acme.com" for SuiteCRM 7.
	URL          string `json:"url"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// suiteCRM is the SuiteCRM connector.
type suiteCRM struct {
	cfg   SuiteCRMConfig
	token *tokenSource
}

// suitePhones are the phone fields of a contact that the connector
// searches.
var suitePhones = []string{"phone_work", "phone_mobile", "phone_home"}

// newSuiteCRM checks the configuration and makes the connector.
func newSuiteCRM(cfg SuiteCRMConfig) (Connector, error) {
	if cfg.URL == "" || cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("crm: suitecrm needs url, client_id and client_secret")
	}
	var err error
	if cfg.URL, err = checkURL("suitecrm url", cfg.URL); err != nil {
		return nil, err
	}
	return &suiteCRM{cfg: cfg, token: clientCredentials(cfg.URL+"/Api/access_token", cfg.ClientID, cfg.ClientSecret, nil)}, nil
}

// Name returns "suitecrm".
func (s *suiteCRM) Name() string { return "suitecrm" }

// do sends a request to the V8 API, in the JSON:API format.
func (s *suiteCRM) do(ctx context.Context, method, path string, in, out any) error {
	return withToken(ctx, s.token, func(tok string, _ map[string]any) error {
		h := http.Header{"Authorization": {"Bearer " + tok}, "Content-Type": {"application/vnd.api+json"}}
		return doJSONHeaders(ctx, method, s.cfg.URL+"/Api/V8"+path, h, in, out)
	})
}

// Lookup searches each phone field for the last 4 digits (one request
// for each field: the API cannot join "like" filters), then keeps a
// contact with the number.
func (s *suiteCRM) Lookup(ctx context.Context, number string) (*Contact, error) {
	for _, field := range suitePhones {
		q := url.Values{
			"filter[" + field + "][like]": {"%" + tail(number, 4)},
			"fields[Contacts]":            {"first_name,last_name,account_name," + strings.Join(suitePhones, ",")},
			"page[size]":                  {"20"},
		}
		var ans struct {
			Data []struct {
				ID    string            `json:"id"`
				Attrs map[string]string `json:"attributes"`
			} `json:"data"`
		}
		if err := s.do(ctx, http.MethodGet, "/module/Contacts?"+q.Encode(), nil, &ans); err != nil {
			return nil, err
		}
		for _, d := range ans.Data {
			a := d.Attrs
			if !samePhone(number, a["phone_work"], a["phone_mobile"], a["phone_home"]) {
				continue
			}
			return &Contact{ID: d.ID, Name: strings.TrimSpace(a["first_name"] + " " + a["last_name"]),
				Company: a["account_name"], Kind: "Contacts"}, nil
		}
	}
	return nil, nil
}

// LogCall makes a held call, linked to the contact.
func (s *suiteCRM) LogCall(ctx context.Context, c Call, ct *Contact) error {
	dir := "Outbound"
	if c.Inbound {
		dir = "Inbound"
	}
	m := minutes(c)
	attrs := map[string]any{
		"name":             subject(c),
		"description":      description(c),
		"direction":        dir,
		"status":           "Held",
		"date_start":       c.Started.UTC().Format("2006-01-02 15:04:05"),
		"duration_hours":   m / 60,
		"duration_minutes": m % 60,
	}
	if ct != nil {
		attrs["parent_type"], attrs["parent_id"] = "Contacts", ct.ID
	}
	return s.do(ctx, http.MethodPost, "/module", map[string]any{"data": map[string]any{"type": "Calls", "attributes": attrs}}, nil)
}

// ContactURL returns the page of a contact (Linker): the page of
// SuiteCRM 8 for an API under /legacy, else the page of SuiteCRM 7.
func (s *suiteCRM) ContactURL(c *Contact) string {
	if base, ok := strings.CutSuffix(s.cfg.URL, "/legacy"); ok {
		return base + "/#/contacts/record/" + url.PathEscape(c.ID)
	}
	return s.cfg.URL + "/index.php?module=Contacts&action=DetailView&record=" + url.QueryEscape(c.ID)
}
