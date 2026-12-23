package sms

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// telnyxTolerance is the largest age of a signed webhook. An older
// webhook can be a replay.
const telnyxTolerance = 5 * time.Minute

// telnyx is the Messaging API v2 of Telnyx.
type telnyx struct {
	from, key, profile string
	base               string
	public             ed25519.PublicKey
}

// newTelnyx makes the provider of a Telnyx account.
func newTelnyx(a Account) (provider, error) {
	if a.APIKey == "" {
		return nil, errors.New("telnyx needs api_key")
	}
	pub, err := base64.StdEncoding.DecodeString(a.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("telnyx needs public_key: the base64 public key of the account (Mission Control, Keys and Credentials)")
	}
	return &telnyx{from: a.Number, key: a.APIKey, profile: a.Profile, base: apiBase(a, "https://api.telnyx.com"), public: pub}, nil
}

// send sends an SMS with POST /v2/messages.
func (p *telnyx) send(ctx context.Context, hc *http.Client, to, body string) (string, error) {
	msg := map[string]string{"from": p.from, "to": to, "text": body}
	if p.profile != "" {
		msg["messaging_profile_id"] = p.profile
	}
	b, _ := json.Marshal(msg)
	req, err := http.NewRequest(http.MethodPost, p.base+"/v2/messages", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.key)
	answer, err := call(ctx, hc, req)
	if err != nil {
		return "", err
	}
	var res struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	json.Unmarshal(answer, &res)
	return res.Data.ID, nil
}

// telnyxEvent is the part of a webhook that the channel reads.
type telnyxEvent struct {
	Data struct {
		ID        string `json:"id"`
		EventType string `json:"event_type"`
		Payload   struct {
			ID   string `json:"id"`
			Type string `json:"type"` // "SMS" or "MMS"
			From struct {
				PhoneNumber string `json:"phone_number"`
			} `json:"from"`
			To []struct {
				PhoneNumber string `json:"phone_number"`
			} `json:"to"`
			Text string `json:"text"`
		} `json:"payload"`
	} `json:"data"`
}

// receive checks the Ed25519 signature of the timestamp, "|" and the
// body, and reads a "message.received" event.
func (p *telnyx) receive(r *http.Request, body []byte, _ string, now time.Time) (Incoming, error) {
	sig, err := base64.StdEncoding.DecodeString(r.Header.Get("telnyx-signature-ed25519"))
	ts := r.Header.Get("telnyx-timestamp")
	if err != nil || len(sig) != ed25519.SignatureSize || ts == "" {
		return Incoming{}, errors.New("telnyx: no signature")
	}
	// The time check is fast: it comes first.
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || now.Sub(time.Unix(sec, 0)).Abs() > telnyxTolerance {
		return Incoming{}, errors.New("telnyx: the timestamp is too old or not valid")
	}
	if !ed25519.Verify(p.public, append([]byte(ts+"|"), body...), sig) {
		return Incoming{}, errors.New("telnyx: the signature is not correct")
	}
	var ev telnyxEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return Incoming{}, err
	}
	pl := ev.Data.Payload
	if ev.Data.EventType != "message.received" {
		return Incoming{}, errIgnore
	}
	in := Incoming{ID: pl.ID, From: pl.From.PhoneNumber, Body: pl.Text}
	if len(pl.To) > 0 {
		in.To = pl.To[0].PhoneNumber
	}
	return in, nil
}
