package crm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// DynamicsConfig is the "dynamics365" object: an app registration of
// Microsoft Entra ID that is an application user of the Dynamics 365
// (Dataverse) environment, with read access to contacts and create
// access to phone calls.
type DynamicsConfig struct {
	Tenant       string `json:"tenant"` // the directory (tenant) ID
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	// URL is the address of the environment, for example
	// "https://acme.crm.dynamics.com".
	URL string `json:"url"`
	// Version is the version of the Web API; default "v9.2".
	Version string `json:"version"`
	// Login is the login service; default
	// "https://login.microsoftonline.com".
	Login string `json:"login"`
}

// dynamics is the Dynamics 365 connector.
type dynamics struct {
	cfg   DynamicsConfig
	token *tokenSource
}

// newDynamics checks the configuration and makes the connector.
func newDynamics(cfg DynamicsConfig) (Connector, error) {
	if cfg.Tenant == "" || cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.URL == "" {
		return nil, errors.New("crm: dynamics365 needs tenant, client_id, client_secret and url")
	}
	var err error
	if cfg.URL, err = checkURL("dynamics365 url", cfg.URL); err != nil {
		return nil, err
	}
	if cfg.Login, err = checkURL("dynamics365 login", cmp.Or(cfg.Login, "https://login.microsoftonline.com")); err != nil {
		return nil, err
	}
	cfg.Version = cmp.Or(cfg.Version, "v9.2")
	return &dynamics{cfg: cfg, token: entraTokens(cfg.Login, cfg.Tenant, cfg.ClientID, cfg.ClientSecret, cfg.URL)}, nil
}

// Name returns "dynamics365".
func (d *dynamics) Name() string { return "dynamics365" }

// do sends a request to the Web API.
func (d *dynamics) do(ctx context.Context, method, path string, in, out any) error {
	return withToken(ctx, d.token, func(tok string, _ map[string]any) error {
		return doJSON(ctx, method, d.cfg.URL+"/api/data/"+d.cfg.Version+path, tok, in, out)
	})
}

// Lookup searches the phone fields of the contacts for the last 4
// digits, then keeps a contact with the number.
func (d *dynamics) Lookup(ctx context.Context, number string) (*Contact, error) {
	t := tail(number, 4)
	filter := fmt.Sprintf("contains(telephone1,'%[1]s') or contains(mobilephone,'%[1]s') or contains(telephone2,'%[1]s')", t)
	q := url.Values{
		"$select": {"contactid,fullname,telephone1,mobilephone,telephone2"},
		"$expand": {"parentcustomerid_account($select=name)"},
		"$filter": {filter},
		"$top":    {"50"},
	}
	var ans struct {
		Value []struct {
			ID      string `json:"contactid"`
			Name    string `json:"fullname"`
			Phone1  string `json:"telephone1"`
			Mobile  string `json:"mobilephone"`
			Phone2  string `json:"telephone2"`
			Account *struct {
				Name string `json:"name"`
			} `json:"parentcustomerid_account"`
		} `json:"value"`
	}
	if err := d.do(ctx, http.MethodGet, "/contacts?"+q.Encode(), nil, &ans); err != nil {
		return nil, err
	}
	for _, v := range ans.Value {
		if !samePhone(number, v.Phone1, v.Mobile, v.Phone2) {
			continue
		}
		c := &Contact{ID: v.ID, Name: v.Name, Kind: "contact"}
		if v.Account != nil {
			c.Company = v.Account.Name
		}
		return c, nil
	}
	return nil, nil
}

// LogCall makes a phone call activity, regarding the contact.
func (d *dynamics) LogCall(ctx context.Context, c Call, ct *Contact) error {
	rec := map[string]any{
		"subject":               subject(c),
		"description":           description(c),
		"directioncode":         !c.Inbound, // true is an outgoing call
		"phonenumber":           c.Number,
		"actualdurationminutes": minutes(c),
		"actualstart":           c.Started.UTC().Format("2006-01-02T15:04:05Z"),
		"actualend":             c.Started.Add(c.Talk).UTC().Format("2006-01-02T15:04:05Z"),
	}
	if ct != nil {
		rec["regardingobjectid_contact@odata.bind"] = "/contacts(" + ct.ID + ")"
	}
	return d.do(ctx, http.MethodPost, "/phonecalls", rec, nil)
}

// ContactURL returns the form of a contact (Linker).
func (d *dynamics) ContactURL(c *Contact) string {
	return d.cfg.URL + "/main.aspx?pagetype=entityrecord&etn=contact&id=" + url.QueryEscape(c.ID)
}
