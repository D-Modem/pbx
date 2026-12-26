package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// WHMCSConfig is the WHMCS installation of the payments. D-PBX makes a
// WHMCS invoice for each payment; the payer pays it in the WHMCS client
// area, and D-PBX asks WHMCS for its state.
type WHMCSConfig struct {
	// URL is the address of WHMCS, for example
	// "https://billing.example.com".
	URL string `json:"url"`
	// Identifier and Secret are the API credentials of an API role
	// with CreateInvoice and GetInvoice.
	Identifier string `json:"identifier"`
	Secret     string `json:"secret"`
	// Clients are the WHMCS client IDs of the accounts, users and
	// dial-up clients of D-PBX.
	Clients map[string]int `json:"clients"`
	// Poll is the seconds between two checks of the pending invoices;
	// default 120.
	Poll int `json:"poll"`
}

// whmcs is the WHMCS provider.
type whmcs struct {
	cfg    WHMCSConfig
	client *http.Client
}

// newWHMCS checks the WHMCS configuration.
func newWHMCS(cfg *WHMCSConfig) (*whmcs, error) {
	if cfg == nil || cfg.URL == "" || cfg.Identifier == "" || cfg.Secret == "" {
		return nil, errors.New("payments: whmcs needs url, identifier and secret")
	}
	c := *cfg
	c.URL = strings.TrimSuffix(c.URL, "/")
	if c.Poll <= 0 {
		c.Poll = 120
	}
	return &whmcs{cfg: c, client: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (*whmcs) Name() string { return "WHMCS" }

// PollInterval returns the time between two checks of the pending
// invoices.
func (m *Manager) PollInterval() time.Duration {
	if w, ok := m.provider.(*whmcs); ok {
		return time.Duration(w.cfg.Poll) * time.Second
	}
	return 0
}

// call sends one API action and decodes the JSON answer into out.
func (w *whmcs) call(ctx context.Context, action string, f url.Values, out any) error {
	f.Set("action", action)
	f.Set("identifier", w.cfg.Identifier)
	f.Set("secret", w.cfg.Secret)
	f.Set("responsetype", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.URL+"/includes/api.php", strings.NewReader(f.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	var st struct {
		Result  string `json:"result"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &st); err != nil {
		return fmt.Errorf("%s: status %d: %w", action, res.StatusCode, err)
	}
	if st.Result != "success" {
		return fmt.Errorf("%s: %s", action, st.Message)
	}
	return json.Unmarshal(body, out)
}

// Checkout makes an unpaid WHMCS invoice of one item for the client of
// the account, and WHMCS sends it by email. The payer pays it in the
// client area.
func (w *whmcs) Checkout(ctx context.Context, p Payment, _ string) (string, string, error) {
	id, ok := w.cfg.Clients[p.Account]
	if !ok {
		return "", "", fmt.Errorf("no WHMCS client for %q", p.Account)
	}
	f := url.Values{
		"userid":           {strconv.Itoa(id)},
		"status":           {"Unpaid"},
		"sendinvoice":      {"1"},
		"itemdescription1": {p.Description},
		"itemamount1":      {money(p.Amount)},
		"itemtaxed1":       {"0"},
		"notes":            {"D-PBX payment " + p.ID},
	}
	if !p.Due.IsZero() {
		f.Set("duedate", p.Due.Format(time.DateOnly))
	}
	var out struct {
		InvoiceID int `json:"invoiceid"`
	}
	if err := w.call(ctx, "CreateInvoice", f, &out); err != nil {
		return "", "", err
	}
	ref := strconv.Itoa(out.InvoiceID)
	return ref, w.cfg.URL + "/viewinvoice.php?id=" + ref, nil
}

// Paid tells if a WHMCS invoice is paid.
func (w *whmcs) Paid(ctx context.Context, ref string) (bool, error) {
	var out struct {
		Status string `json:"status"`
	}
	if err := w.call(ctx, "GetInvoice", url.Values{"invoiceid": {ref}}, &out); err != nil {
		return false, err
	}
	return out.Status == "Paid", nil
}

// money returns 1/1000 of the currency as a decimal with 2 places.
func money(milli int64) string {
	return strconv.FormatFloat(float64(milli)/1000, 'f', 2, 64)
}
