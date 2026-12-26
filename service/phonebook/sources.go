package phonebook

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
)

// SourceConfig is one item of "sources": an address book outside
// D-PBX whose contacts go in the phonebook.
type SourceConfig struct {
	// Type is "carddav" or "google".
	Type string `json:"type"`
	// Name names the source in the log; default the type.
	Name string `json:"name"`
	// Group is the group of a contact with no category; empty for
	// none.
	Group string `json:"group"`

	// URL is the address of the CardDAV address book (the collection),
	// for example "https://cloud.example.com/remote.php/dav/addressbooks/users/pbx/contacts/".
	URL      string `json:"url"`
	Username string `json:"username"` // CardDAV: the user, for basic authentication
	Password string `json:"password"` // CardDAV: the password or app password

	// ClientID, ClientSecret and RefreshToken are the OAuth client of
	// Google and a refresh token for the scope
	// https://www.googleapis.com/auth/contacts.readonly.
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	// TokenURL and PeopleURL are the Google services; the defaults are
	// "https://oauth2.googleapis.com/token" and
	// "https://people.googleapis.com".
	TokenURL  string `json:"token_url"`
	PeopleURL string `json:"people_url"`
}

// validate checks a source and sets its defaults.
func (s *SourceConfig) validate() error {
	s.Name = cmp.Or(s.Name, s.Type)
	switch s.Type {
	case "carddav":
		if u, err := url.Parse(s.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("phonebook: source %s: url %q is not an http or https address", s.Name, s.URL)
		}
	case "google":
		if s.ClientID == "" || s.ClientSecret == "" || s.RefreshToken == "" {
			return fmt.Errorf("phonebook: source %s: client_id, client_secret and refresh_token are necessary", s.Name)
		}
		s.TokenURL = cmp.Or(s.TokenURL, "https://oauth2.googleapis.com/token")
		s.PeopleURL = strings.TrimRight(cmp.Or(s.PeopleURL, "https://people.googleapis.com"), "/")
	default:
		return fmt.Errorf("phonebook: source %q: the type must be carddav or google", s.Type)
	}
	return nil
}

// fetch reads the contacts of a source.
func (s *SourceConfig) fetch(ctx context.Context, client *http.Client) ([]module.Contact, error) {
	if s.Type == "google" {
		return s.fetchGoogle(ctx, client)
	}
	return s.fetchCardDAV(ctx, client)
}

// maxSource is the most bytes of one answer of a source.
const maxSource = 32 << 20

// addressQuery is the CardDAV REPORT that asks for all the vCards of
// an address book (RFC 6352 section 8.6).
const addressQuery = `<?xml version="1.0" encoding="utf-8"?>
<C:addressbook-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav">
  <D:prop><C:address-data/></D:prop>
</C:addressbook-query>`

// fetchCardDAV reads all the vCards of a CardDAV address book.
func (s *SourceConfig) fetchCardDAV(ctx context.Context, client *http.Client) ([]module.Contact, error) {
	req, err := http.NewRequestWithContext(ctx, "REPORT", s.URL, strings.NewReader(addressQuery))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Depth", "1")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	if s.Username != "" {
		req.SetBasicAuth(s.Username, s.Password)
	}
	body, err := do(client, req)
	if err != nil {
		return nil, err
	}
	var ms struct {
		Responses []struct {
			Data []string `xml:"propstat>prop>address-data"`
		} `xml:"response"`
	}
	if err := xml.Unmarshal(body, &ms); err != nil {
		return nil, fmt.Errorf("carddav: %w", err)
	}
	var cards []card
	for _, r := range ms.Responses {
		for _, d := range r.Data {
			cards = append(cards, parseVCards(d)...)
		}
	}
	return contactsOf(cards, s.Group), nil
}

// fetchGoogle reads the contacts of a Google account with the People
// API, page by page.
func (s *SourceConfig) fetchGoogle(ctx context.Context, client *http.Client) ([]module.Contact, error) {
	tok, err := s.googleToken(ctx, client)
	if err != nil {
		return nil, err
	}
	var cards []card
	page := ""
	for range 100 { // at most 100 000 contacts
		q := url.Values{"personFields": {"names,phoneNumbers,organizations"}, "pageSize": {"1000"}}
		if page != "" {
			q.Set("pageToken", page)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.PeopleURL+"/v1/people/me/connections?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		body, err := do(client, req)
		if err != nil {
			return nil, err
		}
		var ans struct {
			Connections []struct {
				Names []struct {
					DisplayName string `json:"displayName"`
				} `json:"names"`
				Organizations []struct {
					Name string `json:"name"`
				} `json:"organizations"`
				PhoneNumbers []struct {
					Value     string `json:"value"`
					Canonical string `json:"canonicalForm"`
				} `json:"phoneNumbers"`
			} `json:"connections"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(body, &ans); err != nil {
			return nil, fmt.Errorf("google: %w", err)
		}
		for _, p := range ans.Connections {
			var c card
			if len(p.Organizations) > 0 {
				c.org = p.Organizations[0].Name
			}
			if len(p.Names) > 0 {
				c.name = p.Names[0].DisplayName
			}
			c.name = cmp2(c.name, c.org)
			for _, n := range p.PhoneNumbers {
				c.phones = append(c.phones, cmp.Or(n.Canonical, n.Value))
			}
			cards = append(cards, c)
		}
		if page = ans.NextPageToken; page == "" {
			return contactsOf(cards, s.Group), nil
		}
	}
	return nil, errors.New("google: too many pages")
}

// googleToken gets an access token with the refresh token.
func (s *SourceConfig) googleToken(ctx context.Context, client *http.Client) (string, error) {
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {s.ClientID}, "client_secret": {s.ClientSecret}, "refresh_token": {s.RefreshToken}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	body, err := do(client, req)
	if err != nil {
		return "", fmt.Errorf("google token: %w", err)
	}
	var ans struct {
		Token string `json:"access_token"`
	}
	if json.Unmarshal(body, &ans) != nil || ans.Token == "" {
		return "", errors.New("google token: no access_token")
	}
	return ans.Token, nil
}

// do sends a request and returns the body of a 2xx answer.
func do(client *http.Client, req *http.Request) ([]byte, error) {
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxSource))
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("HTTP %d: %s", res.StatusCode, bytes.TrimSpace(b[:min(len(b), 200)]))
	}
	return b, nil
}

// Syncer reads the sources at an interval and gives their contacts to
// a function. If a source fails, its last good contacts stay.
type Syncer struct {
	sources []SourceConfig
	every   time.Duration
	set     func([]module.Contact)
	log     *slog.Logger
	client  *http.Client

	mu   sync.Mutex
	last map[string][]module.Contact // by the index and name of the source
}

// NewSyncer makes a syncer. Start it with Run.
//
//   - cfg: the phonebook configuration; Validate must accept it.
//   - set: gets all the contacts of the sources after each read.
func NewSyncer(cfg *Config, set func([]module.Contact), log *slog.Logger) *Syncer {
	every := time.Duration(cmp.Or(cfg.Refresh, 60)) * time.Minute
	return &Syncer{sources: cfg.Sources, every: every, set: set, log: log,
		client: &http.Client{Timeout: time.Minute}, last: map[string][]module.Contact{}}
}

// Run reads the sources now and then at each interval, until ctx ends.
func (s *Syncer) Run(ctx context.Context) {
	t := time.NewTicker(s.every)
	defer t.Stop()
	for {
		s.Sync(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sync reads each source one time and gives the contacts to set.
func (s *Syncer) Sync(ctx context.Context) {
	var lists [][]module.Contact
	for i := range s.sources {
		src := &s.sources[i]
		key := fmt.Sprintf("%d:%s", i, src.Name)
		list, err := src.fetch(ctx, s.client)
		s.mu.Lock()
		if err != nil {
			s.log.Warn("phonebook: the source failed; the last contacts stay", "source", src.Name, "err", err)
			list = s.last[key]
		} else {
			s.last[key] = list
			s.log.Info("phonebook: source read", "source", src.Name, "contacts", len(list))
		}
		s.mu.Unlock()
		// An address book can have one number on two contacts: the first stays.
		for _, c := range list {
			lists = append(lists, []module.Contact{c})
		}
	}
	s.set(Merge(lists...))
}

// Merge returns the contacts of the lists with one contact for each
// number: a list that comes first wins. Inside one list, all contacts
// stay, so that New reports two contacts with one number, or a contact
// with no number.
func Merge(lists ...[]module.Contact) []module.Contact {
	seen := map[string]bool{} // the numbers of the lists before
	var out []module.Contact
	for _, list := range lists {
		start := len(out)
		for _, c := range list {
			if !seen[c.Number] || c.Number == "" {
				out = append(out, c)
			}
		}
		for _, c := range out[start:] {
			seen[c.Number] = true
		}
	}
	return out
}
