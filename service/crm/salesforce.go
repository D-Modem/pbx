package crm

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// SalesforceConfig is the "salesforce" object: an external client app
// (or a connected app) with the client credentials flow and a "run as"
// user.
type SalesforceConfig struct {
	// URL is the My Domain address of the org, for example
	// "https://acme.my.salesforce.com".
	URL          string `json:"url"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	// Version is the version of the REST API; default "v62.0".
	Version string `json:"version"`
}

// salesforce is the Salesforce connector.
type salesforce struct {
	cfg   SalesforceConfig
	token *tokenSource
}

func newSalesforce(cfg SalesforceConfig) (Connector, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("crm: salesforce needs client_id and client_secret")
	}
	var err error
	if cfg.URL, err = checkURL("salesforce url", cfg.URL); err != nil {
		return nil, err
	}
	cfg.Version = cmp.Or(cfg.Version, "v62.0")
	return &salesforce{cfg: cfg, token: clientCredentials(cfg.URL+"/services/oauth2/token", cfg.ClientID, cfg.ClientSecret, nil)}, nil
}

func (s *salesforce) Name() string { return "salesforce" }

// api returns the address of a path of the REST API, on the instance
// of the token.
func (s *salesforce) api(extra map[string]any, path string) string {
	base := s.cfg.URL
	if v, ok := extra["instance_url"].(string); ok && strings.HasPrefix(v, "https://") {
		base = strings.TrimRight(v, "/")
	}
	return base + "/services/data/" + s.cfg.Version + path
}

// Lookup finds a contact, then an account, with SOSL in the phone
// fields. SOSL finds the number in all the formats of a phone field.
func (s *salesforce) Lookup(ctx context.Context, number string) (*Contact, error) {
	key := Key(number)
	q := "FIND {" + key + "} IN PHONE FIELDS RETURNING Contact(Id, Name, Account.Name LIMIT 1), Account(Id, Name LIMIT 1)"
	var ans struct {
		SearchRecords []struct {
			Attributes struct {
				Type string `json:"type"`
			} `json:"attributes"`
			ID      string `json:"Id"`
			Name    string `json:"Name"`
			Account *struct {
				Name string `json:"Name"`
			} `json:"Account"`
		} `json:"searchRecords"`
	}
	err := withToken(ctx, s.token, func(tok string, extra map[string]any) error {
		return doJSON(ctx, http.MethodGet, s.api(extra, "/search/?q="+url.QueryEscape(q)), tok, nil, &ans)
	})
	if err != nil {
		return nil, err
	}
	var found *Contact
	for _, r := range ans.SearchRecords {
		c := &Contact{ID: r.ID, Name: r.Name, Kind: r.Attributes.Type}
		if r.Account != nil {
			c.Company = r.Account.Name
		}
		if r.Attributes.Type == "Contact" {
			return c, nil // a person is better than a company
		}
		if found == nil {
			found = &Contact{ID: r.ID, Company: r.Name, Kind: r.Attributes.Type}
		}
	}
	return found, nil
}

// LogCall makes a completed task of the type call, linked to the
// contact (WhoId) or the account (WhatId).
func (s *salesforce) LogCall(ctx context.Context, c Call, ct *Contact) error {
	typ := "Outbound"
	if c.Inbound {
		typ = "Inbound"
	}
	task := map[string]any{
		"Subject":               subject(c),
		"Description":           description(c),
		"TaskSubtype":           "Call",
		"CallType":              typ,
		"CallDurationInSeconds": int(c.Talk.Seconds()),
		"CallDisposition":       c.Result,
		"CallObject":            c.ID,
		"Status":                "Completed",
		"ActivityDate":          c.Started.Format("2006-01-02"),
	}
	return s.addTask(ctx, task, ct)
}

// AddNote makes a completed task with the notes, linked to the contact
// or the account.
func (s *salesforce) AddNote(ctx context.Context, n Note, ct *Contact) error {
	task := map[string]any{
		"Subject":      n.Title(),
		"Description":  n.Text(),
		"CallObject":   n.Call.ID,
		"Status":       "Completed",
		"ActivityDate": n.Call.Started.Format("2006-01-02"),
	}
	return s.addTask(ctx, task, ct)
}

// addTask makes a task, linked to the contact (WhoId) or the account
// (WhatId).
//
//   - ct: the contact; nil for no link.
func (s *salesforce) addTask(ctx context.Context, task map[string]any, ct *Contact) error {
	switch {
	case ct != nil && ct.Kind == "Contact":
		task["WhoId"] = ct.ID
	case ct != nil:
		task["WhatId"] = ct.ID
	}
	return withToken(ctx, s.token, func(tok string, extra map[string]any) error {
		return doJSON(ctx, http.MethodPost, s.api(extra, "/sobjects/Task/"), tok, task, nil)
	})
}

// ContactURL returns the Lightning page of a contact or an account
// (Linker).
func (s *salesforce) ContactURL(c *Contact) string {
	return s.cfg.URL + "/lightning/r/" + url.PathEscape(c.Kind) + "/" + url.PathEscape(c.ID) + "/view"
}
