package crm

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

// PipedriveConfig is the "pipedrive" object: the personal API token of
// a Pipedrive user.
type PipedriveConfig struct {
	Token string `json:"token"`
	// URL is the address of the API; default "https://api.pipedrive.com".
	URL string `json:"url"`
	// Company is the company domain of the account, for example "acme"
	// for acme.pipedrive.com, for the screen pop; empty: no person
	// pages.
	Company string `json:"company"`
}

// pipedrive is the Pipedrive connector.
type pipedrive struct {
	cfg PipedriveConfig
}

// newPipedrive checks the configuration and makes the connector.
func newPipedrive(cfg PipedriveConfig) (Connector, error) {
	if cfg.Token == "" {
		return nil, errors.New("crm: pipedrive needs a token")
	}
	var err error
	if cfg.URL, err = checkURL("pipedrive url", cmp.Or(cfg.URL, "https://api.pipedrive.com")); err != nil {
		return nil, err
	}
	return &pipedrive{cfg: cfg}, nil
}

// Name returns "pipedrive".
func (p *pipedrive) Name() string { return "pipedrive" }

// addr returns the address of an API path with the token and the
// query q.
func (p *pipedrive) addr(path string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("api_token", p.cfg.Token)
	return p.cfg.URL + "/api/v1" + path + "?" + q.Encode()
}

// Lookup searches the persons by phone.
func (p *pipedrive) Lookup(ctx context.Context, number string) (*Contact, error) {
	var ans struct {
		Data struct {
			Items []struct {
				Item struct {
					ID           int      `json:"id"`
					Name         string   `json:"name"`
					Phones       []string `json:"phones"`
					Organization *struct {
						Name string `json:"name"`
					} `json:"organization"`
				} `json:"item"`
			} `json:"items"`
		} `json:"data"`
	}
	q := url.Values{"term": {Key(number)}, "fields": {"phone"}, "limit": {"10"}}
	if err := doJSON(ctx, http.MethodGet, p.addr("/persons/search", q), "", nil, &ans); err != nil {
		return nil, err
	}
	for _, it := range ans.Data.Items {
		d := it.Item
		if !samePhone(number, d.Phones...) {
			continue
		}
		c := &Contact{ID: strconv.Itoa(d.ID), Name: d.Name, Kind: "person"}
		if d.Organization != nil {
			c.Company = d.Organization.Name
		}
		return c, nil
	}
	return nil, nil
}

// pipedriveOutcome is the outcome of a call log for each disposition.
var pipedriveOutcome = map[string]string{"answered": "connected", "busy": "busy", "no-answer": "no_answer", "failed": "no_answer"}

// LogCall makes a call log, linked to the person.
func (p *pipedrive) LogCall(ctx context.Context, c Call, ct *Contact) error {
	from, to := c.User, c.Number
	if c.Inbound {
		from, to = c.Number, c.User
	}
	const layout = "2006-01-02 15:04:05"
	rec := map[string]any{
		"subject":           subject(c),
		"note":              description(c),
		"outcome":           cmp.Or(pipedriveOutcome[c.Result], "connected"),
		"from_phone_number": from,
		"to_phone_number":   cmp.Or(to, "unknown"),
		"start_time":        c.Started.UTC().Format(layout),
		"end_time":          c.Started.Add(c.Talk).UTC().Format(layout),
		"duration":          strconv.Itoa(int(c.Talk.Seconds())),
	}
	if ct != nil {
		if id, err := strconv.Atoi(ct.ID); err == nil {
			rec["person_id"] = id
		}
	}
	return doJSON(ctx, http.MethodPost, p.addr("/callLogs", nil), "", rec, nil)
}

// ContactURL returns the page of a person (Linker).
func (p *pipedrive) ContactURL(c *Contact) string {
	if p.cfg.Company == "" {
		return ""
	}
	return "https://" + url.PathEscape(p.cfg.Company) + ".pipedrive.com/person/" + url.PathEscape(c.ID)
}
