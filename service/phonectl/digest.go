package phonectl

import (
	"bytes"
	"crypto/md5" //nolint:gosec // HTTP digest of the phones (RFC 2617)
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// doDigest sends a request. If the server asks for a digest log-in
// (401 with WWW-Authenticate: Digest), it sends the request again with
// the answer (RFC 2617, MD5, qop "auth").
//
//   - req: the request; its body is read once and kept for the second try.
//   - user, password: the log-in.
func doDigest(c *http.Client, req *http.Request, user, password string) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		body = b
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	res, err := c.Do(req)
	if err != nil || res.StatusCode != http.StatusUnauthorized {
		return res, err
	}
	chal := res.Header.Get("WWW-Authenticate")
	res.Body.Close()
	if !strings.HasPrefix(strings.ToLower(chal), "digest ") {
		return nil, fmt.Errorf("401 with no digest challenge")
	}
	p := parseChallenge(chal[len("digest "):])
	retry := req.Clone(req.Context())
	retry.Body = io.NopCloser(bytes.NewReader(body))
	retry.Header.Set("Authorization", digestAnswer(p, req.Method, req.URL.RequestURI(), user, password))
	return c.Do(retry)
}

// parseChallenge reads the parameters of a digest challenge, for
// example realm="x", nonce="y", qop="auth".
func parseChallenge(s string) map[string]string {
	out := map[string]string{}
	for s != "" {
		s = strings.TrimLeft(s, " ,")
		k, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		var v string
		if strings.HasPrefix(rest, `"`) {
			end := strings.IndexByte(rest[1:], '"')
			if end < 0 {
				break
			}
			v, s = rest[1:end+1], rest[end+2:]
		} else {
			v, s, _ = strings.Cut(rest, ",")
		}
		out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	return out
}

// md5hex returns the MD5 of s in hex.
func md5hex(s string) string {
	h := md5.Sum([]byte(s)) //nolint:gosec // RFC 2617
	return hex.EncodeToString(h[:])
}

// digestAnswer returns the Authorization header of a challenge.
func digestAnswer(p map[string]string, method, uri, user, password string) string {
	ha1 := md5hex(user + ":" + p["realm"] + ":" + password)
	ha2 := md5hex(method + ":" + uri)
	h := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s"`, user, p["realm"], p["nonce"], uri)
	if strings.Contains(p["qop"], "auth") {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		cnonce, nc := hex.EncodeToString(b), "00000001"
		resp := md5hex(ha1 + ":" + p["nonce"] + ":" + nc + ":" + cnonce + ":auth:" + ha2)
		h += fmt.Sprintf(`, qop=auth, nc=%s, cnonce="%s", response="%s"`, nc, cnonce, resp)
	} else {
		h += fmt.Sprintf(`, response="%s"`, md5hex(ha1+":"+p["nonce"]+":"+ha2))
	}
	if o := p["opaque"]; o != "" {
		h += fmt.Sprintf(`, opaque="%s"`, o)
	}
	return h + ", algorithm=MD5"
}
