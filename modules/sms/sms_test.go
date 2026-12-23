package sms

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// phones keeps the messages that the channel gives to the phones.
type phones struct {
	mu  sync.Mutex
	got []string // target, sender, reply target and body
}

func (p *phones) SendText(_ context.Context, target string, t module.Text) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got = append(p.got, target+" "+t.From+" "+t.ReplyTo+" "+t.Body)
	return nil
}

func (p *phones) list() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.got...)
}

// fakeAPI is a provider API that keeps the requests.
type fakeAPI struct {
	mu   sync.Mutex
	reqs []string // method, path, authorization and body
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b))
	f.mu.Unlock()
	if strings.Contains(string(b), "15550000000") {
		http.Error(w, `{"errors":[{"detail":"invalid number"}]}`, http.StatusUnprocessableEntity)
		return
	}
	io.WriteString(w, `{"data":{"id":"tx-1"},"sid":"SM1"}`)
}

// last returns the last request.
func (f *fakeAPI) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		return ""
	}
	return f.reqs[len(f.reqs)-1]
}

// testChannel makes a channel with a Telnyx and a Twilio account on a
// fake API, and starts its webhook server.
func testChannel(t *testing.T) (*Channel, *phones, *fakeAPI, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(nil)
	api := &fakeAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	ph := &phones{}
	c, err := New(Config{PublicURL: "https://pbx.example.com/", Accounts: []Account{
		{Name: "tx", Provider: "telnyx", Number: "+15552230100", APIKey: "KEY", PublicKey: base64.StdEncoding.EncodeToString(pub),
			SMSTo: []string{"sip:201", "sip:202"}, Senders: []string{"201"}, API: srv.URL},
		{Name: "tw", Provider: "twilio", Number: "+15552230101", AccountSID: "AC1", AuthToken: "tok", SMSTo: []string{"sip:203"}, API: srv.URL},
	}}, ph, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return c, ph, api, priv, "http://" + l.Addr().String()
}

// telnyxPost posts a signed Telnyx webhook and returns the status.
//
//   - age: how old the timestamp is.
func telnyxPost(t *testing.T, base string, priv ed25519.PrivateKey, body string, age time.Duration) int {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Add(-age).Unix(), 10)
	req, _ := http.NewRequest(http.MethodPost, base+"/sms/tx", strings.NewReader(body))
	req.Header.Set("telnyx-timestamp", ts)
	req.Header.Set("telnyx-signature-ed25519", base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(ts+"|"+body))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// waitFor waits until cond is true, or fails after 2 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 200 {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s", what)
}

// telnyxSMS returns a message.received event.
func telnyxSMS(id, text string) string {
	b, _ := json.Marshal(map[string]any{"data": map[string]any{"id": "ev-" + id, "event_type": "message.received", "payload": map[string]any{
		"id": id, "type": "SMS", "from": map[string]string{"phone_number": "+15559870000"},
		"to": []map[string]string{{"phone_number": "+15552230100"}}, "text": text,
	}}})
	return string(b)
}

// TestTelnyxIncoming checks the signature, the timestamp, the retries
// and the delivery to the phones.
func TestTelnyxIncoming(t *testing.T) {
	_, ph, _, priv, base := testChannel(t)
	body := telnyxSMS("m1", "Hello")
	if code := telnyxPost(t, base, priv, body, 0); code != 200 {
		t.Fatalf("status %d", code)
	}
	waitFor(t, "delivery", func() bool { return len(ph.list()) == 2 })
	if got := ph.list(); got[0] != "sip:201 +15559870000 sms:+15559870000@tx Hello" || !strings.HasPrefix(got[1], "sip:202 ") {
		t.Errorf("got %q", got)
	}
	// A retry of the same message is not delivered again.
	telnyxPost(t, base, priv, body, 0)
	time.Sleep(50 * time.Millisecond)
	if n := len(ph.list()); n != 2 {
		t.Errorf("the retry was delivered: %d", n)
	}
	// A delivery report is ignored with 200.
	if code := telnyxPost(t, base, priv, `{"data":{"event_type":"message.finalized","payload":{"id":"m9"}}}`, 0); code != 200 {
		t.Errorf("report: %d", code)
	}
	// An old timestamp, a wrong key and no signature are refused.
	if code := telnyxPost(t, base, priv, telnyxSMS("m2", "x"), 10*time.Minute); code != 403 {
		t.Errorf("old timestamp: %d", code)
	}
	_, other, _ := ed25519.GenerateKey(nil)
	if code := telnyxPost(t, base, other, telnyxSMS("m3", "x"), 0); code != 403 {
		t.Errorf("wrong key: %d", code)
	}
	res, _ := http.Post(base+"/sms/tx", "application/json", strings.NewReader(telnyxSMS("m4", "x")))
	if res.Body.Close(); res.StatusCode != 403 {
		t.Errorf("no signature: %d", res.StatusCode)
	}
	res, _ = http.Post(base+"/sms/nope", "application/json", strings.NewReader("{}"))
	if res.Body.Close(); res.StatusCode != 404 {
		t.Errorf("unknown account: %d", res.StatusCode)
	}
	if n := len(ph.list()); n != 2 {
		t.Errorf("a refused webhook was delivered: %d", n)
	}
}

// TestTwilioIncoming checks the signature over the public URL and the
// form, and the TwiML answer.
func TestTwilioIncoming(t *testing.T) {
	c, ph, api, _, base := testChannel(t)
	form := url.Values{"MessageSid": {"SM9"}, "From": {"+15559870000"}, "To": {"+15552230101"}, "Body": {"Hi there"}, "SmsStatus": {"received"}}
	post := func(sig string, f url.Values) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, base+"/sms/tw?x=1", strings.NewReader(f.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Twilio-Signature", sig)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res.StatusCode, string(b)
	}
	good := twilioSignature("tok", "https://pbx.example.com/sms/tw?x=1", form)
	if code, b := post(good, form); code != 200 || b != "<Response/>" {
		t.Fatalf("status %d %q", code, b)
	}
	waitFor(t, "delivery", func() bool { return len(ph.list()) == 1 })
	if got := ph.list()[0]; got != "sip:203 +15559870000 sms:+15559870000@tw Hi there" {
		t.Errorf("got %q", got)
	}
	// A reply with no account goes through the account of the SMS.
	if err := c.SendText(context.Background(), "sms:+15559870000", module.Text{From: "201", Body: "Re"}); err != nil {
		t.Fatal(err)
	}
	if r := api.last(); !strings.HasPrefix(r, "POST /2010-04-01/") {
		t.Errorf("the reply went to %q", r)
	}
	if code, _ := post(twilioSignature("other", "https://pbx.example.com/sms/tw?x=1", form), form); code != 403 {
		t.Errorf("wrong token: %d", code)
	}
	form.Set("Body", "changed")
	if code, _ := post(good, form); code != 403 {
		t.Errorf("changed body: %d", code)
	}
}

// TestTwilioSignature checks the signature against the example of the
// Twilio documentation.
func TestTwilioSignature(t *testing.T) {
	form := url.Values{"CallSid": {"CA1234567890ABCDE"}, "Caller": {"+12349013030"}, "Digits": {"1234"}, "From": {"+12349013030"}, "To": {"+18005551212"}}
	if got := twilioSignature("12345", "https://mycompany.com/myapp.php?foo=1&bar=2", form); got != "0/KCTR6DLpKmkAf8muzZqo1nDgQ=" {
		t.Errorf("signature %s", got)
	}
}

// TestSendText sends through both providers and checks the senders.
func TestSendText(t *testing.T) {
	c, _, api, _, _ := testChannel(t)
	ctx := context.Background()
	if err := c.SendText(ctx, "sms:+15559870000@tx", module.Text{From: "201", Body: "Hello"}); err != nil {
		t.Fatal(err)
	}
	if err := c.SendText(ctx, "sms:+15559870000", module.Text{From: "202", Body: "Hi"}); err != nil {
		t.Fatal(err) // 202 cannot use tx: the first account it can use is tw
	}
	api.mu.Lock()
	reqs := append([]string(nil), api.reqs...)
	api.mu.Unlock()
	if len(reqs) != 2 || reqs[0] != `POST /v2/messages Bearer KEY {"from":"+15552230100","text":"Hello","to":"+15559870000"}` ||
		!strings.HasPrefix(reqs[1], "POST /2010-04-01/Accounts/AC1/Messages.json Basic ") || !strings.HasSuffix(reqs[1], "Body=Hi&From=%2B15552230101&To=%2B15559870000") {
		t.Errorf("requests %q", reqs)
	}
	for _, c2 := range []struct {
		target string
		from   string
		body   string
		want   error
	}{
		{"sms:+15559870000@tx", "202", "x", module.ErrTextForbidden},
		{"sms:+15559870000@nope", "201", "x", module.ErrNoText},
		{"sms:hello", "201", "x", module.ErrNoText},
		{"sms:+15559870000@tx", "201", strings.Repeat("a", maxSMS+1), nil},
		{"sms:+15550000000@tx", "201", "x", nil},
	} {
		err := c.SendText(ctx, c2.target, module.Text{From: c2.from, Body: c2.body})
		if err == nil || c2.want != nil && !errors.Is(err, c2.want) {
			t.Errorf("%s from %s: %v, want %v", c2.target, c2.from, err, c2.want)
		}
	}
}

// TestConfig checks the refused configurations.
func TestConfig(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	key := base64.StdEncoding.EncodeToString(pub)
	for _, a := range []Account{
		{Name: "", Provider: "twilio", Number: "+15551234567", AccountSID: "a", AuthToken: "b"},
		{Name: "a@b", Provider: "twilio", Number: "+15551234567", AccountSID: "a", AuthToken: "b"},
		{Name: "a", Provider: "twilio", Number: "15551234567", AccountSID: "a", AuthToken: "b"},
		{Name: "a", Provider: "twilio", Number: "+15551234567"},
		{Name: "a", Provider: "telnyx", Number: "+15551234567", APIKey: "k"},
		{Name: "a", Provider: "telnyx", Number: "+15551234567", PublicKey: key},
		{Name: "a", Provider: "vonage", Number: "+15551234567"},
	} {
		if _, err := New(Config{Accounts: []Account{a}}, nil, nil); err == nil {
			t.Errorf("no error for %+v", a)
		}
	}
	if _, err := New(Config{}, nil, nil); err == nil {
		t.Error("no error with no accounts")
	}
	if _, err := New(Config{Accounts: []Account{{Name: "a", Provider: "telnyx", Number: "+15551234567", APIKey: "k", PublicKey: key}}}, nil, nil); err != nil {
		t.Error(err)
	}
}

// BenchmarkReceive measures the check and the read of one incoming SMS
// webhook of each provider.
func BenchmarkReceive(b *testing.B) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	now := time.Now()
	tx := &telnyx{public: pub}
	body := []byte(telnyxSMS("m1", "Hello, this is a short test message."))
	ts := strconv.FormatInt(now.Unix(), 10)
	treq, _ := http.NewRequest(http.MethodPost, "/sms/tx", nil)
	treq.Header.Set("telnyx-timestamp", ts)
	treq.Header.Set("telnyx-signature-ed25519", base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte(ts+"|"), body...))))
	b.Run("telnyx", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := tx.receive(treq, body, "", now); err != nil {
				b.Fatal(err)
			}
		}
	})
	tw := &twilio{token: "tok"}
	form := url.Values{"MessageSid": {"SM9"}, "From": {"+15559870000"}, "To": {"+15552230101"}, "Body": {"Hello, this is a short test message."}, "SmsStatus": {"received"}}
	wreq, _ := http.NewRequest(http.MethodPost, "/sms/tw", nil)
	wreq.Header.Set("X-Twilio-Signature", twilioSignature("tok", "https://pbx.example.com/sms/tw", form))
	fbody := []byte(form.Encode())
	b.Run("twilio", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := tw.receive(wreq, fbody, "https://pbx.example.com/sms/tw", now); err != nil {
				b.Fatal(err)
			}
		}
	})
}
