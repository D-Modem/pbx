package crm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ZohoConfig is the "zoho" object: a self client of the Zoho API
// console, with a refresh token for the scopes ZohoCRM.modules.ALL.
type ZohoConfig struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	// Accounts is the address of the accounts server of the data
	// center; default "https://accounts.zoho.com". For example
	// "https://accounts.zoho.eu" in the EU.
	Accounts string `json:"accounts"`
	// URL is the address of the API of the data center; default
	// "https://www.zohoapis.com".
	URL string `json:"url"`
	// Version is the version of the API; default "v8".
	Version string `json:"version"`
}

// zoho is the Zoho CRM connector.
type zoho struct {
	cfg   ZohoConfig
	token *tokenSource
}

func newZoho(cfg ZohoConfig) (Connector, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.RefreshToken == "" {
		return nil, errors.New("crm: zoho needs client_id, client_secret and refresh_token")
	}
	var err error
	if cfg.Accounts, err = checkURL("zoho accounts", cmp.Or(cfg.Accounts, "https://accounts.zoho.com")); err != nil {
		return nil, err
	}
	if cfg.URL, err = checkURL("zoho url", cmp.Or(cfg.URL, "https://www.zohoapis.com")); err != nil {
		return nil, err
	}
	cfg.Version = cmp.Or(cfg.Version, "v8")
	return &zoho{cfg: cfg, token: zohoTokens(cfg.Accounts, cfg.ClientID, cfg.ClientSecret, cfg.RefreshToken)}, nil
}

func (z *zoho) Name() string { return "zoho" }

// do sends a request to the API. Zoho uses "Zoho-oauthtoken" in place
// of "Bearer".
func (z *zoho) do(ctx context.Context, method, path string, in, out any) error {
	return withToken(ctx, z.token, func(tok string, _ map[string]any) error {
		return doJSONAuth(ctx, method, z.cfg.URL+"/crm/"+z.cfg.Version+path, "Zoho-oauthtoken "+tok, in, out)
	})
}

// Lookup searches the contacts by phone.
func (z *zoho) Lookup(ctx context.Context, number string) (*Contact, error) {
	var ans struct {
		Data []struct {
			ID          string `json:"id"`
			FullName    string `json:"Full_Name"`
			AccountName *struct {
				Name string `json:"name"`
			} `json:"Account_Name"`
		} `json:"data"`
	}
	q := url.Values{"phone": {Key(number)}, "fields": {"Full_Name,Account_Name"}}
	if err := z.do(ctx, http.MethodGet, "/Contacts/search?"+q.Encode(), nil, &ans); err != nil {
		return nil, err
	}
	if len(ans.Data) == 0 {
		return nil, nil // Zoho answers 204 with no body for no match
	}
	d := ans.Data[0]
	c := &Contact{ID: d.ID, Name: d.FullName, Kind: "Contacts"}
	if d.AccountName != nil {
		c.Company = d.AccountName.Name
	}
	return c, nil
}

// LogCall makes a record in the module Calls, linked to the contact.
func (z *zoho) LogCall(ctx context.Context, c Call, ct *Contact) error {
	typ := "Outbound"
	if c.Inbound {
		typ = "Inbound"
	}
	secs := int(c.Talk.Seconds())
	rec := map[string]any{
		"Subject":         subject(c),
		"Description":     description(c),
		"Call_Type":       typ,
		"Call_Start_Time": c.Started.Format("2006-01-02T15:04:05-07:00"),
		"Call_Duration":   fmt.Sprintf("%02d:%02d", secs/60, secs%60),
	}
	if ct != nil {
		rec["Who_Id"] = map[string]string{"id": ct.ID}
		rec["$se_module"] = "Contacts"
	}
	return z.insert(ctx, "/Calls", rec)
}

// AddNote makes a note of the contact.
func (z *zoho) AddNote(ctx context.Context, n Note, ct *Contact) error {
	rec := map[string]any{
		"Note_Title":   n.Title(),
		"Note_Content": n.Text(),
		"Parent_Id":    map[string]any{"module": map[string]string{"api_name": cmp.Or(ct.Kind, "Contacts")}, "id": ct.ID},
	}
	return z.insert(ctx, "/Notes", rec)
}

// insert adds one record to a module and checks the status of the
// answer.
//
//   - path: the module, for example "/Calls".
func (z *zoho) insert(ctx context.Context, path string, rec map[string]any) error {
	var ans struct {
		Data []struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"data"`
	}
	if err := z.do(ctx, http.MethodPost, path, map[string]any{"data": []any{rec}}, &ans); err != nil {
		return err
	}
	if len(ans.Data) > 0 && !strings.EqualFold(ans.Data[0].Status, "success") {
		return fmt.Errorf("zoho: %s", ans.Data[0].Message)
	}
	return nil
}

// ContactURL returns the page of a contact (Linker). The CRM server of
// the data center has the name of the API server with "crm.zoho" in
// place of "www.zohoapis".
func (z *zoho) ContactURL(c *Contact) string {
	base := strings.Replace(z.cfg.URL, "://www.zohoapis.", "://crm.zoho.", 1)
	return base + "/crm/tab/Contacts/" + url.PathEscape(c.ID)
}
