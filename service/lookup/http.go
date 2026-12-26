package lookup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// httpSource reads a record with GET and writes one with POST, both
// with JSON.
type httpSource struct {
	cfg    SourceConfig
	client *http.Client
}

// newHTTP returns an HTTP source.
func newHTTP(c SourceConfig) *httpSource { return &httpSource{cfg: c, client: http.DefaultClient} }

// maxBody is the largest answer that a source reads.
const maxBody = 1 << 20

// get reads the URL with the key, and returns the record at Root. A 404
// is no record.
func (h *httpSource) get(ctx context.Context, key string) (Record, error) {
	u := strings.ReplaceAll(h.cfg.URL, "{key}", url.QueryEscape(key))
	body, code, err := h.do(ctx, http.MethodGet, u, nil)
	if code == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("the answer is not JSON: %w", err)
	}
	v = at(v, h.cfg.Root)
	if l, ok := v.([]any); ok {
		if len(l) == 0 {
			return nil, nil
		}
		v = l[0]
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, nil
	}
	return flatten(obj, h.cfg.Fields), nil
}

// put sends the record as a JSON object to StoreURL.
func (h *httpSource) put(ctx context.Context, r Record) error {
	if h.cfg.StoreURL == "" {
		return ErrNoStore
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, _, err = h.do(ctx, http.MethodPost, h.cfg.StoreURL, b)
	return err
}

// do sends one request with the headers of the source. It returns the
// body of a 2xx answer, and the status code.
func (h *httpSource) do(ctx context.Context, method, u string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range h.cfg.Headers {
		req.Header.Set(k, v)
	}
	res, err := h.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return nil, res.StatusCode, err
	}
	if res.StatusCode/100 != 2 {
		return nil, res.StatusCode, fmt.Errorf("%s", res.Status)
	}
	return b, res.StatusCode, nil
}

// at returns the value at a dot path, for example "data.0.name"; a
// number is an index of a list. An empty path is v.
func at(v any, path string) any {
	if path == "" {
		return v
	}
	for p := range strings.SplitSeq(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[p]
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

// flatten returns the record of a JSON object. With a field map, each
// field takes the text of its path. Without one, the record has the
// top fields that are text, numbers or booleans.
func flatten(obj map[string]any, fields map[string]string) Record {
	rec := Record{}
	if len(fields) > 0 {
		// The paths become the raw names; mapFields renames them.
		for _, path := range fields {
			if s, ok := text(at(obj, path)); ok {
				rec[path] = s
			}
		}
		return rec
	}
	for k, v := range obj {
		if s, ok := text(v); ok {
			rec[k] = s
		}
	}
	return rec
}

// text returns a JSON scalar as text: a string, a number with no
// exponent, or "1" and "0" for true and false.
func text(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case bool:
		if x {
			return "1", true
		}
		return "0", true
	}
	return "", false
}

// close frees the idle connections.
func (h *httpSource) close() error { h.client.CloseIdleConnections(); return nil }
