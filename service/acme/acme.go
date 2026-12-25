// Package acme gets and renews TLS certificates from an ACME
// certificate authority (RFC 8555), for example Let's Encrypt or
// ZeroSSL. It proves control of each name with an HTTP check (http-01)
// on port 80, or with a DNS check (dns-01) through a provider of
// service/dnsprov. The web GUI, the provisioning server and the SIP
// WebSocket sockets use the certificate through GetCertificate.
package acme

import (
	"cmp"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/D-Modem/pbx/service/dnsprov"
)

// Config is the "acme" object of the configuration file.
type Config struct {
	// Names are the host names of the certificate, for example
	// ["pbx.example.net"]. The first name is the subject.
	Names []string `json:"names"`
	// Email is the contact of the account at the authority; optional.
	Email string `json:"email"`
	// Directory is the directory URL of the authority, or one of
	// "letsencrypt" (the default), "letsencrypt-staging" and "zerossl".
	Directory string `json:"directory"`
	// EABKeyID and EABHMAC are the external account binding of
	// authorities that need one (ZeroSSL). EABHMAC is base64url.
	EABKeyID string `json:"eab_key_id"`
	EABHMAC  string `json:"eab_hmac"`
	// Challenge is "http" (the default) or "dns".
	Challenge string `json:"challenge"`
	// HTTPAddr is the listen address of the HTTP check; default ":80".
	// D-PBX listens only while a check runs.
	HTTPAddr string `json:"http_addr"`
	// DNSProvider is the name of a provider in "dns.providers", for
	// the DNS check.
	DNSProvider string `json:"dns_provider"`
	// DNSWait is the seconds to wait after D-PBX sets the TXT record,
	// so that all name servers of the zone have it; default 30.
	DNSWait int `json:"dns_wait"`
	// Dir is the folder of the account key and the certificate;
	// default "acme".
	Dir string `json:"dir"`
	// RenewDays is the number of days before the end of the
	// certificate that D-PBX renews it; default 30.
	RenewDays int `json:"renew_days"`
}

// directories are the known authorities.
var directories = map[string]string{
	"letsencrypt":         "https://acme-v02.api.letsencrypt.org/directory",
	"letsencrypt-staging": "https://acme-staging-v02.api.letsencrypt.org/directory",
	"zerossl":             "https://acme.zerossl.com/v2/DV90",
}

// The files in Config.Dir.
const (
	accountFile = "account.key"
	certFile    = "cert.pem" // the chain, the leaf first
	keyFile     = "key.pem"
)

// Manager keeps a valid certificate.
type Manager struct {
	cfg    Config
	dirURL string
	zone   dnsprov.Zone // for the DNS check; nil for the HTTP check
	log    *slog.Logger
	wait   time.Duration
	renew  time.Duration

	cert atomic.Pointer[tls.Certificate]

	mu     sync.Mutex
	tokens map[string]string // the HTTP check: path to key authorization
	now    func() time.Time  // tests replace it
}

// New checks the configuration and loads the certificate of an earlier
// run, if Dir has one.
//
//   - provs: the DNS providers, for the DNS check.
func New(cfg Config, provs dnsprov.Set, log *slog.Logger) (*Manager, error) {
	if len(cfg.Names) == 0 {
		return nil, errors.New("acme: no names")
	}
	for _, n := range cfg.Names {
		if n == "" || strings.ContainsAny(n, " /:") {
			return nil, fmt.Errorf("acme: name %q is not a host name", n)
		}
	}
	m := &Manager{cfg: cfg, log: log, tokens: map[string]string{}, now: time.Now,
		wait:  time.Duration(cmp.Or(cfg.DNSWait, 30)) * time.Second,
		renew: time.Duration(cmp.Or(cfg.RenewDays, 30)) * 24 * time.Hour}
	m.cfg.Dir = cmp.Or(cfg.Dir, "acme")
	m.cfg.HTTPAddr = cmp.Or(cfg.HTTPAddr, ":80")
	m.dirURL = cmp.Or(cfg.Directory, "letsencrypt")
	if u, ok := directories[m.dirURL]; ok {
		m.dirURL = u
	} else if !strings.HasPrefix(m.dirURL, "https://") && !strings.HasPrefix(m.dirURL, "http://") {
		return nil, fmt.Errorf("acme: directory %q is not a URL or one of letsencrypt, letsencrypt-staging, zerossl", cfg.Directory)
	}
	if (cfg.EABKeyID == "") != (cfg.EABHMAC == "") {
		return nil, errors.New("acme: eab_key_id and eab_hmac go together")
	}
	switch cfg.Challenge {
	case "", "http":
	case "dns":
		p, ok := provs[cfg.DNSProvider]
		if !ok {
			return nil, fmt.Errorf("acme: dns_provider %q is not in dns.providers", cfg.DNSProvider)
		}
		if m.zone, ok = p.(dnsprov.Zone); !ok {
			return nil, fmt.Errorf("acme: provider %q cannot set TXT records", cfg.DNSProvider)
		}
	default:
		return nil, fmt.Errorf("acme: challenge %q is not http or dns", cfg.Challenge)
	}
	if c, err := m.loadCert(); err == nil {
		m.cert.Store(c)
	}
	return m, nil
}

// GetCertificate gives the certificate to a TLS server
// (tls.Config.GetCertificate).
func (m *Manager) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	if c := m.cert.Load(); c != nil {
		return c, nil
	}
	return nil, errors.New("acme: no certificate yet")
}

// Leaf returns the certificate, for the health checks; nil before the
// first one.
func (m *Manager) Leaf() *x509.Certificate {
	if c := m.cert.Load(); c != nil {
		return c.Leaf
	}
	return nil
}

// TLSConfig returns a server configuration with the certificate.
func (m *Manager) TLSConfig() *tls.Config {
	return &tls.Config{GetCertificate: m.GetCertificate, MinVersion: tls.VersionTLS12}
}

// loadCert reads the certificate and its key from Dir.
func (m *Manager) loadCert() (*tls.Certificate, error) {
	c, err := tls.LoadX509KeyPair(filepath.Join(m.cfg.Dir, certFile), filepath.Join(m.cfg.Dir, keyFile))
	if err != nil {
		return nil, err
	}
	if !slices.Equal(c.Leaf.DNSNames, m.cfg.Names) {
		return nil, errors.New("acme: the names of the certificate changed")
	}
	return &c, nil
}

// due tells if the certificate needs a renewal: no certificate, or one
// that ends in less than RenewDays.
func (m *Manager) due() bool {
	c := m.cert.Load()
	return c == nil || c.Leaf == nil || m.now().Add(m.renew).After(c.Leaf.NotAfter)
}

// Run gets a certificate if there is none or it ends soon, and then
// looks again each 12 hours, until ctx ends. After a failure it tries
// again after 1 hour.
func (m *Manager) Run(ctx context.Context) {
	for {
		wait := 12 * time.Hour
		if m.due() {
			if err := m.Obtain(ctx); err != nil {
				m.log.Error("acme: no certificate", "names", m.cfg.Names, "err", err)
				wait = time.Hour
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// client returns an ACME client with the account key, and registers the
// account if it is new.
func (m *Manager) client(ctx context.Context) (*acme.Client, error) {
	key, err := m.accountKey()
	if err != nil {
		return nil, err
	}
	cl := &acme.Client{Key: key, DirectoryURL: m.dirURL, UserAgent: "D-PBX"}
	acct := &acme.Account{}
	if m.cfg.Email != "" {
		acct.Contact = []string{"mailto:" + m.cfg.Email}
	}
	if m.cfg.EABKeyID != "" {
		hmac, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(m.cfg.EABHMAC, "="))
		if err != nil {
			return nil, fmt.Errorf("acme: eab_hmac: %w", err)
		}
		acct.ExternalAccountBinding = &acme.ExternalAccountBinding{KID: m.cfg.EABKeyID, Key: hmac}
	}
	if _, err := cl.Register(ctx, acct, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, fmt.Errorf("acme: account: %w", err)
	}
	return cl, nil
}

// accountKey reads the account key from Dir, or makes a new one.
func (m *Manager) accountKey() (crypto.Signer, error) {
	path := filepath.Join(m.cfg.Dir, accountFile)
	if b, err := os.ReadFile(path); err == nil {
		if blk, _ := pem.Decode(b); blk != nil {
			return x509.ParseECPrivateKey(blk.Bytes)
		}
		return nil, fmt.Errorf("acme: %s is not a PEM key", path)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := writeFile(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})); err != nil {
		return nil, err
	}
	return key, nil
}

// writeFile writes a private file, through a temporary file, so that a
// crash leaves the old file or the new file.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Obtain gets a new certificate: an order for the names, a check for
// each name, and the certificate for a new key. It saves the
// certificate in Dir.
func (m *Manager) Obtain(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cl, err := m.client(ctx)
	if err != nil {
		return err
	}
	order, err := cl.AuthorizeOrder(ctx, acme.DomainIDs(m.cfg.Names...))
	if err != nil {
		return fmt.Errorf("acme: order: %w", err)
	}
	if order.Status == acme.StatusPending {
		stop, err := m.startHTTP()
		if err != nil {
			return err
		}
		defer stop()
		for _, u := range order.AuthzURLs {
			if err := m.authorize(ctx, cl, u); err != nil {
				return err
			}
		}
		if order, err = cl.WaitOrder(ctx, order.URI); err != nil {
			return fmt.Errorf("acme: order: %w", err)
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: m.cfg.Names[0]}, DNSNames: m.cfg.Names,
	}, key)
	if err != nil {
		return err
	}
	der, _, err := cl.CreateOrderCert(ctx, order.FinalizeURL, csr, true)
	if err != nil {
		return fmt.Errorf("acme: certificate: %w", err)
	}
	return m.save(der, key)
}

// save stores a new certificate chain and its key in Dir and in memory.
func (m *Manager) save(der [][]byte, key *ecdsa.PrivateKey) error {
	var chain []byte
	for _, d := range der {
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d})...)
	}
	kd, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd})
	c, err := tls.X509KeyPair(chain, keyPEM)
	if err != nil {
		return fmt.Errorf("acme: the new certificate: %w", err)
	}
	if err := writeFile(filepath.Join(m.cfg.Dir, keyFile), keyPEM); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(m.cfg.Dir, certFile), chain); err != nil {
		return err
	}
	m.cert.Store(&c)
	m.log.Info("acme: new certificate", "names", m.cfg.Names, "until", c.Leaf.NotAfter)
	return nil
}

// authorize does the check of one authorization.
func (m *Manager) authorize(ctx context.Context, cl *acme.Client, url string) error {
	z, err := cl.GetAuthorization(ctx, url)
	if err != nil {
		return fmt.Errorf("acme: authorization: %w", err)
	}
	if z.Status == acme.StatusValid {
		return nil
	}
	want := "http-01"
	if m.zone != nil {
		want = "dns-01"
	}
	var chal *acme.Challenge
	for _, c := range z.Challenges {
		if c.Type == want {
			chal = c
		}
	}
	if chal == nil {
		return fmt.Errorf("acme: %s: the authority offers no %s check", z.Identifier.Value, want)
	}
	if m.zone != nil {
		rec, err := cl.DNS01ChallengeRecord(chal.Token)
		if err != nil {
			return err
		}
		name := "_acme-challenge." + strings.TrimPrefix(z.Identifier.Value, "*.")
		if err := m.zone.SetRecords(ctx, name, "TXT", []string{rec}, 60); err != nil {
			return fmt.Errorf("acme: TXT record %s: %w", name, err)
		}
		defer m.zone.DeleteRecords(context.WithoutCancel(ctx), name, "TXT")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.wait):
		}
	} else {
		res, err := cl.HTTP01ChallengeResponse(chal.Token)
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.tokens[cl.HTTP01ChallengePath(chal.Token)] = res
		m.mu.Unlock()
	}
	if _, err := cl.Accept(ctx, chal); err != nil {
		return fmt.Errorf("acme: %s: %w", z.Identifier.Value, err)
	}
	if _, err := cl.WaitAuthorization(ctx, z.URI); err != nil {
		return fmt.Errorf("acme: %s: %w", z.Identifier.Value, err)
	}
	return nil
}

// ServeHTTP answers the HTTP checks at /.well-known/acme-challenge/.
// Other paths get 404.
func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	res, ok := m.tokens[r.URL.Path]
	m.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Write([]byte(res))
}

// startHTTP listens on HTTPAddr for the HTTP checks. It returns a
// function that stops the server. For the DNS check it does nothing.
func (m *Manager) startHTTP() (stop func(), err error) {
	if m.zone != nil {
		return func() {}, nil
	}
	ln, err := net.Listen("tcp", m.cfg.HTTPAddr)
	if err != nil {
		return nil, fmt.Errorf("acme: the HTTP check needs %s: %w", m.cfg.HTTPAddr, err)
	}
	srv := &http.Server{Handler: m, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	return func() {
		srv.Close()
		m.mu.Lock()
		clear(m.tokens)
		m.mu.Unlock()
	}, nil
}
