package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/D-Modem/pbx/service/dnsprov"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeCA is a small ACME server (RFC 8555). It does not check the
// signatures of the requests. It does the HTTP check on httpPort of
// 127.0.0.1, and the DNS check in zone.
type fakeCA struct {
	t        *testing.T
	srv      *httptest.Server
	httpPort string
	zone     *fakeZone
	caKey    *ecdsa.PrivateKey
	caCert   *x509.Certificate

	mu     sync.Mutex
	thumb  string            // the JWK thumbprint of the account
	authz  map[string]string // name to status
	tokens map[string]string // name to token
	order  string            // the status of the order
	cert   []byte            // the PEM chain
	orders int
}

func newFakeCA(t *testing.T) *fakeCA {
	f := &fakeCA{t: t, authz: map[string]string{}, tokens: map[string]string{}}
	f.caKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Fake CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &f.caKey.PublicKey, f.caKey)
	f.caCert, _ = x509.ParseCertificate(der)
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// jws is a request body.
type jws struct {
	Protected string `json:"protected"`
	Payload   string `json:"payload"`
}

// decode reads the protected header and the payload of a request.
func decode(r *http.Request, payload any) map[string]json.RawMessage {
	var j jws
	json.NewDecoder(r.Body).Decode(&j)
	var hdr map[string]json.RawMessage
	b, _ := base64.RawURLEncoding.DecodeString(j.Protected)
	json.Unmarshal(b, &hdr)
	if payload != nil && j.Payload != "" {
		p, _ := base64.RawURLEncoding.DecodeString(j.Payload)
		json.Unmarshal(p, payload)
	}
	return hdr
}

func (f *fakeCA) serve(w http.ResponseWriter, r *http.Request) {
	u := f.srv.URL
	w.Header().Set("Replay-Nonce", fmt.Sprint("n", time.Now().UnixNano()))
	reply := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	switch {
	case path == "/dir":
		reply(200, map[string]any{"newNonce": u + "/nonce", "newAccount": u + "/acct", "newOrder": u + "/order",
			"revokeCert": u + "/revoke", "keyChange": u + "/key", "meta": map[string]string{"termsOfService": u + "/tos"}})
	case path == "/nonce":
		w.WriteHeader(200)
	case path == "/acct":
		hdr := decode(r, nil)
		var jwk struct{ X, Y string }
		json.Unmarshal(hdr["jwk"], &jwk)
		x, _ := base64.RawURLEncoding.DecodeString(jwk.X)
		y, _ := base64.RawURLEncoding.DecodeString(jwk.Y)
		pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		code := 201
		if f.thumb != "" {
			code = 200 // the account exists
		}
		f.thumb, _ = acme.JWKThumbprint(pub)
		w.Header().Set("Location", u+"/acct/1")
		reply(code, map[string]any{"status": "valid"})
	case path == "/order":
		var req struct {
			Identifiers []struct{ Value string } `json:"identifiers"`
		}
		decode(r, &req)
		f.orders++
		var urls []string
		for _, id := range req.Identifiers {
			f.authz[id.Value] = "pending"
			f.tokens[id.Value] = fmt.Sprint("token", len(f.tokens))
			urls = append(urls, u+"/authz/"+id.Value)
		}
		f.order = "pending"
		w.Header().Set("Location", u+"/order/1")
		reply(201, f.orderJSON(urls))
	case strings.HasPrefix(path, "/authz/"):
		name := strings.TrimPrefix(path, "/authz/")
		tok := f.tokens[name]
		reply(200, map[string]any{"status": f.authz[name], "identifier": map[string]string{"type": "dns", "value": name},
			"challenges": []map[string]string{
				{"type": "http-01", "url": u + "/chal/http/" + name, "token": tok, "status": "pending"},
				{"type": "dns-01", "url": u + "/chal/dns/" + name, "token": tok, "status": "pending"},
			}})
	case strings.HasPrefix(path, "/chal/"):
		kind, name, _ := strings.Cut(strings.TrimPrefix(path, "/chal/"), "/")
		keyAuth := f.tokens[name] + "." + f.thumb
		ok := false
		if kind == "http" {
			f.mu.Unlock()
			res, err := http.Get("http://127.0.0.1:" + f.httpPort + "/.well-known/acme-challenge/" + f.tokens[name])
			f.mu.Lock()
			if err == nil {
				b, _ := io.ReadAll(res.Body)
				res.Body.Close()
				ok = string(b) == keyAuth
			}
		} else {
			sum := sha256.Sum256([]byte(keyAuth))
			ok = f.zone.txt("_acme-challenge."+name) == base64.RawURLEncoding.EncodeToString(sum[:])
		}
		status := "invalid"
		if ok {
			status = "valid"
		}
		f.authz[name] = status
		all := true
		for _, s := range f.authz {
			all = all && s == "valid"
		}
		if all {
			f.order = "ready"
		}
		reply(200, map[string]string{"type": kind + "-01", "url": u + path, "token": f.tokens[name], "status": status})
	case path == "/order/1":
		reply(200, f.orderJSON(nil))
	case path == "/finalize":
		var req struct{ CSR string }
		decode(r, &req)
		der, _ := base64.RawURLEncoding.DecodeString(req.CSR)
		csr, err := x509.ParseCertificateRequest(der)
		if err != nil {
			reply(400, map[string]string{"type": "urn:ietf:params:acme:error:badCSR"})
			return
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: csr.Subject, DNSNames: csr.DNSNames,
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour),
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		leaf, _ := x509.CreateCertificate(rand.Reader, tmpl, f.caCert, csr.PublicKey, f.caKey)
		f.cert = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf}),
			pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.caCert.Raw})...)
		f.order = "valid"
		w.Header().Set("Location", u+"/order/1")
		reply(200, f.orderJSON(nil))
	case path == "/cert/1":
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		w.Write(f.cert)
	default:
		reply(404, map[string]string{"type": "urn:ietf:params:acme:error:malformed"})
	}
}

// orderJSON is the order object. f.mu is held.
func (f *fakeCA) orderJSON(authz []string) map[string]any {
	o := map[string]any{"status": f.order, "finalize": f.srv.URL + "/finalize",
		"identifiers": []map[string]string{}}
	if authz == nil {
		for name := range f.authz {
			authz = append(authz, f.srv.URL+"/authz/"+name)
		}
	}
	o["authorizations"] = authz
	if f.order == "valid" {
		o["certificate"] = f.srv.URL + "/cert/1"
	}
	return o
}

// fakeZone is a dnsprov.Zone that keeps the TXT records.
type fakeZone struct {
	mu  sync.Mutex
	rec map[string]string
}

func (z *fakeZone) SetRecords(_ context.Context, name, rtype string, values []string, _ int) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.rec[name] = values[0]
	return nil
}

func (z *fakeZone) DeleteRecords(_ context.Context, name, _ string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	delete(z.rec, name)
	return nil
}

func (z *fakeZone) txt(name string) string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.rec[name]
}

// freePort returns a TCP port on 127.0.0.1 that is free now.
func freePort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	return p
}

func TestObtainHTTP(t *testing.T) {
	ca := newFakeCA(t)
	ca.httpPort = freePort(t)
	dir := t.TempDir()
	cfg := Config{Names: []string{"pbx.example.net", "sip.example.net"}, Directory: ca.srv.URL + "/dir",
		HTTPAddr: "127.0.0.1:" + ca.httpPort, Dir: dir, Email: "admin@example.net"}
	m, err := New(cfg, nil, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.GetCertificate(nil); err == nil || !m.due() {
		t.Fatal("a certificate before Obtain")
	}
	if err := m.Obtain(context.Background()); err != nil {
		t.Fatal(err)
	}
	c, err := m.GetCertificate(&tls.ClientHelloInfo{ServerName: "pbx.example.net"})
	if err != nil || c.Leaf.DNSNames[1] != "sip.example.net" || len(c.Certificate) != 2 || m.due() {
		t.Fatalf("certificate %v, %v", c, err)
	}
	// The HTTP check listens only while it runs.
	if conn, err := net.Dial("tcp", cfg.HTTPAddr); err == nil {
		conn.Close()
		t.Error("the HTTP check still listens")
	}
	// A new Manager loads the saved certificate and the account.
	m2, err := New(cfg, nil, quiet)
	if err != nil || m2.due() {
		t.Fatalf("the saved certificate did not load: %v", err)
	}
	// 30 days before the end, the certificate is due.
	m2.now = func() time.Time { return time.Now().Add(61 * 24 * time.Hour) }
	if !m2.due() {
		t.Error("not due 29 days before the end")
	}
	if err := m2.Obtain(context.Background()); err != nil || ca.orders != 2 {
		t.Errorf("renewal: %v, %d orders", err, ca.orders)
	}
	// Other names: the saved certificate does not load.
	cfg.Names = []string{"other.example.net"}
	if m3, _ := New(cfg, nil, quiet); !m3.due() {
		t.Error("a certificate for other names loaded")
	}
}

func TestObtainDNS(t *testing.T) {
	ca := newFakeCA(t)
	ca.zone = &fakeZone{rec: map[string]string{}}
	cfg := Config{Names: []string{"pbx.example.net"}, Directory: ca.srv.URL + "/dir", Dir: t.TempDir(),
		Challenge: "dns", DNSProvider: "z"}
	m, err := New(cfg, dnsprov.Set{"z": ca.zone}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	m.wait = 0
	if err := m.Obtain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.GetCertificate(nil); err != nil {
		t.Error(err)
	}
	if ca.zone.txt("_acme-challenge.pbx.example.net") != "" {
		t.Error("the TXT record stays after the check")
	}
}

func TestConfig(t *testing.T) {
	for _, bad := range []Config{
		{},
		{Names: []string{"a b"}},
		{Names: []string{"x.net"}, Directory: "nowhere"},
		{Names: []string{"x.net"}, Challenge: "tls"},
		{Names: []string{"x.net"}, Challenge: "dns", DNSProvider: "none"},
		{Names: []string{"x.net"}, EABKeyID: "k"},
	} {
		if _, err := New(bad, nil, quiet); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
	m, err := New(Config{Names: []string{"x.net"}, Directory: "zerossl", Dir: t.TempDir()}, nil, quiet)
	if err != nil || m.dirURL != directories["zerossl"] {
		t.Errorf("zerossl: %v %v", m, err)
	}
}
