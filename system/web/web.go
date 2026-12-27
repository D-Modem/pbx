// Package web is the web GUI of D-PBX. It edits the extensions, trunks
// and routes in the store, and applies them with a reload. It uses only
// the standard library (net/http, html/template) and
// golang.org/x/crypto/bcrypt.
package web

import (
	"context"
	"crypto/tls"
	"embed"
	"errors"
	"fmt"
	"github.com/go-webauthn/webauthn/webauthn"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/hotel"
	"github.com/D-Modem/pbx/modules/intercept"
	"github.com/D-Modem/pbx/protocol/siptrace"
	"github.com/D-Modem/pbx/service/analytics"
	"github.com/D-Modem/pbx/service/billing"
	"github.com/D-Modem/pbx/service/brand"
	"github.com/D-Modem/pbx/service/clients"
	"github.com/D-Modem/pbx/service/deskpair"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/metrics"
	"github.com/D-Modem/pbx/service/payments"
	"github.com/D-Modem/pbx/service/phonectl"
	"github.com/D-Modem/pbx/service/pin"
	"github.com/D-Modem/pbx/service/prepaid"
	"github.com/D-Modem/pbx/service/sipprov"
	"github.com/D-Modem/pbx/system/addon"
	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/capture"
	"github.com/D-Modem/pbx/system/health"
	"github.com/D-Modem/pbx/system/scim"
	"github.com/D-Modem/pbx/system/sso"
	"github.com/D-Modem/pbx/system/store"
	"github.com/D-Modem/pbx/system/trunkmon"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Config is the "web" object of the configuration file.
type Config struct {
	Addr         string `json:"addr"`          // the listen address; default "127.0.0.1:8080"
	User         string `json:"user"`          // the administrator user name; default "admin"
	PasswordHash string `json:"password_hash"` // the bcrypt hash of the password (dpbx -hash-password)
	Secure       bool   `json:"secure"`        // the GUI is behind HTTPS: set the Secure flag on the cookie
	// TLSCert and TLSKey are PEM files: with them, the GUI serves
	// HTTPS itself.
	TLSCert string `json:"tls_cert"`
	TLSKey  string `json:"tls_key"`
	// SSO is the log-in with an OpenID Connect identity provider; nil
	// for none.
	SSO *sso.Config `json:"sso"`
	// SCIM opens the SCIM API at /scim/v2, so that a directory makes
	// the extensions of its users; nil for none.
	SCIM *scim.Config `json:"scim"`
	// ACME serves HTTPS with the certificate of "acme".
	ACME bool `json:"acme"`
	// GetCertificate gives the ACME certificate; dpbx sets it.
	GetCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error) `json:"-"`
	// Portal opens the client portal at /me: the clients log in with
	// the password of the BBS and see their own account and usage.
	// It needs the users table of the BBS.
	Portal bool `json:"portal"`
	// Network is the network (from "networks") that the GUI listens
	// on, usually the management network. dpbx puts the address of
	// the network in Addr and keeps the port of Addr. Empty: Addr.
	Network string `json:"network"`
	// UserPortal opens the user portal at /phone: a user logs in with
	// the extension number and its PIN, and sets do not disturb and
	// call forwarding, and sees the own voicemail and calls.
	UserPortal bool `json:"user_portal"`
	// WallboardKey lets a screen show the wallboard with no log-in, at
	// /wallboard?key=KEY. Empty: only a logged-in administrator.
	WallboardKey string `json:"wallboard_key"`
	// Meet opens the meeting page of the user portal (meet.go).
	Meet MeetConfig `json:"meet"`
	// KeyLabels sets the templates and the default brand of the key
	// labels page (labels.go).
	KeyLabels KeyLabelsConfig `json:"key_labels"`
	// Passkeys turns on the log-in with passkeys (WebAuthn); nil for
	// none. See passkey.go.
	Passkeys *PasskeyConfig `json:"passkeys"`
}

// Registration is the current address of a registered SIP user.
// TrunkProbe is the answer of one server of a trunk to an OPTIONS
// request.
type TrunkProbe struct {
	Server    string        // the address of the server
	Transport string        // "udp", "tcp" or "tls"
	RTT       time.Duration // the time to the response
	Status    int           // the SIP status code; 0: no response
	Reason    string        // the reason phrase, or why there is no response
}

type Registration struct {
	Contact string
	Source  string
	Expires time.Time
}

// Deps are what the GUI uses from the rest of D-PBX.
type Deps struct {
	Store  *store.Store
	Tenant int64
	// Login checks a log-in that is not the administrator of the
	// configuration, for example against a directory. nil: only the
	// administrator of the configuration.
	Login func(ctx context.Context, user, password string) bool
	// Reload applies the store to the running D-PBX. nil: no reload.
	Reload func(ctx context.Context) error
	// Registered returns the registration of a SIP user. nil: the
	// status page shows no registrations.
	Registered func(user string) (Registration, bool)
	// TestTrunk sends an OPTIONS request to each server of a trunk.
	// nil: the trunk pages have no test.
	TestTrunk func(ctx context.Context, name string) ([]TrunkProbe, error)
	// Calls returns the calls that run now. nil: no calls page.
	Calls func() []Call
	// EndCall stops a call by its ID and tells if it was found.
	EndCall func(id string) bool
	// Redirect moves a call by its ID to a number, and tells if the
	// call was found. nil: the switchboard cannot move calls.
	Redirect func(id, exten string) bool
	// InCall tells if a SIP user has a call, for the busy lamps of the
	// switchboard. nil: the lamps show only the registrations.
	InCall func(user string) bool
	// Clients is the client directory (the users of the BBS). nil: no
	// clients page.
	Clients *clients.Directory
	// Provision is the provisioning server, for the devices pages. nil:
	// no devices pages.
	Provision Provisioner
	// Limits are the time and data limits of the clients, for the
	// portal; nil for none.
	Limits *clients.Limits
	// Wallboard returns the live state of the switch for the
	// wallboard. nil: no wallboard.
	Wallboard func() metrics.Snapshot
	// SendFax queues a fax from the fax page and returns its ID. nil:
	// no fax page.
	SendFax func(u module.FaxUpload) (string, error)
	// Faxes lists the last faxes, newest first.
	Faxes func() []module.FaxStatus
	// Broadcasts sends one document to a list of fax numbers, on the
	// fax page. nil: no broadcast form.
	Broadcasts FaxBroadcaster
	// FaxDocuments lists the documents of fax-on-demand, for the fax
	// page. nil: none.
	FaxDocuments func() []module.FaxDocument
	// Updates looks for system updates and installs them. nil: no
	// updates page.
	Updates Updater
	// History shows the call history page: D-PBX writes its call
	// records to the table pbx_cdr of Store.
	History bool
	// RecordDir is the folder of the call recordings. The history
	// plays only the files in it. Empty: no recordings.
	RecordDir string
	// Transcripts shows the summaries and the transcripts of the call
	// recordings in the history. It needs History and a database at
	// store.TranscriptVersion.
	Transcripts bool
	// Analytics is the "analytics" object: it shows the call
	// analytics page. It needs Transcripts and a database at
	// store.AnalyticsVersion. nil: no page.
	Analytics *analytics.Config
	// Billing rates the calls of the history and makes the invoices.
	// It needs History and a database at store.BillingVersion. nil: no
	// billing page.
	Billing *billing.Biller
	// Hotel is the rooms of app.hotel. nil: no hotel page.
	Hotel Hotel
	// Changes returns the changed numbers of app.intercept, or nil if
	// no route uses it now. nil: no changed numbers page.
	Changes func() *intercept.Changes
	// Payments takes online payments: top-ups and invoices. nil: no
	// payments.
	Payments *payments.Manager
	// Prepaid returns the accounts of app.prepaid, for the top-up of
	// the user portal; nil, or a nil result, for none.
	Prepaid func() *prepaid.Store
	// Team is presence and team chat for the user portal. nil: no team
	// page.
	Team Team
	// Meet makes the passwords of the meeting page. nil: no meeting
	// page.
	Meet Meet
	// Dial rings the phone of a user and, when it answers, calls the
	// number (click to call in the user portal). nil: no click to call.
	Dial func(user, number string) error
	// Lines calls f for each change of a call on a phone until stop
	// (module.LineEvents), for the screen pop page of the user portal.
	// nil: no screen pop page.
	Lines func(f func(module.LineEvent)) (stop func())
	// ScreenPop returns the caller name and the CRM page of a number,
	// for the screen pop page. nil: the page shows only the number.
	ScreenPop func(ctx context.Context, number string) (name, link string)
	// Brand is the look of each site: the name, the logo, the colors
	// and the layout. nil: the standard look.
	Brand *brand.Brand
	// Phones controls the calls of the desk phones from the user
	// portal; nil hides the "Desk phone" buttons.
	Phones phonectl.Control
	// DeskPairs logs users in at hot desk phones from their computers.
	// nil: no desk pairs page and no desk agent endpoint.
	DeskPairs *deskpair.Manager
	// Voicemail is the voicemail store. nil: no voicemail pages.
	Voicemail Mailboxes
	// Queues are the call queues. nil: no queues page.
	Queues Queues
	// Conferences are the conference rooms. nil: no conferences page.
	Conferences Conferences
	// Features are do not disturb and the call forwards of the users,
	// for the user portal. nil: the portal has no settings.
	Features module.Features
	// Addons configures dmodem-login and the BBS. nil: no add-on
	// pages.
	Addons *addon.Manager
	// Alarms are the system alarms. nil: no alarms page.
	Alarms *alarm.Board
	// Health returns the last run of each health check, for the alarms
	// page. nil: the page shows only the alarms.
	Health func() []health.State
	// TrunkTests runs the scheduled trunk tests. nil: no trunk tests
	// page.
	TrunkTests *trunkmon.Monitor
	// SIPTrace keeps the SIP messages of the last calls. nil: no SIP
	// trace pages.
	SIPTrace *siptrace.Recorder
	// Captures runs the packet captures. nil: no capture pages.
	Captures *capture.Manager
	Log      *slog.Logger
}

// Call is a call that runs now, for the calls page.
type Call struct {
	ID    string    // the call ID of the channel
	From  string    // the user or the caller ID
	Trunk string    // the trunk of an incoming call from a trunk
	Dest  string    // the dialled number
	App   string    // the app of the route
	Start time.Time // when the call started
}

// Server is the web GUI.
type Server struct {
	cfg   Config
	deps  Deps
	sess  *sessions // the administrator
	csess *sessions // the clients in the portal
	psess *sessions // the users in the user portal
	pages map[string]*template.Template
	ban   *guard.Banlist // failed logins by IP address
	cban  *guard.Banlist // failed portal logins by IP address
	pban  *guard.Banlist // failed user portal logins by IP address
	pins  *pin.Checker   // the PIN check of the user portal, shared with the phones
	mux   *http.ServeMux
	tls   *tls.Config   // nil for HTTP
	sso   *sso.Provider // nil without single sign-on
	scim  http.Handler  // nil without SCIM
	// labels is the catalog of the key labels page.
	labels *keyLabels
	// The passkeys (passkey.go); nil when they are off. phone is also
	// nil with no user portal.
	wa           *webauthn.WebAuthn
	ceremonies   *ceremonies
	admin, phone *passkeyRealm
	// boards keeps the leaderboards of the wallboard for a short time.
	boards boardCache
}

// New checks the configuration and makes the server.
func New(cfg Config, deps Deps) (*Server, error) {
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8080"
	}
	if cfg.User == "" {
		cfg.User = "admin"
	}
	if _, err := bcrypt.Cost([]byte(cfg.PasswordHash)); err != nil {
		return nil, fmt.Errorf("web: password_hash is not a bcrypt hash (make one with dpbx -hash-password): %w", err)
	}
	if deps.Store == nil {
		return nil, errors.New("web: the GUI needs a store")
	}
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	tc, err := tlsConfig(cfg)
	if err != nil {
		return nil, err
	}
	labels, err := loadKeyLabels(cfg.KeyLabels)
	if err != nil {
		return nil, err
	}
	if tc != nil {
		cfg.Secure = true // the cookies go only over HTTPS
	}
	s := &Server{
		tls: tc, labels: labels,
		cfg: cfg, deps: deps, pages: pages,
		sess:  newSessions(cfg.Secure, sessionCookie, "/"),
		csess: newSessions(cfg.Secure, clientCookie, "/me"),
		psess: newSessions(cfg.Secure, phoneCookie, "/phone"),
		ban:   guard.NewBanlist(5, 10*time.Minute, time.Hour, nil),
		cban:  guard.NewBanlist(5, 10*time.Minute, time.Hour, nil),
		pban:  guard.NewBanlist(5, 10*time.Minute, time.Hour, nil),
		pins:  &pin.Default,
		mux:   http.NewServeMux(),
	}
	if cfg.SSO != nil {
		if s.sso, err = sso.New(*cfg.SSO); err != nil {
			return nil, err
		}
	}
	if cfg.SCIM != nil {
		if s.scim, err = scim.New(*cfg.SCIM, scim.Deps{Store: deps.Store, Tenant: deps.Tenant, Reload: deps.Reload,
			Secret: randomSecret, Log: deps.Log}); err != nil {
			return nil, err
		}
	}
	if err := s.newPasskeys(); err != nil {
		return nil, err
	}
	s.routes()
	return s, nil
}

// HashPassword returns the bcrypt hash of a password, for password_hash.
func HashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(h), err
}

// ServeHTTP adds the security headers and serves a request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; form-action 'self'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	s.mux.ServeHTTP(w, r)
}

// Listen opens the listen address of the configuration.
func (s *Server) Listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil || s.tls == nil {
		return ln, err
	}
	return tls.NewListener(ln, s.tls), nil
}

// tlsConfig returns the HTTPS configuration of the GUI, or nil for
// HTTP.
func tlsConfig(cfg Config) (*tls.Config, error) {
	switch {
	case cfg.ACME && cfg.TLSCert != "":
		return nil, errors.New("web: give acme or tls_cert, not both")
	case cfg.ACME:
		if cfg.GetCertificate == nil {
			return nil, errors.New(`web: acme needs "acme" in the configuration`)
		}
		return &tls.Config{GetCertificate: cfg.GetCertificate, MinVersion: tls.VersionTLS12}, nil
	case cfg.TLSCert != "" || cfg.TLSKey != "":
		cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			return nil, fmt.Errorf("web: %w", err)
		}
		return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, nil
	}
	return nil, nil
}

// Serve serves the GUI on l until ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	})
	defer stop()
	s.deps.Log.Info("web: GUI ready", "addr", l.Addr().String())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// parsePages parses each page template with the layout.
func parsePages() (map[string]*template.Template, error) {
	funcs := template.FuncMap{"join": joinList, "context": store.RouteContext, "otpLink": otpLink, "apps": appIDs, "since": since, "bytes": byteSize, "dur": duration, "agentState": agentState, "sub": func(a, b int) int { return a - b }, "urlPath": url.PathEscape,
		"when": when, "talk": talkTime, "list": func(v ...any) []any { return v },
		"secs":    func(n int) string { return duration(time.Duration(n) * time.Second) },
		"presets": func() []sipprov.Preset { return sipprov.Presets },
		"ms":      func(d time.Duration) string { return d.Round(time.Millisecond).String() },
		"money":   billing.Money, "maid": hotel.MaidText, "rate": billing.PerMinute}
	pages := make(map[string]*template.Template)
	for _, name := range []string{"login", "status", "extensions", "extension", "trunks", "trunk", "trunk-test", "routes", "route", "calls", "switchboard", "billing", "invoice", "hotel", "folio", "changed-numbers", "payments", "pay", "pay-done", "clients", "client", "online", "portal-login", "portal", "devices", "device", "wallboard", "fax", "fax-broadcast", "updates", "alarms", "status-log", "sip-trace", "sip-ladder", "captures", "trunk-tests",
		"history", "voicemail", "mailbox", "queues", "queue-report", "analytics", "modem-report", "conferences", "phone", "phone-login", "phone-dial", "team", "agent", "meet", "desk-pairs", "screenpop", "phone-call", "flow", "flows", "passkey-second", "passkeys", "addon", "addon-folder", "addon-edit", "labels"} {
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/usage.html", "templates/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("web: template %s: %w", name, err)
		}
		pages[name] = t
	}
	return pages, nil
}
