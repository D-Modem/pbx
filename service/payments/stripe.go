package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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

// StripeConfig is the Stripe account of the payments.
type StripeConfig struct {
	// SecretKey is the secret API key, "sk_live_..." or "sk_test_...".
	SecretKey string `json:"secret_key"`
	// WebhookSecret is the signing secret of the webhook endpoint
	// /pay/stripe, "whsec_...".
	WebhookSecret string `json:"webhook_secret"`
	// API is the address of the API; default https://api.stripe.com.
	// Tests change it.
	API string `json:"api,omitempty"`
}

// stripeTolerance is the oldest event signature that D-PBX accepts.
const stripeTolerance = 5 * time.Minute

// ErrSignature is a webhook request with a bad signature.
var ErrSignature = errors.New("payments: bad webhook signature")

// zeroDecimal are the currencies with no minor unit at Stripe.
var zeroDecimal = map[string]bool{"BIF": true, "CLP": true, "DJF": true, "GNF": true, "JPY": true, "KMF": true,
	"KRW": true, "MGA": true, "PYG": true, "RWF": true, "UGX": true, "VND": true, "VUV": true, "XAF": true, "XOF": true, "XPF": true}

// stripe is the Stripe Checkout provider.
type stripe struct {
	cfg      StripeConfig
	currency string
	client   *http.Client
}

// newStripe checks the Stripe configuration.
func newStripe(cfg *StripeConfig, currency string) (*stripe, error) {
	if cfg == nil || cfg.SecretKey == "" || cfg.WebhookSecret == "" {
		return nil, errors.New("payments: stripe needs secret_key and webhook_secret")
	}
	c := *cfg
	if c.API == "" {
		c.API = "https://api.stripe.com"
	}
	return &stripe{cfg: c, currency: currency, client: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (*stripe) Name() string { return "Stripe" }

// minor converts 1/1000 of the currency to the minor unit of Stripe.
func (s *stripe) minor(milli int64) int64 {
	if zeroDecimal[s.currency] {
		return milli / 1000
	}
	return milli / 10
}

// milli converts the minor unit of Stripe to 1/1000 of the currency.
func (s *stripe) milli(minor int64) int64 {
	if zeroDecimal[s.currency] {
		return minor * 1000
	}
	return minor * 10
}

// Checkout makes a Checkout Session of one line with the amount of the
// payment. The payment ID is the client reference and the idempotency
// key, so that a second try makes no second session.
func (s *stripe) Checkout(ctx context.Context, p Payment, returnURL string) (string, string, error) {
	f := url.Values{
		"mode":                                   {"payment"},
		"success_url":                            {returnURL + "?id=" + p.ID},
		"cancel_url":                             {returnURL + "?id=" + p.ID + "&canceled=1"},
		"client_reference_id":                    {p.ID},
		"metadata[payment_id]":                   {p.ID},
		"line_items[0][quantity]":                {"1"},
		"line_items[0][price_data][currency]":    {strings.ToLower(s.currency)},
		"line_items[0][price_data][unit_amount]": {strconv.FormatInt(s.minor(p.Amount), 10)},
	}
	f.Set("line_items[0][price_data][product_data][name]", p.Description)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.API+"/v1/checkout/sessions", strings.NewReader(f.Encode()))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.SecretKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", "dpbx-"+p.ID)
	res, err := s.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	var out struct {
		ID    string `json:"id"`
		URL   string `json:"url"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		return "", "", fmt.Errorf("status %d: %w", res.StatusCode, err)
	}
	if res.StatusCode != http.StatusOK || out.ID == "" || !strings.HasPrefix(out.URL, "https://") {
		return "", "", fmt.Errorf("status %d: %s", res.StatusCode, out.Error.Message)
	}
	return out.ID, out.URL, nil
}

// verify checks the Stripe-Signature header of a webhook request: an
// HMAC-SHA256 of "timestamp.payload" with the webhook secret.
//
//   - now: the time to check the timestamp against.
func (s *stripe) verify(payload []byte, header string, now time.Time) error {
	var (
		ts   int64
		sigs []string
	)
	for part := range strings.SplitSeq(header, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "t":
			ts, _ = strconv.ParseInt(v, 10, 64)
		case "v1":
			sigs = append(sigs, v)
		}
	}
	if ts == 0 || len(sigs) == 0 {
		return ErrSignature
	}
	if d := now.Sub(time.Unix(ts, 0)); d > stripeTolerance || d < -stripeTolerance {
		return ErrSignature
	}
	mac := hmac.New(sha256.New, []byte(s.cfg.WebhookSecret))
	fmt.Fprintf(mac, "%d.", ts)
	mac.Write(payload)
	want := mac.Sum(nil)
	for _, sig := range sigs {
		if got, err := hex.DecodeString(sig); err == nil && hmac.Equal(got, want) {
			return nil
		}
	}
	return ErrSignature
}

// StripeEvent handles a request to the Stripe webhook endpoint. A paid
// Checkout Session settles its payment. Other events are ignored.
//
//   - payload: the body of the request.
//   - signature: the Stripe-Signature header.
func (m *Manager) StripeEvent(payload []byte, signature string) error {
	s, ok := m.provider.(*stripe)
	if !ok {
		return errors.New("payments: the provider is not Stripe")
	}
	if err := s.verify(payload, signature, time.Now()); err != nil {
		return err
	}
	var ev struct {
		Type string `json:"type"`
		Data struct {
			Object struct {
				ID            string `json:"id"`
				PaymentStatus string `json:"payment_status"`
				AmountTotal   int64  `json:"amount_total"`
				Currency      string `json:"currency"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		return err
	}
	o := ev.Data.Object
	switch ev.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
	default:
		return nil
	}
	if o.PaymentStatus != "paid" {
		return nil // a delayed payment method: async_payment_succeeded comes later
	}
	if !strings.EqualFold(o.Currency, s.currency) {
		return fmt.Errorf("payments: session %s is in %s", o.ID, o.Currency)
	}
	return m.Settle(o.ID, s.milli(o.AmountTotal))
}
