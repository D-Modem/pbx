package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/ldapdir"
	"github.com/D-Modem/pbx/system/store"
)

// The steps of the setup wizard, in order.
var setupSteps = []struct{ ID, Title string }{
	{"admin", "Administrator"},
	{"hardware", "Telephony cards"},
	{"data", "Database and directory"},
	{"user", "First user"},
	{"finish", "Finish"},
}

// Span is one span of a DAHDI card, as dahdi_scan tells it.
type Span struct {
	Number      int
	Description string
	Type        string   // for example "digital-E1" or "analog"
	Alarms      string   // "OK", "RED", "UNCONFIGURED"
	BaseChan    int      // the DAHDI channel number of the first channel
	Channels    int      // the number of channels
	Ports       []string // the ports of an analog span, for example "1,FXS"
}

// Digital tells if the span is an E1, T1, J1 or basic rate line.
func (s Span) Digital() bool { return strings.HasPrefix(s.Type, "digital") }

// ISDNType returns "bri" for a basic rate span and "pri" for the others.
func (s Span) ISDNType() string {
	if s.Channels == 3 || strings.Contains(s.Type, "BRI") {
		return "bri"
	}
	return "pri"
}

// Law returns the G.711 law of the span: "ulaw" for T1 and J1, else
// "alaw".
func (s Span) Law() string {
	if strings.HasSuffix(s.Type, "T1") || strings.HasSuffix(s.Type, "J1") {
		return "ulaw"
	}
	return "alaw"
}

// SetupSpan is a span that the wizard gives to the ISDN channel.
type SetupSpan struct {
	Span    int
	Name    string // the name of the span in "isdn"
	Type    string // "pri" or "bri"
	Side    string // "user" or "network"
	Law     string
	Channel int // the DAHDI channel number of timeslot 1
}

// SetupResult is what the wizard collected. SetupDeps.Finish applies it.
type SetupResult struct {
	AdminUser    string
	PasswordHash string
	// EchoCanceller is the software echo canceller of the DAHDI
	// channels: "oslec", "mg2" or "none". Empty: no cards, no change.
	EchoCanceller string
	ISDN          []SetupSpan
	Database, DSN string
	// LDAP is the directory; nil for none.
	LDAP *ldapdir.Config
	// User is the first extension; nil for none.
	User *store.Extension
}

// SetupDeps are what the wizard uses from the rest of D-PBX.
type SetupDeps interface {
	// Spans returns the spans of the DAHDI cards; none if the machine
	// has no cards or no DAHDI.
	Spans(ctx context.Context) ([]Span, error)
	// FetchFirmware downloads the firmware of the cards and returns the
	// output of the download.
	FetchFirmware(ctx context.Context) (string, error)
	// TestDatabase opens a database and closes it again.
	TestDatabase(ctx context.Context, database, dsn string) error
	// TestDirectory reads the users of a directory and returns a short
	// result.
	TestDirectory(ctx context.Context, c ldapdir.Config) (string, error)
	// Finish applies the result: the database, the first user, the
	// cards and the configuration file.
	Finish(ctx context.Context, r SetupResult) error
}

// Setup is the first-run wizard of the web GUI. It runs before the GUI,
// while the configuration has no administrator password. Only a person
// who knows the setup code can use it. The console of the machine and
// the log show the code.
type Setup struct {
	secure bool
	code   string
	deps   SetupDeps
	log    *slog.Logger
	page   *template.Template
	ban    *guard.Banlist
	done   chan struct{} // closed after a good Finish

	mu      sync.Mutex
	session string // the token of the cookie; empty before the code
	csrf    string
	r       SetupResult
	spans   []Span
	ldapOn  bool
	ldap    ldapdir.Config
	userOn  bool
	user    store.Extension
	reached int // the index of the last step that the person can open
}

// setupCookie is the name of the cookie of the wizard.
const setupCookie = "dpbx_setup"

// NewSetup makes the wizard.
//
//   - secure: set the Secure flag on the cookie.
//   - code: the setup code that the person must type.
//   - deps: the rest of D-PBX.
//   - log: the logger; nil for the default.
func NewSetup(secure bool, code string, deps SetupDeps, log *slog.Logger) (*Setup, error) {
	if log == nil {
		log = slog.Default()
	}
	t, err := template.New("layout.html").Funcs(template.FuncMap{
		"inc": func(i int) int { return i + 1 },
		"add": func(a, b int) int { return a + b },
		"sub": func(a, b int) int { return a - b }}).
		ParseFS(templateFS, "templates/layout.html", "templates/setup.html")
	if err != nil {
		return nil, fmt.Errorf("web: template setup: %w", err)
	}
	s := &Setup{secure: secure, code: code, deps: deps, log: log, page: t,
		ban:  guard.NewBanlist(5, 10*time.Minute, time.Hour, nil),
		done: make(chan struct{})}
	s.r.AdminUser = "admin"
	s.r.Database, s.r.DSN = "sqlite", "/var/lib/dpbx/dpbx.db"
	s.r.EchoCanceller = "oslec"
	s.ldap = ldapdir.Config{LoginAttribute: "sAMAccountName", NumberAttribute: "ipPhone"}
	s.userOn = true
	s.user = store.Extension{Number: "100", Enabled: true, SIPSecret: randomSecret()}
	return s, nil
}

// randomSecret returns a random SIP password of 16 characters.
func randomSecret() string {
	b := make([]byte, 12)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Serve serves the wizard on l until the person finishes it (nil) or
// ctx ends (the error of ctx).
//
//   - ctx: the life of the wizard.
//   - l: the listener, usually on the address of the web GUI.
func (s *Setup) Serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(l)
	var err error
	select {
	case <-s.done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(sctx) // after the last page has gone out
	return err
}

// Done is closed when the person has finished the wizard.
func (s *Setup) Done() <-chan struct{} { return s.done }

// setupPage is the data of the template of the wizard.
type setupPage struct {
	page
	Step   string
	Index  int
	Steps  []struct{ ID, Title string }
	R      SetupResult
	Spans  []Span
	ISDN   map[int]SetupSpan
	LDAPOn bool
	LDAP   ldapdir.Config
	UserOn bool
	U      store.Extension
	Output string // the output of the firmware download
	Done   bool
}

// ServeHTTP serves the wizard: the code page, then the steps.
func (s *Setup) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; form-action 'self'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.URL.Path, "/static/") {
		static, _ := fs.Sub(staticFS, "static")
		http.StripPrefix("/static/", http.FileServerFS(static)).ServeHTTP(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done: // the GUI starts soon
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	default:
	}
	if !s.authorized(r) {
		s.codePage(w, r)
		return
	}
	step := strings.TrimPrefix(r.URL.Path, "/setup/")
	idx := -1
	for i, st := range setupSteps {
		if st.ID == step {
			idx = i
		}
	}
	if idx < 0 || idx > s.reached {
		http.Redirect(w, r, "/setup/"+setupSteps[s.reached].ID, http.StatusSeeOther)
		return
	}
	p := s.pageOf(idx)
	if r.Method == http.MethodPost {
		if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(s.csrf)) != 1 {
			http.Error(w, "bad CSRF token", http.StatusForbidden)
			return
		}
		next, err := s.post(r.Context(), r, idx, &p)
		if err != nil {
			p = s.pageOf(idx)
			p.Error = err.Error()
		} else if p.Done {
			s.render(w, p)
			close(s.done)
			return
		} else if next != idx {
			s.reached = max(s.reached, next)
			http.Redirect(w, r, "/setup/"+setupSteps[next].ID, http.StatusSeeOther)
			return
		} else {
			out, notice := p.Output, p.Notice
			p = s.pageOf(idx)
			p.Output, p.Notice = out, notice
		}
	}
	s.render(w, p)
}

// authorized tells if the request has the cookie of the wizard.
func (s *Setup) authorized(r *http.Request) bool {
	c, err := r.Cookie(setupCookie)
	return err == nil && s.session != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.session)) == 1
}

// codePage asks for the setup code and starts the session of the wizard
// when the code is right. A new session ends the session before.
func (s *Setup) codePage(w http.ResponseWriter, r *http.Request) {
	p := setupPage{page: page{Title: "Setup"}, Step: "code", Steps: setupSteps}
	if r.Method == http.MethodPost && r.URL.Path == "/setup/code" {
		ip := clientIP(r)
		// The dash and the spaces are optional.
		code := strings.NewReplacer(" ", "", "-", "").Replace(strings.ToUpper(r.PostFormValue("code")))
		want := strings.ReplaceAll(s.code, "-", "")
		switch {
		case s.ban.Banned(ip):
			p.Error = "Too many wrong codes. Try again later."
		case subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1:
			s.ban.Success(ip)
			s.session, s.csrf = randomSecret()+randomSecret(), randomSecret()
			http.SetCookie(w, &http.Cookie{Name: setupCookie, Value: s.session, Path: "/",
				HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode})
			s.log.Info("web: setup wizard opened", "ip", ip)
			http.Redirect(w, r, "/setup/"+setupSteps[s.reached].ID, http.StatusSeeOther)
			return
		default:
			s.ban.Fail(ip)
			s.log.Warn("web: wrong setup code", "ip", ip)
			p.Error = "The setup code is not correct."
		}
	}
	s.render(w, p)
}

// pageOf returns the page of a step with the values collected so far.
func (s *Setup) pageOf(idx int) setupPage {
	p := setupPage{page: page{Title: "Setup", CSRF: s.csrf}, Step: setupSteps[idx].ID, Index: idx,
		Steps: setupSteps, R: s.r, Spans: s.spans, ISDN: map[int]SetupSpan{},
		LDAPOn: s.ldapOn, LDAP: s.ldap, UserOn: s.userOn, U: s.user}
	for _, sp := range s.r.ISDN {
		p.ISDN[sp.Span] = sp
	}
	return p
}

// render writes a page of the wizard.
func (s *Setup) render(w http.ResponseWriter, p setupPage) {
	var buf bytes.Buffer
	if err := s.page.Execute(&buf, p); err != nil {
		s.log.Error("web: render setup", "err", err)
		http.Error(w, "the page failed", http.StatusInternalServerError)
		return
	}
	writePage(w, &buf)
}

// userName is a valid administrator user name.
var userName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// post reads the form of a step and returns the step to show next. The
// action "back" goes back with no check; other actions stay on the step.
//
//   - ctx: the request context.
//   - r: the request.
//   - idx: the index of the step.
//   - p: the page; post sets Output, Notice and Done.
func (s *Setup) post(ctx context.Context, r *http.Request, idx int, p *setupPage) (int, error) {
	action := r.PostFormValue("action")
	if action == "back" {
		return max(idx-1, 0), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	switch setupSteps[idx].ID {
	case "admin":
		user, pw := strings.TrimSpace(r.PostFormValue("user")), r.PostFormValue("password")
		switch {
		case !userName.MatchString(user):
			return idx, errors.New("The user name must have 1 to 64 letters, digits, dots, dashes or underscores.")
		case len(pw) < 10:
			return idx, errors.New("The password must have 10 characters or more.")
		case pw != r.PostFormValue("password2"):
			return idx, errors.New("The two passwords are not the same.")
		}
		h, err := HashPassword(pw)
		if err != nil {
			return idx, err
		}
		s.r.AdminUser, s.r.PasswordHash = user, h
		// Find the cards now, for the next step.
		if s.spans, err = s.deps.Spans(ctx); err != nil {
			s.log.Warn("web: setup: DAHDI cards", "err", err)
		}
	case "hardware":
		if action == "rescan" || action == "firmware" {
			if action == "firmware" {
				out, err := s.deps.FetchFirmware(ctx)
				p.Output = out
				if err != nil {
					return idx, fmt.Errorf("The firmware download failed: %v", err)
				}
				p.Notice = "The firmware is downloaded. Rescan after the drivers load it."
			}
			var err error
			s.spans, err = s.deps.Spans(ctx)
			return idx, err
		}
		s.r.ISDN = nil
		if len(s.spans) == 0 {
			s.r.EchoCanceller = ""
			break
		}
		switch ec := r.PostFormValue("echo"); ec {
		case "oslec", "mg2", "none":
			s.r.EchoCanceller = ec
		default:
			return idx, errors.New("Select an echo canceller.")
		}
		for _, sp := range s.spans {
			n := strconv.Itoa(sp.Number)
			if !sp.Digital() || r.PostFormValue("isdn"+n) == "" {
				continue
			}
			side := r.PostFormValue("side" + n)
			if side != "network" {
				side = "user"
			}
			s.r.ISDN = append(s.r.ISDN, SetupSpan{Span: sp.Number, Name: "span" + n, Type: sp.ISDNType(),
				Side: side, Law: sp.Law(), Channel: sp.BaseChan})
		}
	case "data":
		db, dsn := r.PostFormValue("database"), strings.TrimSpace(r.PostFormValue("dsn"))
		if _, err := store.LookupDialect(db); err != nil || dsn == "" {
			return idx, errors.New("Select a database and type its data source name.")
		}
		s.r.Database, s.r.DSN = db, dsn
		s.ldapOn = r.PostFormValue("ldap") != ""
		s.ldap.URL = strings.TrimSpace(r.PostFormValue("url"))
		s.ldap.StartTLS = r.PostFormValue("starttls") != ""
		s.ldap.BindDN = strings.TrimSpace(r.PostFormValue("bind_dn"))
		if pw := r.PostFormValue("bind_password"); pw != "" {
			s.ldap.BindPassword = pw // empty keeps the password from before
		}
		s.ldap.BaseDN = strings.TrimSpace(r.PostFormValue("base_dn"))
		s.ldap.LoginAttribute = strings.TrimSpace(r.PostFormValue("login_attribute"))
		s.ldap.NumberAttribute = strings.TrimSpace(r.PostFormValue("number_attribute"))
		s.ldap.AdminGroup = strings.TrimSpace(r.PostFormValue("admin_group"))
		s.ldap.Voicemail = r.PostFormValue("voicemail") != ""
		if s.ldapOn || action == "test-ldap" {
			if _, err := ldapdir.New(s.ldap); err != nil {
				return idx, err
			}
		}
		switch action {
		case "test-db":
			if err := s.deps.TestDatabase(ctx, db, dsn); err != nil {
				return idx, fmt.Errorf("The database test failed: %v", err)
			}
			p.Notice = "The connection to the database is good."
			return idx, nil
		case "test-ldap":
			res, err := s.deps.TestDirectory(ctx, s.ldap)
			if err != nil {
				return idx, fmt.Errorf("The directory test failed: %v", err)
			}
			p.Notice = res
			return idx, nil
		}
		s.r.LDAP = nil
		if s.ldapOn {
			c := s.ldap
			s.r.LDAP = &c
		}
	case "user":
		s.userOn = r.PostFormValue("add") != ""
		u := store.Extension{Number: strings.TrimSpace(r.PostFormValue("number")),
			Name: strings.TrimSpace(r.PostFormValue("name")), SIPSecret: r.PostFormValue("secret"),
			PIN: strings.TrimSpace(r.PostFormValue("pin")), Enabled: true}
		u.SIPUser = u.Number
		s.user = u
		s.r.User = nil
		if s.userOn {
			switch {
			case !digits.MatchString(u.Number):
				return idx, errors.New("The extension must be 2 to 10 digits.")
			case len(u.SIPSecret) < 10:
				return idx, errors.New("The SIP password must have 10 characters or more.")
			case u.PIN != "" && !digits.MatchString(u.PIN):
				return idx, errors.New("The PIN must be digits.")
			}
			s.r.User = &u
		}
	case "finish":
		if err := s.deps.Finish(ctx, s.r); err != nil {
			return idx, err
		}
		s.log.Info("web: setup finished", "admin", s.r.AdminUser)
		p.Done, p.Refresh = true, 10
		return idx, nil
	}
	return idx + 1, nil
}

// digits matches 2 to 10 digits.
var digits = regexp.MustCompile(`^[0-9]{2,10}$`)

// NewSetupCode returns a new random setup code: 8 letters and digits
// that are easy to read, as "ABCD-EFGH".
func NewSetupCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 8)
	rand.Read(b)
	out := make([]byte, 0, 9)
	for i, c := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, alphabet[int(c)%len(alphabet)])
	}
	return string(out)
}
