package crm

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// HubSpotConfig is the "hubspot" object: a private app of HubSpot with
// the scopes crm.objects.contacts.read and crm.objects.contacts.write.
type HubSpotConfig struct {
	// Token is the access token of the private app.
	Token string `json:"token"`
	// URL is the address of the API; default
	// "https://api.hubapi.com".
	URL string `json:"url"`
	// Portal is the hub ID of the account, for the screen pop; empty:
	// no contact pages.
	Portal string `json:"portal"`
}

// hubSpot is the HubSpot connector.
type hubSpot struct {
	cfg HubSpotConfig
}

// callToContact is the association type of a call to a contact
// (HUBSPOT_DEFINED).
const callToContact = 194

// noteToContact is the association type of a note to a contact
// (HUBSPOT_DEFINED).
const noteToContact = 202

// timestamp returns the time of an activity in the format of HubSpot.
func timestamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// associate returns the association of an activity to a contact.
//
//   - typeID: the association type, for example callToContact.
func associate(ct *Contact, typeID int) []any {
	return []any{map[string]any{
		"to":    map[string]string{"id": ct.ID},
		"types": []any{map[string]any{"associationCategory": "HUBSPOT_DEFINED", "associationTypeId": typeID}},
	}}
}

func newHubSpot(cfg HubSpotConfig) (Connector, error) {
	if cfg.Token == "" {
		return nil, errors.New("crm: hubspot needs a token")
	}
	var err error
	if cfg.URL, err = checkURL("hubspot url", cmp.Or(cfg.URL, "https://api.hubapi.com")); err != nil {
		return nil, err
	}
	return &hubSpot{cfg: cfg}, nil
}

func (h *hubSpot) Name() string { return "hubspot" }

// Lookup searches the contacts with the number in the phone fields.
func (h *hubSpot) Lookup(ctx context.Context, number string) (*Contact, error) {
	req := map[string]any{
		"query":      Key(number),
		"limit":      10,
		"properties": []string{"firstname", "lastname", "company", "phone", "mobilephone"},
	}
	var ans struct {
		Results []struct {
			ID         string            `json:"id"`
			Properties map[string]string `json:"properties"`
		} `json:"results"`
	}
	if err := doJSON(ctx, http.MethodPost, h.cfg.URL+"/crm/v3/objects/contacts/search", h.cfg.Token, req, &ans); err != nil {
		return nil, err
	}
	// The full text search also finds the digits in other fields: keep
	// a contact with the number in a phone field.
	key := Key(number)
	for _, r := range ans.Results {
		p := r.Properties
		if Key(p["phone"]) != key && Key(p["mobilephone"]) != key {
			continue
		}
		name := strings.TrimSpace(p["firstname"] + " " + p["lastname"])
		return &Contact{ID: r.ID, Name: name, Company: p["company"], Kind: "contact"}, nil
	}
	return nil, nil
}

// hubSpotStatus is the hs_call_status of a disposition.
var hubSpotStatus = map[string]string{"answered": "COMPLETED", "busy": "BUSY", "no-answer": "NO_ANSWER", "failed": "FAILED"}

// LogCall makes a call activity, linked to the contact.
func (h *hubSpot) LogCall(ctx context.Context, c Call, ct *Contact) error {
	dir, from, to := "OUTBOUND", c.User, c.Number
	if c.Inbound {
		dir, from, to = "INBOUND", c.Number, c.User
	}
	req := map[string]any{"properties": map[string]string{
		"hs_timestamp":        timestamp(c.Started),
		"hs_call_title":       subject(c),
		"hs_call_body":        description(c),
		"hs_call_direction":   dir,
		"hs_call_duration":    strconv.FormatInt(c.Talk.Milliseconds(), 10),
		"hs_call_from_number": from,
		"hs_call_to_number":   to,
		"hs_call_status":      cmp.Or(hubSpotStatus[c.Result], "COMPLETED"),
	}}
	if ct != nil {
		req["associations"] = associate(ct, callToContact)
	}
	return doJSON(ctx, http.MethodPost, h.cfg.URL+"/crm/v3/objects/calls", h.cfg.Token, req, nil)
}

// AddNote makes a note, linked to the contact. HubSpot shows the body
// as HTML.
func (h *hubSpot) AddNote(ctx context.Context, n Note, ct *Contact) error {
	req := map[string]any{
		"properties":   map[string]string{"hs_timestamp": timestamp(n.Call.Started), "hs_note_body": n.HTML()},
		"associations": associate(ct, noteToContact),
	}
	return doJSON(ctx, http.MethodPost, h.cfg.URL+"/crm/v3/objects/notes", h.cfg.Token, req, nil)
}

// ContactURL returns the page of a contact (Linker).
func (h *hubSpot) ContactURL(c *Contact) string {
	if h.cfg.Portal == "" {
		return ""
	}
	return "https://app.hubspot.com/contacts/" + url.PathEscape(h.cfg.Portal) + "/record/0-1/" + url.PathEscape(c.ID)
}
