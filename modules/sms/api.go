package sms

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// maxAnswer is the largest API answer that the channel reads.
const maxAnswer = 64 << 10

// call sends an API request and returns the body of a 2xx answer. For
// any other status, the error has the start of the answer, which tells
// the reason.
//
//   - req: the request, with its headers.
func call(ctx context.Context, hc *http.Client, req *http.Request) ([]byte, error) {
	res, err := hc.Do(req.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("sms: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, fmt.Errorf("sms: %w", err)
	}
	if res.StatusCode/100 != 2 {
		reason := strings.TrimSpace(string(body))
		if len(reason) > 200 {
			reason = reason[:200]
		}
		return nil, fmt.Errorf("sms: the provider answered %s: %s", res.Status, reason)
	}
	return body, nil
}

// apiBase returns the base URL of an account: API, or else the URL of
// the provider.
func apiBase(a Account, real string) string {
	if a.API != "" {
		return strings.TrimSuffix(a.API, "/")
	}
	return real
}
