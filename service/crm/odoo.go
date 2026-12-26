package crm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"sync"
)

// OdooConfig is the "odoo" object: a user of Odoo and its API key.
type OdooConfig struct {
	URL      string `json:"url"`      // the address of Odoo, for example "https://acme.odoo.com"
	Database string `json:"database"` // the database name
	Login    string `json:"login"`    // the login of the user, for example "pbx@acme.com"
	APIKey   string `json:"api_key"`  // the API key of the user
	// PhoneFields are the phone fields of res.partner that D-PBX
	// searches; default ["phone", "mobile"].
	PhoneFields []string `json:"phone_fields"`
}

// odoo is the Odoo connector. It uses the external API (JSON-RPC).
type odoo struct {
	cfg OdooConfig

	mu  sync.Mutex
	uid int // the ID of the user after the log-in; 0 before
}

// newOdoo checks the configuration and makes the connector.
func newOdoo(cfg OdooConfig) (Connector, error) {
	if cfg.URL == "" || cfg.Database == "" || cfg.Login == "" || cfg.APIKey == "" {
		return nil, errors.New("crm: odoo needs url, database, login and api_key")
	}
	var err error
	if cfg.URL, err = checkURL("odoo url", cfg.URL); err != nil {
		return nil, err
	}
	if len(cfg.PhoneFields) == 0 {
		cfg.PhoneFields = []string{"phone", "mobile"}
	}
	return &odoo{cfg: cfg}, nil
}

// Name returns "odoo".
func (o *odoo) Name() string { return "odoo" }

// rpc calls a method of a service of the JSON-RPC API.
//
//   - service: "common" or "object".
//   - out: gets the result.
func (o *odoo) rpc(ctx context.Context, service, method string, args []any, out any) error {
	req := map[string]any{"jsonrpc": "2.0", "method": "call", "id": 1,
		"params": map[string]any{"service": service, "method": method, "args": args}}
	var ans struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
			Data    struct {
				Message string `json:"message"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := doJSON(ctx, http.MethodPost, o.cfg.URL+"/jsonrpc", "", req, &ans); err != nil {
		return err
	}
	if ans.Error != nil {
		return fmt.Errorf("odoo: %s: %s", ans.Error.Message, ans.Error.Data.Message)
	}
	return json.Unmarshal(ans.Result, out)
}

// call runs a method of a model as the user, and logs in first if
// necessary.
//
//   - args, kw: the positional and keyword arguments of the method.
func (o *odoo) call(ctx context.Context, model, method string, args []any, kw map[string]any, out any) error {
	o.mu.Lock()
	uid := o.uid
	o.mu.Unlock()
	if uid == 0 {
		var res any
		if err := o.rpc(ctx, "common", "authenticate", []any{o.cfg.Database, o.cfg.Login, o.cfg.APIKey, map[string]any{}}, &res); err != nil {
			return err
		}
		n, ok := res.(float64) // false for a bad log-in
		if !ok || n <= 0 {
			return errors.New("odoo: the log-in failed")
		}
		uid = int(n)
		o.mu.Lock()
		o.uid = uid
		o.mu.Unlock()
	}
	return o.rpc(ctx, "object", "execute_kw", []any{o.cfg.Database, uid, o.cfg.APIKey, model, method, args, kw}, out)
}

// Lookup searches the partners for the last 4 digits in the phone
// fields, then keeps a partner with the number.
func (o *odoo) Lookup(ctx context.Context, number string) (*Contact, error) {
	t := tail(number, 4)
	var domain []any
	for i, f := range o.cfg.PhoneFields {
		if i > 0 {
			domain = append([]any{"|"}, domain...)
		}
		domain = append(domain, []any{f, "ilike", t})
	}
	fields := append([]string{"name", "parent_id", "is_company"}, o.cfg.PhoneFields...)
	var rows []map[string]any
	if err := o.call(ctx, "res.partner", "search_read", []any{domain}, map[string]any{"fields": fields, "limit": 50}, &rows); err != nil {
		return nil, err
	}
	for _, r := range rows {
		var phones []string
		for _, f := range o.cfg.PhoneFields {
			if s, ok := r[f].(string); ok {
				phones = append(phones, s)
			}
		}
		if !samePhone(number, phones...) {
			continue
		}
		id, _ := r["id"].(float64)
		name, _ := r["name"].(string)
		c := &Contact{ID: strconv.Itoa(int(id)), Name: name, Kind: "res.partner"}
		if p, ok := r["parent_id"].([]any); ok && len(p) == 2 { // [id, name], or false
			c.Company, _ = p[1].(string)
		}
		return c, nil
	}
	return nil, nil
}

// LogCall writes a note on the partner. A call with no partner is not
// written.
func (o *odoo) LogCall(ctx context.Context, c Call, ct *Contact) error {
	if ct == nil {
		return nil
	}
	id, err := strconv.Atoi(ct.ID)
	if err != nil {
		return err
	}
	body := "<p><b>" + html.EscapeString(subject(c)) + "</b></p><p>" + html.EscapeString(description(c)) + "</p>"
	var res any
	return o.call(ctx, "res.partner", "message_post", []any{[]int{id}},
		map[string]any{"body": body, "message_type": "comment", "subtype_xmlid": "mail.mt_note"}, &res)
}

// ContactURL returns the form of a partner (Linker).
func (o *odoo) ContactURL(c *Contact) string {
	return o.cfg.URL + "/web#model=res.partner&view_type=form&id=" + url.QueryEscape(c.ID)
}
