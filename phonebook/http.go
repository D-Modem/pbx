package phonebook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
)

// Config is the configuration of the phonebook.
type Config struct {
	// Contacts are the contacts that are not users, for example a
	// supplier or the front desk.
	Contacts []module.Contact `json:"contacts"`
	// NoUsers leaves out the extensions of the store. By default, each
	// extension with a name is a contact.
	NoUsers bool `json:"no_users"`
	// Listen is the address of the HTTP server of the phonebook files,
	// for example ":8089"; empty for no server.
	Listen string `json:"listen"`
	// Allow are the networks that can download the phonebook, for
	// example "192.168.1.0/24". Empty allows the private networks
	// (RFC 1918 and RFC 4193) and the loopback addresses.
	Allow []string `json:"allow"`
	// Title is the title that some phones show; default "Phonebook".
	Title string `json:"title"`
}

// privateNets are the networks that Allow permits when it is empty.
var privateNets = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "fc00::/7", "::1/128"}

// Validate checks the configuration and returns the networks of Allow.
func (c *Config) Validate() ([]netip.Prefix, error) {
	allow := c.Allow
	if len(allow) == 0 {
		allow = privateNets
	}
	var nets []netip.Prefix
	for _, a := range allow {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			return nil, fmt.Errorf("phonebook: allow %q: %w", a, err)
		}
		nets = append(nets, p.Masked())
	}
	if c.Listen != "" {
		if _, _, err := net.SplitHostPort(c.Listen); err != nil {
			return nil, fmt.Errorf("phonebook: listen %q: %w", c.Listen, err)
		}
	}
	return nets, nil
}

// Handler serves the phonebook files at /phonebook/FORMAT, for example
// /phonebook/yealink.xml. The extension is optional. Only the networks
// of allow can download; other addresses get "403 Forbidden".
//
//   - book: returns the phonebook now; it can change after a reload.
//   - allow: the networks that can download.
//   - title: the title that some phones show.
func Handler(book func() *Book, allow []netip.Prefix, title string) http.Handler {
	if title == "" {
		title = "Phonebook"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ap, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !allowed(ap.Addr().Unmap(), allow) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		dir, file := path.Split(r.URL.Path)
		name := strings.TrimSuffix(file, path.Ext(file))
		f, ok := Formats[name]
		if dir != "/phonebook/" || !ok {
			http.NotFound(w, r)
			return
		}
		var buf bytes.Buffer
		if err := f.Write(&buf, book().Contacts(), title); err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", f.ContentType)
		w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodGet {
			_, _ = w.Write(buf.Bytes())
		}
	})
}

// allowed tells if an address is in one of the networks.
func allowed(a netip.Addr, nets []netip.Prefix) bool {
	for _, n := range nets {
		if n.Contains(a) {
			return true
		}
	}
	return false
}

// Serve runs the HTTP server of the phonebook files until ctx ends.
//
//   - cfg: the configuration; cfg.Listen must not be empty.
//   - book: returns the phonebook now.
func Serve(ctx context.Context, cfg *Config, book func() *Book, log *slog.Logger) error {
	allow, err := cfg.Validate()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("phonebook: %w", err)
	}
	srv := &http.Server{Handler: Handler(book, allow, cfg.Title), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Info("phonebook: serving", "addr", ln.Addr().String())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
