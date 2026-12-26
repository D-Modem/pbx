package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/brand"
	"github.com/D-Modem/pbx/service/otp"
	"github.com/D-Modem/pbx/service/sipprov"
	"github.com/D-Modem/pbx/system/store"
)

// page is the data of a page template.
type page struct {
	Title    string
	User     string // the logged-in user; empty on the login page
	CSRF     string // the CSRF token for the forms
	Error    string
	Notice   string
	Items    any // the rows of a list page
	Item     any // the row of a form page
	New      bool
	Status   any  // the data of the status page
	Refresh  int  // if > 0, the page loads again after this many seconds
	Clients  bool // the GUI has the clients page
	Devices  bool // the GUI has the devices pages
	Fax      bool // the GUI has the fax page
	Billing  bool // the GUI has the billing page
	Hotel    bool // the GUI has the hotel page
	Changes  bool // the GUI has the changed numbers page
	Desks    bool // the GUI has the desk pairs page
	Payments bool // the GUI has the payments page
	// TrunkTests: the GUI has the trunk tests page.
	TrunkTests bool
	// Trace and Captures: the GUI has the SIP trace and the capture pages.
	Trace, Captures bool
	// TrunkTest: the trunk pages have the test of the servers.
	TrunkTest bool
	// The GUI has the call history, voicemail, queues and conferences
	// pages.
	History, Voicemail, Queues, Conferences bool
	// Analytics: the GUI has the call analytics page.
	Analytics bool
	Portal    bool // a page of the client portal: User and CSRF are of the client
	Phone     bool // a page of the user portal: User and CSRF are of the extension
	// Updates is the number of system updates, for the link in the
	// menu; -1: no updates page.
	Updates int
	// SSO is the text of the single sign-on button of a log-in page;
	// empty for none.
	SSO string
	// Passkeys: the log-in with passkeys is on.
	Passkeys bool
	// Brand is the look of the site of the request (service/brand).
	Brand brand.Look
	// Menu is the main menu of the administrator GUI (menu.go).
	Menu []menuGroup
	// Alarms is the number of alarms that no operator acknowledged,
	// for the link in the menu; -1: no alarms page. AlarmLevel is the
	// highest severity of all the active alarms, for the color.
	Alarms     int
	AlarmLevel string
	// AlarmTitle is the text of the status light, for example
	// "Critical: 3 active alarms" or "Normal: no alarms".
	AlarmTitle string
}

// routes registers the handlers.
func (s *Server) routes() {
	static, _ := fs.Sub(staticFS, "static")
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	s.brandRoutes()
	s.mux.HandleFunc("GET /login", s.loginPage)
	s.mux.HandleFunc("POST /login", s.login)
	s.mux.HandleFunc("POST /logout", s.auth(s.logout))
	s.passkeyRoutes()
	s.mux.HandleFunc("GET /{$}", s.auth(s.status))
	s.mux.HandleFunc("POST /reload", s.auth(s.reloadNow))
	s.mux.HandleFunc("GET /calls", s.auth(s.calls))
	s.mux.HandleFunc("POST /calls/end", s.auth(s.endCall("/calls")))
	s.switchboardRoutes()
	s.updatesRoutes()
	s.alarmsRoutes()
	s.trunkTestRoutes()
	s.traceRoutes()
	s.addonRoutes()
	s.clientRoutes()
	s.onlineRoutes()
	s.portalRoutes()
	s.deviceRoutes()
	s.labelRoutes()
	s.wallboardRoutes()
	s.faxRoutes()
	s.historyRoutes()
	s.analyticsRoutes()
	s.billingRoutes()
	s.hotelRoutes()
	s.changesRoutes()
	s.deskRoutes()
	s.paymentsRoutes()
	s.voicemailRoutes()
	s.liveRoutes()
	s.phoneRoutes()
	s.ssoRoutes()
	s.flowRoutes()

	st, tenant := s.deps.Store, s.deps.Tenant
	register(s, resource[store.Extension]{
		path: "extensions", listPage: "extensions", formPage: "extension", title: "Extensions",
		list:   func(ctx context.Context) ([]store.Extension, error) { return st.ListExtensions(ctx, tenant) },
		add:    func(ctx context.Context, e store.Extension) (int64, error) { return st.AddExtension(ctx, tenant, e) },
		update: func(ctx context.Context, e store.Extension) error { return st.UpdateExtension(ctx, tenant, e) },
		del:    func(ctx context.Context, id int64) error { return st.DeleteExtension(ctx, tenant, id) },
		id:     func(e store.Extension) int64 { return e.ID },
		blank:  func(*http.Request) store.Extension { return store.Extension{Enabled: true} },
		parse:  parseExtension,
		keep: func(old *store.Extension, e *store.Extension) {
			var was store.Extension
			if old != nil {
				was = *old
			}
			keepSecret(was.SIPSecret, &e.SIPSecret)
			keepSecret(was.PIN, &e.PIN)
			keepSecret(was.TOTP, &e.TOTP)
			e.ExternalID = was.ExternalID // only SCIM sets it
		},
	})
	register(s, resource[store.Trunk]{
		path: "trunks", listPage: "trunks", formPage: "trunk", title: "Trunks",
		list:   func(ctx context.Context) ([]store.Trunk, error) { return st.ListTrunks(ctx, tenant) },
		add:    func(ctx context.Context, t store.Trunk) (int64, error) { return st.AddTrunk(ctx, tenant, t) },
		update: func(ctx context.Context, t store.Trunk) error { return st.UpdateTrunk(ctx, tenant, t) },
		del:    func(ctx context.Context, id int64) error { return st.DeleteTrunk(ctx, tenant, id) },
		id:     func(t store.Trunk) int64 { return t.ID },
		blank:  newTrunk,
		notice: presetNote,
		parse:  parseTrunk,
		keep: func(old *store.Trunk, t *store.Trunk) {
			if old != nil {
				keepSecret(old.Password, &t.Password)
			}
		},
	})
	if s.deps.TestTrunk != nil {
		s.mux.HandleFunc("GET /trunks/{id}/test", s.auth(s.testTrunk))
	}
	register(s, resource[store.Route]{
		path: "routes", listPage: "routes", formPage: "route", title: "Routes",
		list:   func(ctx context.Context) ([]store.Route, error) { return st.ListRoutes(ctx, tenant) },
		add:    func(ctx context.Context, r store.Route) (int64, error) { return st.AddRoute(ctx, tenant, r) },
		update: func(ctx context.Context, r store.Route) error { return st.UpdateRoute(ctx, tenant, r) },
		del:    func(ctx context.Context, id int64) error { return st.DeleteRoute(ctx, tenant, id) },
		id:     func(r store.Route) int64 { return r.ID },
		blank:  func(*http.Request) store.Route { return store.Route{Enabled: true, Direction: store.DirectionLocal} },
		parse:  parseRoute,
	})
}

// render writes a page. A template error is logged; the response is
// then incomplete.
func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, p page) {
	sess := s.sess
	switch {
	case p.Portal:
		sess = s.csess
	case p.Phone:
		sess = s.psess
	}
	if p.User == "" {
		p.User, _, _ = sess.user(r)
	}
	p.Passkeys = s.wa != nil
	p.Clients = s.deps.Clients != nil
	p.Devices = s.deps.Provision != nil
	p.Fax = s.deps.SendFax != nil
	p.TrunkTest = s.deps.TestTrunk != nil
	p.History, p.Voicemail = s.deps.History, s.deps.Voicemail != nil
	p.Billing, p.Hotel = s.billing(), s.deps.Hotel != nil
	p.Changes = s.deps.Changes != nil && s.deps.Changes() != nil
	p.Desks = s.deps.DeskPairs != nil
	p.Payments = s.deps.Payments != nil
	p.Queues, p.Conferences = s.deps.Queues != nil, s.deps.Conferences != nil
	p.TrunkTests = s.deps.TrunkTests != nil
	p.Analytics = s.analytics()
	p.Trace, p.Captures = s.deps.SIPTrace != nil, s.deps.Captures != nil
	p.Alarms = -1
	if b := s.deps.Alarms; b != nil {
		c := b.Counts()
		p.Alarms = b.Unacked().Total()
		p.AlarmLevel = c.Highest().String()
		p.AlarmTitle = c.Highest().Title() + ": no alarms"
		if n := c.Total(); n > 0 {
			p.AlarmTitle = fmt.Sprintf("%s: %d active alarms", c.Highest().Title(), n)
		}
	}
	p.Updates = -1
	if s.deps.Updates != nil {
		p.Updates = len(s.deps.Updates.State().Packages)
	}
	if !p.Portal && !p.Phone {
		var addons []menuItem
		if s.deps.Addons != nil {
			for _, a := range s.deps.Addons.Installed() {
				addons = append(addons, menuItem{Href: "/addons/" + a.Name, Title: a.Title})
			}
		}
		p.Menu = menuGroups(&p, r.URL.Path, addons)
	}
	if _, session, ok := sess.user(r); ok {
		p.CSRF = sess.csrf(session)
	}
	p.Brand = s.deps.Brand.For(r.Host)
	var buf bytes.Buffer
	if err := s.pages[name].Execute(&buf, p); err != nil {
		s.deps.Log.Error("web: render", "page", name, "err", err)
		http.Error(w, "the page failed", http.StatusInternalServerError)
		return
	}
	writePage(w, &buf)
}

// auth lets a request through only with a valid session. A POST also
// needs the CSRF token of the session.
func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, session, ok := s.sess.user(r)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost && formToken(r) != s.sess.csrf(session) {
			http.Error(w, "the form is not valid: load the page again", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// clientIP returns the IP address of the client, for the ban list.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// loginPage shows the login form.
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "login", page{Title: "Log in", SSO: s.ssoLabel(false)})
}

// login checks the user name and password and starts a session. Five
// failures from one address in 10 minutes ban it for one hour.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if s.ban.Banned(ip) {
		w.WriteHeader(http.StatusTooManyRequests)
		s.render(w, r, "login", page{Title: "Log in", SSO: s.ssoLabel(false), Error: "Too many failed logins. Try again later."})
		return
	}
	user, pw := r.PostFormValue("user"), r.PostFormValue("password")
	// Always compare the hash, so that the time does not tell if the
	// user name is correct.
	pwErr := bcrypt.CompareHashAndPassword([]byte(s.cfg.PasswordHash), []byte(pw))
	ok := user == s.cfg.User && pwErr == nil
	if !ok && s.deps.Login != nil && user != s.cfg.User {
		ok = s.deps.Login(r.Context(), user, pw)
	}
	if !ok {
		if s.ban.Fail(ip) {
			s.deps.Log.Warn("web: banned after failed logins", "ip", ip)
		}
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, r, "login", page{Title: "Log in", SSO: s.ssoLabel(false), Error: "The user name or the password is not correct."})
		return
	}
	s.ban.Success(ip)
	s.loggedIn(w, r, s.admin, s.sess, "/", user)
}

// logout ends the session.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.sess.end(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// extStatus is one row of the status page.
type extStatus struct {
	store.Extension
	Reg        Registration
	Registered bool
}

// status shows the extensions with their registrations and the trunks.
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	exts, err := s.deps.Store.ListExtensions(ctx, s.deps.Tenant)
	var trunks []store.Trunk
	if err == nil {
		trunks, err = s.deps.Store.ListTrunks(ctx, s.deps.Tenant)
	}
	p := page{Title: "Status", Notice: notices[r.URL.Query().Get("done")]}
	if err != nil {
		p.Error = err.Error()
	}
	rows := make([]extStatus, len(exts))
	for i, e := range exts {
		rows[i].Extension = e
		if s.deps.Registered != nil {
			rows[i].Reg, rows[i].Registered = s.deps.Registered(e.SIPUser)
		}
	}
	p.Status = struct {
		Extensions []extStatus
		Trunks     []store.Trunk
	}{rows, trunks}
	s.render(w, r, "status", p)
}

// reloadNow applies the store to the running D-PBX.
func (s *Server) reloadNow(w http.ResponseWriter, r *http.Request) {
	if err := s.reload(r.Context()); err != nil {
		s.render(w, r, "status", page{Title: "Status", Error: err.Error()})
		return
	}
	http.Redirect(w, r, "/?done=reloaded", http.StatusSeeOther)
}

// reload calls Deps.Reload, if there is one.
func (s *Server) reload(ctx context.Context) error {
	if s.deps.Reload == nil {
		return nil
	}
	if err := s.deps.Reload(ctx); err != nil {
		return fmt.Errorf("saved, but D-PBX did not apply it: %w", err)
	}
	return nil
}

// notices are the messages that a redirect can name with "?done=".
// Only these fixed texts show, so that a link cannot put its own text
// on a page.
var notices = map[string]string{
	"acked":           "Acknowledged.",
	"saved":           "Saved. D-PBX uses the new configuration.",
	"deleted":         "Deleted. D-PBX uses the new configuration.",
	"reloaded":        "D-PBX uses the configuration in the database.",
	"ended":           "The call is ended.",
	"moved":           "The call is moved.",
	"gone":            "The call had ended already.",
	"checked":         "The check for updates is done.",
	"installing":      "The install of the updates has started.",
	"capture-started": "The capture has started.",
	"capture-stopped": "The capture is stopped.",
	"capture-deleted": "The capture is deleted.",
}

// calls shows the calls that run now. The page loads again every 5
// seconds.
func (s *Server) calls(w http.ResponseWriter, r *http.Request) {
	p := page{Title: "Calls", Notice: notices[r.URL.Query().Get("done")], Refresh: 5}
	if s.deps.Calls != nil {
		p.Items = s.deps.Calls()
	}
	s.render(w, r, "calls", p)
}

// endCall returns the handler that stops the call with the ID in the
// form, and then shows a page again.
//
//   - back: the path of the page, for example "/calls".
func (s *Server) endCall(back string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		done := "gone"
		if s.deps.EndCall != nil && s.deps.EndCall(r.PostFormValue("id")) {
			done = "ended"
		}
		http.Redirect(w, r, back+"?done="+done, http.StatusSeeOther)
	}
}

// since returns the time from t to now in whole seconds, for example
// "1m5s".
func since(t time.Time) string { return time.Since(t).Round(time.Second).String() }

// when returns a time in local time, to the second.
func when(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format(time.DateTime)
}

// talkTime returns the time from the answer to the end of a call; ""
// if the call was not answered.
func talkTime(answered, ended time.Time) string {
	if answered.IsZero() || ended.Before(answered) {
		return ""
	}
	return ended.Sub(answered).Round(time.Second).String()
}

// resource is one kind of row that the GUI edits.
type resource[T any] struct {
	path     string // the URL path, for example "extensions"
	title    string
	listPage string // the template of the list
	formPage string // the template of the form
	list     func(ctx context.Context) ([]T, error)
	add      func(ctx context.Context, v T) (int64, error)
	update   func(ctx context.Context, v T) error
	del      func(ctx context.Context, id int64) error
	id       func(v T) int64
	blank    func(r *http.Request) T          // the values of a new row; r is the request of the form
	notice   func(r *http.Request) string     // a notice on the form of a new row; nil: none
	parse    func(r *http.Request) (T, error) // reads the form
	keep     func(old *T, v *T)               // keeps the secrets that the form left empty; old is nil for a new row; nil for none
}

// register adds the handlers of a resource:
//
//	GET  /path            the list
//	GET  /path/new        the form for a new row
//	GET  /path/{id}       the form of a row
//	POST /path            add a row
//	POST /path/{id}       change a row
//	POST /path/{id}/delete
func register[T any](s *Server, res resource[T]) {
	base := "/" + res.path
	showList := func(w http.ResponseWriter, r *http.Request, p page) {
		items, err := res.list(r.Context())
		p.Title, p.Items = res.title, items
		if err != nil {
			p.Error = err.Error()
		}
		s.render(w, r, res.listPage, p)
	}
	// afterChange applies a change, then shows the list.
	afterChange := func(w http.ResponseWriter, r *http.Request, done string) {
		if err := s.reload(r.Context()); err != nil {
			showList(w, r, page{Error: err.Error()})
			return
		}
		http.Redirect(w, r, base+"?done="+done, http.StatusSeeOther)
	}
	s.mux.HandleFunc("GET "+base, s.auth(func(w http.ResponseWriter, r *http.Request) {
		showList(w, r, page{Notice: notices[r.URL.Query().Get("done")]})
	}))
	s.mux.HandleFunc("GET "+base+"/new", s.auth(func(w http.ResponseWriter, r *http.Request) {
		p := page{Title: res.title, Item: res.blank(r), New: true}
		if res.notice != nil {
			p.Notice = res.notice(r)
		}
		s.render(w, r, res.formPage, p)
	}))
	s.mux.HandleFunc("GET "+base+"/{id}", s.auth(func(w http.ResponseWriter, r *http.Request) {
		item, err := find(r, res)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		s.render(w, r, res.formPage, page{Title: res.title, Item: item})
	}))
	save := func(w http.ResponseWriter, r *http.Request, isNew bool) {
		v, err := res.parse(r)
		if err == nil && !isNew {
			var old T
			if old, err = find(r, res); err == nil {
				if res.keep != nil {
					res.keep(&old, &v)
				}
				err = res.update(r.Context(), withID(v, res.id(old)))
			}
		} else if err == nil {
			if res.keep != nil {
				res.keep(nil, &v)
			}
			_, err = res.add(r.Context(), v)
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			s.render(w, r, res.formPage, page{Title: res.title, Item: v, New: isNew, Error: err.Error()})
			return
		}
		afterChange(w, r, "saved")
	}
	s.mux.HandleFunc("POST "+base, s.auth(func(w http.ResponseWriter, r *http.Request) { save(w, r, true) }))
	s.mux.HandleFunc("POST "+base+"/{id}", s.auth(func(w http.ResponseWriter, r *http.Request) { save(w, r, false) }))
	s.mux.HandleFunc("POST "+base+"/{id}/delete", s.auth(func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err == nil {
			err = res.del(r.Context(), id)
		}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			showList(w, r, page{Error: err.Error()})
			return
		}
		afterChange(w, r, "deleted")
	}))
}

// find returns the row with the id of the request path.
func find[T any](r *http.Request, res resource[T]) (T, error) {
	var zero T
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return zero, err
	}
	items, err := res.list(r.Context())
	if err != nil {
		return zero, err
	}
	i := slices.IndexFunc(items, func(v T) bool { return res.id(v) == id })
	if i < 0 {
		return zero, store.ErrNotFound
	}
	return items[i], nil
}

// withID returns v with its ID field set.
func withID[T any](v T, id int64) T {
	switch p := any(&v).(type) {
	case *store.Extension:
		p.ID = id
	case *store.Trunk:
		p.ID = id
	case *store.Route:
		p.ID = id
	case *store.Flow:
		p.ID = id
	}
	return v
}

// errRequired is the error of an empty required field.
var errRequired = errors.New("is required")

// form reads the fields of a submitted form.
type form struct {
	r   *http.Request
	err error // the first error
}

// str returns a trimmed field. If required and empty, it records an
// error.
func (f *form) str(name string, required bool) string {
	v := strings.TrimSpace(f.r.PostFormValue(name))
	if v == "" && required && f.err == nil {
		f.err = fmt.Errorf("%s %w", name, errRequired)
	}
	return v
}

// check returns whether a checkbox is on.
func (f *form) check(name string) bool { return f.r.PostFormValue(name) != "" }

// num64 returns a field as a whole number of 0 or more; empty is 0.
func (f *form) num64(name string) int64 { return f.parseNum(name, 64) }

// num returns a field as a whole number of 0 or more that fits an int
// column (32 bits); empty is 0.
func (f *form) num(name string) int { return int(f.parseNum(name, 32)) }

// parseNum parses a field as a whole number of 0 or more with bits
// bits. On an error it records the error and returns 0.
func (f *form) parseNum(name string, bits int) int64 {
	v := f.str(name, false)
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, bits)
	if err != nil || n < 0 {
		if f.err == nil {
			f.err = fmt.Errorf("%s must be a whole number from 0 to %d", name, int64(1)<<(bits-1)-1)
		}
		return 0
	}
	return n
}

// list returns a field with items separated by commas or spaces.
func (f *form) list(name string) []string {
	return strings.FieldsFunc(f.str(name, false), func(c rune) bool { return c == ',' || c == ' ' || c == '\n' || c == '\r' })
}

// clearMark in a secret field tells keepSecret to remove the secret.
// A form value cannot have this byte.
const clearMark = "\x00"

// keepSecret applies the form value of a secret: empty keeps the old
// value, and clearMark removes it.
//
//   - old: the stored value; empty for a new row.
//   - v: the value from the form; keepSecret changes it.
func keepSecret(old string, v *string) {
	switch *v {
	case "":
		*v = old
	case clearMark:
		*v = ""
	}
}

// parseExtension reads the extension form. The PIN must have only
// digits. "totp" is "new" for a new time-based secret, "remove" to
// remove it, or empty to keep it.
func parseExtension(r *http.Request) (store.Extension, error) {
	f := form{r: r}
	e := store.Extension{
		Number: f.str("number", true), Name: f.str("name", false), SIPUser: f.str("sip_user", false),
		SIPSecret: f.str("sip_secret", false), Profile: f.str("profile", false),
		ModemSafe: f.check("modem_safe"), PIN: f.str("pin", false), Enabled: f.check("enabled"),
		DirectoryUser: f.str("directory_user", false),
	}
	if e.SIPUser == "" {
		e.SIPUser = e.Number
	}
	if strings.Trim(e.PIN, "0123456789") != "" && f.err == nil {
		f.err = errors.New("the PIN must have only digits")
	}
	if f.check("clear_pin") {
		e.PIN = clearMark
	}
	switch f.str("totp", false) {
	case "new":
		e.TOTP = otp.NewSecret()
	case "remove":
		e.TOTP = clearMark
	}
	return e, f.err
}

// newTrunk returns the values of a new trunk. With "?provider=" and
// optional "&region=", the values come from the preset of the
// provider. A host that needs the account stays empty.
func newTrunk(r *http.Request) store.Trunk {
	t := store.Trunk{Enabled: true, Codecs: []string{"PCMU", "PCMA"}}
	p, ok := sipprov.Find(r.URL.Query().Get("provider"))
	if !ok {
		return t
	}
	t.Name, t.Provider = p.Name, p.Name
	if !p.NeedsAccount() {
		t.Host, _ = p.HostFor("", r.URL.Query().Get("region"))
	}
	t.Proxy, t.Transport, t.Register = p.Proxy, p.Transport, p.Register
	if len(p.Codecs) > 0 {
		t.Codecs = p.Codecs
	}
	return t
}

// presetNote returns the note of the provider of a new trunk.
func presetNote(r *http.Request) string {
	p, ok := sipprov.Find(r.URL.Query().Get("provider"))
	if !ok {
		return ""
	}
	return strings.TrimSpace(p.Title + ": the host is " + p.Host + ". " + p.Note)
}

// testTrunk shows the answers of the servers of a trunk to OPTIONS.
func (s *Server) testTrunk(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	trunks, err := s.deps.Store.ListTrunks(r.Context(), s.deps.Tenant)
	i := slices.IndexFunc(trunks, func(t store.Trunk) bool { return t.ID == id })
	if err != nil || i < 0 {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	probes, err := s.deps.TestTrunk(ctx, trunks[i].Name)
	p := page{Title: "Trunks", Item: struct {
		Trunk  store.Trunk
		Probes []TrunkProbe
	}{trunks[i], probes}}
	if err != nil {
		p.Error = err.Error()
	}
	s.render(w, r, "trunk-test", p)
}

// parseTrunk reads the trunk form.
func parseTrunk(r *http.Request) (store.Trunk, error) {
	f := form{r: r}
	t := store.Trunk{
		Name: f.str("name", true), Host: f.str("host", true), Transport: f.str("transport", false),
		Proxy: f.str("proxy", false), User: f.str("user", false), AuthUser: f.str("auth_user", false),
		Password: f.str("password", false), FromUser: f.str("from_user", false), FromDomain: f.str("from_domain", false),
		Register: f.check("register"), Expires: f.num("expires"),
		Codecs: f.list("codecs"), Match: f.list("match"), Allow: f.list("allow"), Deny: f.list("deny"),
		MaxCalls: f.num("max_calls"), MaxCallsHour: f.num("max_calls_hour"), MaxSpendDay: f.num64("max_spend_day"),
		Context: f.str("context", false), GIN: f.check("gin"), ModemSafe: f.check("modem_safe"), Enabled: f.check("enabled"),
		Provider: f.str("provider", false), ContactHost: f.str("contact_host", false), Keepalive: f.num("keepalive"),
	}
	if p, ok := sipprov.Find(t.Provider); t.Provider != "" && !ok && f.err == nil {
		f.err = fmt.Errorf("no provider preset %q", t.Provider)
	} else if ok && p.FQDN && t.ContactHost == "" && f.err == nil {
		f.err = fmt.Errorf("%s needs the SBC name (contact host)", p.Title)
	}
	if t.Context != "" && !contextName.MatchString(t.Context) && f.err == nil {
		f.err = errors.New("a context name has 1 to 64 letters, digits, _ or -")
	}
	if !slices.Contains([]string{"", "udp", "tcp", "tls", "auto"}, t.Transport) && f.err == nil {
		f.err = errors.New("transport must be udp, tcp, tls or auto")
	}
	if len(t.Codecs) == 0 && f.err == nil {
		f.err = fmt.Errorf("codecs %w", errRequired)
	}
	return t, f.err
}

// parseRoute reads the route form. The arguments are one on each line.
func parseRoute(r *http.Request) (store.Route, error) {
	f := form{r: r}
	rt := store.Route{
		Direction: store.RouteDirection(f.str("context", true)), Pattern: f.str("pattern", true),
		Priority: f.num("priority"), App: f.str("app", true), Enabled: f.check("enabled"),
	}
	for line := range strings.Lines(r.PostFormValue("args")) {
		if line = strings.TrimSpace(line); line != "" {
			rt.Args = append(rt.Args, line)
		}
	}
	if !contextName.MatchString(rt.Direction) && f.err == nil {
		f.err = errors.New("a context name has 1 to 64 letters, digits, _ or -")
	}
	return rt, f.err
}

// contextName is the form of a context name.
var contextName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// otpLink returns the otpauth link of a time-based secret, which opens
// an authenticator app. The template package does not trust the
// otpauth scheme, so the URI is marked safe here: otp.URI escapes all
// parts.
//
//   - number: the extension number.
//   - secret: the base32 secret.
func otpLink(number, secret string) template.URL {
	return template.URL(otp.URI("D-PBX", number, secret))
}

// appIDs returns the module IDs of the apps in the binary, for the
// route form.
func appIDs() []string {
	var ids []string
	for _, info := range module.List(module.KindApp) {
		ids = append(ids, info.ID)
	}
	return ids
}

// joinList joins items with sep, for the templates.
func joinList(items []string, sep string) string { return strings.Join(items, sep) }
