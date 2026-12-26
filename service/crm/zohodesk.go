package crm

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ZohoDeskConfig is the "zoho_desk" object: a self client of the Zoho
// API console with a refresh token for the scopes Desk.search.READ,
// Desk.contacts.READ and Desk.activities.calls.CREATE.
type ZohoDeskConfig struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	// OrgID is the ID of the help desk organization.
	OrgID string `json:"org_id"`
	// DepartmentID is the department of the calls that D-PBX writes.
	// Empty: D-PBX does not write calls.
	DepartmentID string `json:"department_id"`
	// Accounts is the accounts server of the data center; default
	// "https://accounts.zoho.com".
	Accounts string `json:"accounts"`
	// URL is the help desk server of the data center; default
	// "https://desk.zoho.com".
	URL string `json:"url"`
}

// zohoDesk is the Zoho Desk connector.
type zohoDesk struct {
	cfg   ZohoDeskConfig
	token *tokenSource
}

// newZohoDesk checks the configuration and makes the connector.
func newZohoDesk(cfg ZohoDeskConfig) (Connector, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.RefreshToken == "" || cfg.OrgID == "" {
		return nil, errors.New("crm: zoho_desk needs client_id, client_secret, refresh_token and org_id")
	}
	var err error
	if cfg.Accounts, err = checkURL("zoho_desk accounts", cmp.Or(cfg.Accounts, "https://accounts.zoho.com")); err != nil {
		return nil, err
	}
	if cfg.URL, err = checkURL("zoho_desk url", cmp.Or(cfg.URL, "https://desk.zoho.com")); err != nil {
		return nil, err
	}
	return &zohoDesk{cfg: cfg, token: zohoTokens(cfg.Accounts, cfg.ClientID, cfg.ClientSecret, cfg.RefreshToken)}, nil
}

// Name returns "zoho_desk".
func (z *zohoDesk) Name() string { return "zoho_desk" }

// do sends a request to the API with the token and the organization.
func (z *zohoDesk) do(ctx context.Context, method, path string, in, out any) error {
	return withToken(ctx, z.token, func(tok string, _ map[string]any) error {
		h := http.Header{"Authorization": {"Zoho-oauthtoken " + tok}, "Orgid": {z.cfg.OrgID}}
		return doJSONHeaders(ctx, method, z.cfg.URL+"/api/v1"+path, h, in, out)
	})
}

// Lookup searches the contacts for the last 7 digits of the number,
// then keeps a contact with the number in a phone field.
func (z *zohoDesk) Lookup(ctx context.Context, number string) (*Contact, error) {
	var ans struct {
		Data []struct {
			ID        string `json:"id"`
			FirstName string `json:"firstName"`
			LastName  string `json:"lastName"`
			Phone     string `json:"phone"`
			Mobile    string `json:"mobile"`
			Account   *struct {
				Name string `json:"accountName"`
			} `json:"account"`
		} `json:"data"`
	}
	q := url.Values{"module": {"contacts"}, "searchStr": {tail(number, 7)}, "limit": {"20"}}
	if err := z.do(ctx, http.MethodGet, "/search?"+q.Encode(), nil, &ans); err != nil {
		return nil, err
	}
	for _, d := range ans.Data {
		if !samePhone(number, d.Phone, d.Mobile) {
			continue
		}
		c := &Contact{ID: d.ID, Name: strings.TrimSpace(d.FirstName + " " + d.LastName), Kind: "contact"}
		if d.Account != nil {
			c.Company = d.Account.Name
		}
		return c, nil
	}
	return nil, nil
}

// LogCall makes a call activity of the contact. A call with no contact
// or with no department_id is not written.
func (z *zohoDesk) LogCall(ctx context.Context, c Call, ct *Contact) error {
	if ct == nil || z.cfg.DepartmentID == "" {
		return nil
	}
	dir := "outbound"
	if c.Inbound {
		dir = "inbound"
	}
	rec := map[string]any{
		"subject":      subject(c),
		"description":  description(c),
		"departmentId": z.cfg.DepartmentID,
		"contactId":    ct.ID,
		"direction":    dir,
		"startTime":    c.Started.UTC().Format("2006-01-02T15:04:05.000Z"),
		"duration":     strconv.Itoa(int(c.Talk.Seconds())),
		"status":       "Completed",
	}
	return z.do(ctx, http.MethodPost, "/calls", rec, nil)
}
