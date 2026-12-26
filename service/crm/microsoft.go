package crm

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// MicrosoftConfig is the "microsoft365" object: an app registration of
// Microsoft Entra ID with the application permission Contacts.Read.
// The Graph API cannot search contacts by phone, so the connector reads
// all the contacts of the mailboxes and keeps them in memory.
type MicrosoftConfig struct {
	Tenant       string `json:"tenant"` // the directory (tenant) ID
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	// Mailboxes are the users whose contacts the connector reads, for
	// example "reception@acme.com".
	Mailboxes []string `json:"mailboxes"`
	// Refresh is the time in minutes between two reads; default 60.
	Refresh int `json:"refresh"`
	// Login and Graph are the addresses of the services; the defaults
	// are "https://login.microsoftonline.com" and
	// "https://graph.microsoft.com".
	Login string `json:"login"`
	Graph string `json:"graph"`
}

// microsoft is the Microsoft 365 contacts connector.
type microsoft struct {
	cfg   MicrosoftConfig
	token *tokenSource
	log   *slog.Logger

	mu       sync.Mutex
	contacts map[string]*Contact // by Key of the number
	read     time.Time           // the time of the last good read
	reading  bool
}

func newMicrosoft(cfg MicrosoftConfig, log *slog.Logger) (Connector, error) {
	if cfg.Tenant == "" || cfg.ClientID == "" || cfg.ClientSecret == "" || len(cfg.Mailboxes) == 0 {
		return nil, errors.New("crm: microsoft365 needs tenant, client_id, client_secret and mailboxes")
	}
	var err error
	if cfg.Login, err = checkURL("microsoft365 login", cmp.Or(cfg.Login, "https://login.microsoftonline.com")); err != nil {
		return nil, err
	}
	if cfg.Graph, err = checkURL("microsoft365 graph", cmp.Or(cfg.Graph, "https://graph.microsoft.com")); err != nil {
		return nil, err
	}
	if cfg.Refresh <= 0 {
		cfg.Refresh = 60
	}
	return &microsoft{cfg: cfg, log: log, token: entraTokens(cfg.Login, cfg.Tenant, cfg.ClientID, cfg.ClientSecret, cfg.Graph)}, nil
}

// entraTokens returns the token source of an app of Microsoft Entra ID
// for one resource.
//
//   - login: the login service; tenant: the directory ID.
//   - resource: the address of the API, for example the Graph API or a
//     Dynamics 365 organization.
func entraTokens(login, tenant, clientID, secret, resource string) *tokenSource {
	return clientCredentials(login+"/"+url.PathEscape(tenant)+"/oauth2/v2.0/token", clientID, secret,
		url.Values{"scope": {resource + "/.default"}})
}

func (m *microsoft) Name() string { return "microsoft365" }

// Lookup finds the number in the contacts in memory. The first lookup
// reads the contacts; later, a read starts in the background when the
// contacts are older than Refresh.
func (m *microsoft) Lookup(ctx context.Context, number string) (*Contact, error) {
	m.mu.Lock()
	fresh := time.Since(m.read) < time.Duration(m.cfg.Refresh)*time.Minute
	empty := m.contacts == nil
	start := !fresh && !m.reading
	if start {
		m.reading = true
	}
	m.mu.Unlock()
	switch {
	case start && empty:
		if err := m.load(ctx); err != nil {
			return nil, err
		}
	case start:
		go func() {
			if err := m.load(context.Background()); err != nil {
				m.log.Warn("crm: microsoft365: read the contacts", "err", err)
			}
		}()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.contacts[Key(number)], nil
}

// load reads the contacts of all the mailboxes.
func (m *microsoft) load(ctx context.Context) error {
	defer func() {
		m.mu.Lock()
		m.reading = false
		m.mu.Unlock()
	}()
	all := map[string]*Contact{}
	for _, box := range m.cfg.Mailboxes {
		next := m.cfg.Graph + "/v1.0/users/" + url.PathEscape(box) +
			"/contacts?$select=displayName,companyName,businessPhones,homePhones,mobilePhone&$top=500"
		for next != "" {
			var page struct {
				Value []struct {
					ID             string   `json:"id"`
					DisplayName    string   `json:"displayName"`
					CompanyName    string   `json:"companyName"`
					BusinessPhones []string `json:"businessPhones"`
					HomePhones     []string `json:"homePhones"`
					MobilePhone    string   `json:"mobilePhone"`
				} `json:"value"`
				Next string `json:"@odata.nextLink"`
			}
			err := withToken(ctx, m.token, func(tok string, _ map[string]any) error {
				return doJSON(ctx, http.MethodGet, next, tok, nil, &page)
			})
			if err != nil {
				return err
			}
			for _, c := range page.Value {
				ct := &Contact{ID: c.ID, Name: c.DisplayName, Company: c.CompanyName, Kind: "contact"}
				for _, p := range append(append(c.BusinessPhones, c.HomePhones...), c.MobilePhone) {
					if k := Key(p); len(k) >= 7 && all[k] == nil {
						all[k] = ct
					}
				}
			}
			// Follow only the next pages of the same service.
			next = ""
			if strings.HasPrefix(page.Next, m.cfg.Graph+"/") {
				next = page.Next
			}
		}
	}
	m.mu.Lock()
	m.contacts, m.read = all, time.Now()
	m.mu.Unlock()
	return nil
}
