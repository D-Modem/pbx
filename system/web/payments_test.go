package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/payments"
	"github.com/D-Modem/pbx/service/prepaid"
	"github.com/D-Modem/pbx/system/store"
)

// TestPayments adds an invoice for a dial-up client, pays it from the
// client portal, tops up the prepaid account of a user from the user
// portal, and applies the signed Stripe event of the top-up.
func TestPayments(t *testing.T) {
	sessions := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sessions++
		fmt.Fprintf(w, `{"id":"cs_%d","url":"https://checkout.stripe.com/c/pay/cs_%d"}`, sessions, sessions)
	}))
	t.Cleanup(api.Close)
	dir := t.TempDir()
	pre, err := prepaid.Open(filepath.Join(dir, "prepaid.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pre.Put(prepaid.Account{ID: "acct201", Users: []string{"201"}, Balance: 1000}, false); err != nil {
		t.Fatal(err)
	}
	m, err := payments.New(payments.Config{Provider: "stripe", URL: "https://pbx.example", File: filepath.Join(dir, "payments.json"),
		Stripe: &payments.StripeConfig{SecretKey: "sk_test_1", WebhookSecret: "whsec_1", API: api.URL}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.OnPaid = func(p payments.Payment) error {
		if p.Kind == payments.KindTopUp {
			_, err := pre.Add(p.Account, p.Amount)
			return err
		}
		return nil
	}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) {
		d.Payments, d.Prepaid = m, func() *prepaid.Store { return pre }
	})
	if _, err := st.AddExtension(context.Background(), tenant, store.Extension{Number: "201", SIPUser: "201", SIPSecret: "x", PIN: "4711", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	admin := client(t)
	csrf := logIn(t, admin, srv.URL)
	res, err := admin.PostForm(srv.URL+"/payments", url.Values{"csrf": {csrf}, "account": {"Sydney"}, "description": {"Dial-up, December"}, "amount": {"12.34"}})
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.Header.Get("Location") != "/payments?done=add" {
		t.Fatalf("add: %s", res.Header.Get("Location"))
	}
	if page := getOK(t, admin, srv.URL+"/payments"); !strings.Contains(page, "Dial-up, December") || !strings.Contains(page, "12.34") {
		t.Errorf("payments page:\n%s", page)
	}

	cl := client(t)
	res, err = cl.PostForm(srv.URL+"/me/login", url.Values{"user": {"Sydney"}, "password": {"pw"}})
	if err != nil {
		t.Fatal(err)
	}
	body(t, res)
	page := getOK(t, cl, srv.URL+"/me")
	if !strings.Contains(page, "Invoices to pay") {
		t.Fatalf("no invoice in the client portal:\n%s", page)
	}
	inv := m.List("Sydney")[0]
	res, err = cl.PostForm(srv.URL+"/me/pay", url.Values{"csrf": {csrfRE.FindStringSubmatch(page)[1]}, "id": {inv.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); !strings.Contains(page, `href="https://checkout.stripe.com/c/pay/cs_1"`) {
		t.Fatalf("pay page:\n%s", page)
	}

	ph := client(t)
	_, _, pcsrf := phoneLogIn(t, ph, srv.URL, "201", "4711")
	if page := getOK(t, ph, srv.URL+"/phone"); !strings.Contains(page, "Prepaid account") || !strings.Contains(page, "1.00 USD") {
		t.Errorf("user portal:\n%s", page)
	}
	res, err = ph.PostForm(srv.URL+"/phone/topup", url.Values{"csrf": {pcsrf}, "amount": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); !strings.HasPrefix(res.Header.Get("Location"), "/phone?error=") {
		t.Errorf("a top-up below the limit: %s", res.Header.Get("Location"))
	}
	res, err = ph.PostForm(srv.URL+"/phone/topup", url.Values{"csrf": {pcsrf}, "amount": {"20"}})
	if err != nil {
		t.Fatal(err)
	}
	if page := body(t, res); !strings.Contains(page, "cs_2") {
		t.Fatalf("top-up page:\n%s", page)
	}

	event := []byte(`{"type":"checkout.session.completed","data":{"object":{"id":"cs_2","payment_status":"paid","amount_total":2000,"currency":"usd"}}}`)
	post := func(sig string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/pay/stripe", bytes.NewReader(event))
		req.Header.Set("Stripe-Signature", sig)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body(t, res)
		return res.StatusCode
	}
	if code := post(""); code != http.StatusBadRequest {
		t.Errorf("no signature: %d", code)
	}
	mac := hmac.New(sha256.New, []byte("whsec_1"))
	now := time.Now().Unix()
	fmt.Fprintf(mac, "%d.", now)
	mac.Write(event)
	if code := post(fmt.Sprintf("t=%d,v1=%s", now, hex.EncodeToString(mac.Sum(nil)))); code != http.StatusNoContent {
		t.Fatalf("signed event: %d", code)
	}
	if a, _ := pre.Get("acct201"); a.Balance != 21000 {
		t.Errorf("balance %d, want 21000", a.Balance)
	}
}
