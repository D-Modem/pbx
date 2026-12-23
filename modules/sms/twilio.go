package sms

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// twilio is the Programmable Messaging API of Twilio.
type twilio struct {
	from, sid, token string
	base             string
}

// newTwilio makes the provider of a Twilio account.
func newTwilio(a Account) (provider, error) {
	if a.AccountSID == "" || a.AuthToken == "" {
		return nil, errors.New("twilio needs account_sid and auth_token")
	}
	return &twilio{from: a.Number, sid: a.AccountSID, token: a.AuthToken, base: apiBase(a, "https://api.twilio.com")}, nil
}

// send sends an SMS with POST /2010-04-01/Accounts/{sid}/Messages.json.
func (p *twilio) send(ctx context.Context, hc *http.Client, to, body string) (string, error) {
	form := url.Values{"From": {p.from}, "To": {to}, "Body": {body}}
	req, err := http.NewRequest(http.MethodPost, p.base+"/2010-04-01/Accounts/"+url.PathEscape(p.sid)+"/Messages.json", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(p.sid, p.token)
	answer, err := call(ctx, hc, req)
	if err != nil {
		return "", err
	}
	var res struct {
		SID string `json:"sid"`
	}
	json.Unmarshal(answer, &res)
	return res.SID, nil
}

// receive checks X-Twilio-Signature and reads the form of an incoming
// SMS. A status callback has no Body: the channel ignores it.
func (p *twilio) receive(r *http.Request, body []byte, fullURL string, _ time.Time) (Incoming, error) {
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return Incoming{}, err
	}
	if !hmac.Equal([]byte(r.Header.Get("X-Twilio-Signature")), []byte(twilioSignature(p.token, fullURL, form))) {
		return Incoming{}, errors.New("twilio: the signature is not correct")
	}
	if !form.Has("Body") || (form.Has("SmsStatus") && form.Get("SmsStatus") != "received") {
		return Incoming{}, errIgnore
	}
	return Incoming{ID: form.Get("MessageSid"), From: form.Get("From"), To: form.Get("To"), Body: form.Get("Body")}, nil
}

// twilioSignature returns the signature of a webhook: the base64
// HMAC-SHA1, keyed with the auth token, of the full URL and then each
// POST parameter name and value, sorted by name.
func twilioSignature(token, fullURL string, form url.Values) string {
	var b strings.Builder
	b.WriteString(fullURL)
	for _, k := range slices.Sorted(maps.Keys(form)) {
		for _, v := range form[k] {
			b.WriteString(k)
			b.WriteString(v)
		}
	}
	m := hmac.New(sha1.New, []byte(token))
	m.Write([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}
