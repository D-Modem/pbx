package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeStripe is a Stripe API that makes Checkout Sessions.
func fakeStripe(t *testing.T, forms chan<- map[string]string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/checkout/sessions" || r.Header.Get("Authorization") != "Bearer sk_test_1" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"bad key"}}`)
			return
		}
		r.ParseForm()
		f := map[string]string{"Idempotency-Key": r.Header.Get("Idempotency-Key")}
		for k := range r.PostForm {
			f[k] = r.PostForm.Get(k)
		}
		forms <- f
		fmt.Fprint(w, `{"id":"cs_test_1","url":"https://checkout.stripe.com/c/pay/cs_test_1"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// sign returns a Stripe-Signature header of a payload.
func sign(payload []byte, secret string, at time.Time) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.", at.Unix())
	mac.Write(payload)
	return fmt.Sprintf("t=%d,v1=%s", at.Unix(), hex.EncodeToString(mac.Sum(nil)))
}

// newStripeManager makes a manager with a fake Stripe API.
func newStripeManager(t *testing.T, forms chan<- map[string]string) *Manager {
	srv := fakeStripe(t, forms)
	m, err := New(Config{Provider: "stripe", URL: "https://pbx.example/", File: filepath.Join(t.TempDir(), "p.json"),
		Stripe: &StripeConfig{SecretKey: "sk_test_1", WebhookSecret: "whsec_1", API: srv.URL}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestStripeTopUp checks a top-up: the Checkout Session, the signed
// webhook event, the single OnPaid, and the file.
func TestStripeTopUp(t *testing.T) {
	forms := make(chan map[string]string, 2)
	m := newStripeManager(t, forms)
	var paid []Payment
	m.OnPaid = func(p Payment) error { paid = append(paid, p); return nil }
	ctx := context.Background()

	if _, err := m.TopUp(ctx, "card1", 1000); !errors.Is(err, ErrAmount) {
		t.Fatalf("1.00 is below the limit: %v", err)
	}
	p, err := m.TopUp(ctx, "card1", 20000)
	if err != nil {
		t.Fatal(err)
	}
	f := <-forms
	if f["line_items[0][price_data][unit_amount]"] != "2000" || f["line_items[0][price_data][currency]"] != "usd" ||
		f["client_reference_id"] != p.ID || f["Idempotency-Key"] != "dpbx-"+p.ID || f["success_url"] != "https://pbx.example/pay/done?id="+p.ID {
		t.Fatalf("form %v", f)
	}
	if p.Status != StatusPending || p.Ref != "cs_test_1" || !strings.HasPrefix(p.PayURL, "https://checkout.stripe.com/") {
		t.Fatalf("payment %+v", p)
	}

	body := []byte(`{"type":"checkout.session.completed","data":{"object":{"id":"cs_test_1","payment_status":"paid","amount_total":2000,"currency":"usd"}}}`)
	if err := m.StripeEvent(body, sign(body, "whsec_other", time.Now())); !errors.Is(err, ErrSignature) {
		t.Fatalf("another secret: %v", err)
	}
	if err := m.StripeEvent(body, sign(body, "whsec_1", time.Now().Add(-10*time.Minute))); !errors.Is(err, ErrSignature) {
		t.Fatalf("an old event: %v", err)
	}
	for range 2 { // Stripe can send an event again
		if err := m.StripeEvent(body, sign(body, "whsec_1", time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	if len(paid) != 1 || paid[0].Account != "card1" || paid[0].Amount != 20000 {
		t.Fatalf("OnPaid %+v", paid)
	}
	again, err := New(m.cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := again.Get(p.ID); !ok || got.Status != StatusPaid {
		t.Fatalf("after a restart: %+v", got)
	}
}

// TestStripeWrongAmount checks that a session with another amount does
// not settle the payment.
func TestStripeWrongAmount(t *testing.T) {
	m := newStripeManager(t, make(chan map[string]string, 1))
	p, err := m.Invoice("201", "December calls", 12340, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if p, err = m.Pay(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"type":"checkout.session.completed","data":{"object":{"id":"cs_test_1","payment_status":"paid","amount_total":100,"currency":"usd"}}}`)
	if err := m.StripeEvent(body, sign(body, "whsec_1", time.Now())); err == nil {
		t.Fatal("a wrong amount settled the invoice")
	}
	if err := m.Cancel(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Pay(context.Background(), p.ID); !errors.Is(err, ErrState) {
		t.Fatalf("pay a canceled invoice: %v", err)
	}
}

// TestWHMCS checks the WHMCS invoice and the poll of its state.
func TestWHMCS(t *testing.T) {
	status := "Unpaid"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.URL.Path != "/includes/api.php" || r.PostForm.Get("secret") != "s" || r.PostForm.Get("responsetype") != "json" {
			fmt.Fprint(w, `{"result":"error","message":"Authentication Failed"}`)
			return
		}
		switch r.PostForm.Get("action") {
		case "CreateInvoice":
			if r.PostForm.Get("userid") != "42" || r.PostForm.Get("itemamount1") != "12.34" {
				fmt.Fprint(w, `{"result":"error","message":"bad invoice"}`)
				return
			}
			fmt.Fprint(w, `{"result":"success","invoiceid":77}`)
		case "GetInvoice":
			fmt.Fprintf(w, `{"result":"success","invoiceid":77,"status":%q}`, status)
		}
	}))
	t.Cleanup(srv.Close)
	m, err := New(Config{Provider: "whmcs", URL: "https://pbx.example", File: filepath.Join(t.TempDir(), "p.json"),
		WHMCS: &WHMCSConfig{URL: srv.URL + "/", Identifier: "i", Secret: "s", Clients: map[string]int{"alice": 42}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var paid int
	m.OnPaid = func(Payment) error { paid++; return nil }
	ctx := context.Background()
	p, _ := m.Invoice("alice", "Dial-up, December", 12340, time.Now().AddDate(0, 0, 14))
	if p, err = m.Pay(ctx, p.ID); err != nil || p.Ref != "77" || p.PayURL != srv.URL+"/viewinvoice.php?id=77" {
		t.Fatalf("%+v %v", p, err)
	}
	pl := m.provider.(Poller)
	m.pollOnce(ctx, pl)
	if paid != 0 {
		t.Fatal("an unpaid invoice settled")
	}
	status = "Paid"
	m.pollOnce(ctx, pl)
	m.pollOnce(ctx, pl)
	if got, _ := m.Get(p.ID); got.Status != StatusPaid || paid != 1 {
		t.Fatalf("%+v, OnPaid %d times", got, paid)
	}
	q, _ := m.Invoice("bob", "x", 1000, time.Time{})
	if _, err := m.Pay(ctx, q.ID); err == nil {
		t.Fatal("an invoice for an account with no WHMCS client")
	}
}

// TestConfig checks the configuration errors.
func TestConfig(t *testing.T) {
	for _, c := range []Config{
		{Provider: "paypal", URL: "https://x"},
		{Provider: "stripe", URL: "https://x"},
		{Provider: "whmcs", URL: "https://x", WHMCS: &WHMCSConfig{URL: "https://w"}},
		{Provider: "stripe", URL: "x", Stripe: &StripeConfig{SecretKey: "k", WebhookSecret: "w"}},
		{Provider: "stripe", URL: "https://x", MinTopUp: 10, MaxTopUp: 5, Stripe: &StripeConfig{SecretKey: "k", WebhookSecret: "w"}},
	} {
		if _, err := New(c, nil); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
	s := &stripe{currency: "JPY"}
	if s.minor(500000) != 500 || s.milli(500) != 500000 {
		t.Error("zero-decimal currency")
	}
}
