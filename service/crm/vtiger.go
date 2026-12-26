package crm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// VtigerConfig is the "vtiger" object: a user of vtiger CRM and the
// access key of the user (My Preferences).
type VtigerConfig struct {
	URL       string `json:"url"`        // the address of vtiger, for example "https://acme.od2.vtiger.com"
	Username  string `json:"username"`   // the log-in name of the user
	AccessKey string `json:"access_key"` // the access key of the user
}

// vtiger is the vtiger CRM connector. It uses the REST API
// (restapi/v1) with basic authentication.
type vtiger struct {
	cfg  VtigerConfig
	auth http.Header

	mu   sync.Mutex
	user string // the ID of the user, for assigned_user_id; empty before the first call
}

// newVtiger checks the configuration and makes the connector.
func newVtiger(cfg VtigerConfig) (Connector, error) {
	if cfg.URL == "" || cfg.Username == "" || cfg.AccessKey == "" {
		return nil, errors.New("crm: vtiger needs url, username and access_key")
	}
	var err error
	if cfg.URL, err = checkURL("vtiger url", cfg.URL); err != nil {
		return nil, err
	}
	basic := base64.StdEncoding.EncodeToString([]byte(cfg.Username + ":" + cfg.AccessKey))
	return &vtiger{cfg: cfg, auth: http.Header{"Authorization": {"Basic " + basic}}}, nil
}

// Name returns "vtiger".
func (v *vtiger) Name() string { return "vtiger" }

// vtigerAnswer is the frame of each answer.
type vtigerAnswer struct {
	Success bool            `json:"success"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// result checks an answer and decodes its result into out.
func (a *vtigerAnswer) result(out any) error {
	if !a.Success {
		msg := "the request failed"
		if a.Error != nil {
			msg = a.Error.Message
		}
		return fmt.Errorf("vtiger: %s", msg)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(a.Result, out)
}

// get sends a GET request to an operation of the API.
func (v *vtiger) get(ctx context.Context, op string, q url.Values, out any) error {
	addr := v.cfg.URL + "/restapi/v1/vtiger/default/" + op
	if len(q) > 0 {
		addr += "?" + q.Encode()
	}
	var ans vtigerAnswer
	if err := doJSONHeaders(ctx, http.MethodGet, addr, v.auth, nil, &ans); err != nil {
		return err
	}
	return ans.result(out)
}

// Lookup queries the contacts for the last 4 digits in the phone
// fields, then keeps a contact with the number.
func (v *vtiger) Lookup(ctx context.Context, number string) (*Contact, error) {
	t := tail(number, 4) // digits only: safe in the query
	query := fmt.Sprintf("SELECT id, firstname, lastname, phone, mobile, homephone FROM Contacts WHERE phone LIKE '%%%[1]s' OR mobile LIKE '%%%[1]s' OR homephone LIKE '%%%[1]s' LIMIT 50;", t)
	var rows []map[string]string
	if err := v.get(ctx, "query", url.Values{"query": {query}}, &rows); err != nil {
		return nil, err
	}
	for _, r := range rows {
		if samePhone(number, r["phone"], r["mobile"], r["homephone"]) {
			return &Contact{ID: r["id"], Name: strings.TrimSpace(r["firstname"] + " " + r["lastname"]), Kind: "Contacts"}, nil
		}
	}
	return nil, nil
}

// userID returns the ID of the user of the access key, from the "me"
// operation, once.
func (v *vtiger) userID(ctx context.Context) (string, error) {
	v.mu.Lock()
	id := v.user
	v.mu.Unlock()
	if id != "" {
		return id, nil
	}
	var me struct {
		ID string `json:"id"`
	}
	if err := v.get(ctx, "me", nil, &me); err != nil {
		return "", err
	}
	v.mu.Lock()
	v.user = me.ID
	v.mu.Unlock()
	return me.ID, nil
}

// LogCall makes a held call event, linked to the contact and assigned
// to the user of the access key.
func (v *vtiger) LogCall(ctx context.Context, c Call, ct *Contact) error {
	user, err := v.userID(ctx)
	if err != nil {
		return err
	}
	start, end := c.Started.UTC(), c.Started.Add(c.Talk).UTC()
	m := minutes(c)
	ev := map[string]any{
		"subject":          subject(c),
		"description":      description(c),
		"activitytype":     "Call",
		"eventstatus":      "Held",
		"visibility":       "Public",
		"date_start":       start.Format("2006-01-02"),
		"time_start":       start.Format("15:04:05"),
		"due_date":         end.Format("2006-01-02"),
		"time_end":         end.Format("15:04:05"),
		"duration_hours":   m / 60,
		"duration_minutes": m % 60,
		"assigned_user_id": user,
	}
	if ct != nil {
		ev["contact_id"] = ct.ID
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	var ans vtigerAnswer
	form := url.Values{"elementType": {"Events"}, "element": {string(b)}}
	if err := doForm(ctx, v.cfg.URL+"/restapi/v1/vtiger/default/create", v.auth, form, &ans); err != nil {
		return err
	}
	return ans.result(nil)
}

// ContactURL returns the page of a contact (Linker). The record number
// is the part of the ID after "x", for example 4 of "12x4".
func (v *vtiger) ContactURL(c *Contact) string {
	_, rec, _ := strings.Cut(c.ID, "x")
	return v.cfg.URL + "/index.php?module=Contacts&view=Detail&record=" + url.QueryEscape(rec)
}
