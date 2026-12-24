// Package scim is a SCIM 2.0 server (RFC 7643 and RFC 7644) for the
// users of a directory: Microsoft Entra ID, Okta, Google Workspace,
// JumpCloud and others make, change and remove the extensions of D-PBX.
//
// A SCIM user is an extension. The id is the extension id, userName is
// the directory user, and the work phone number is the extension
// number. A user with no number gets the next free number of a range.
package scim

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/D-Modem/pbx/system/store"
)

// Prefix is the path of the SCIM base URL on the web GUI. Give
// <gui>/scim/v2 to the directory.
const Prefix = "/scim/v2"

// The schema URNs.
const (
	schemaUser  = "urn:ietf:params:scim:schemas:core:2.0:User"
	schemaList  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	schemaError = "urn:ietf:params:scim:api:messages:2.0:Error"
	schemaPatch = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	schemaSPC   = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	schemaRT    = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
)

// Config is the "scim" object of the "web" object.
type Config struct {
	Token   string `json:"token"`   // the bearer token that the directory sends; at least 20 characters
	Numbers string `json:"numbers"` // the range of new numbers, "first-last"; default "200-899"
}

// Validate checks the configuration and fills in the defaults.
func (c *Config) Validate() error {
	if len(c.Token) < 20 {
		return errors.New("scim: token must have at least 20 characters")
	}
	if c.Numbers == "" {
		c.Numbers = "200-899"
	}
	if _, _, err := numberRange(c.Numbers); err != nil {
		return err
	}
	return nil
}

// numberRange parses "first-last".
func numberRange(s string) (first, last int, err error) {
	a, b, ok := strings.Cut(s, "-")
	first, err1 := strconv.Atoi(strings.TrimSpace(a))
	last, err2 := strconv.Atoi(strings.TrimSpace(b))
	if !ok || err1 != nil || err2 != nil || first < 0 || last < first {
		return 0, 0, fmt.Errorf("scim: numbers %q is not a range such as 200-899", s)
	}
	return first, last, nil
}

// Store is the part of the store that the server uses.
type Store interface {
	ListExtensions(ctx context.Context, tenant int64) ([]store.Extension, error)
	AddExtension(ctx context.Context, tenant int64, e store.Extension) (int64, error)
	UpdateExtension(ctx context.Context, tenant int64, e store.Extension) error
	DeleteExtension(ctx context.Context, tenant, id int64) error
}

// Deps are the parts of D-PBX that the server uses.
type Deps struct {
	Store  Store
	Tenant int64
	// Reload applies the store to the running D-PBX after a change.
	// nil: no reload.
	Reload func(ctx context.Context) error
	// Secret returns a new SIP password.
	Secret func() string
	Log    *slog.Logger
}

// Handler serves the SCIM API under Prefix.
type Handler struct {
	token       [32]byte // the SHA-256 of the token, for a compare in fixed time
	first, last int
	deps        Deps
	mux         *http.ServeMux
	mu          sync.Mutex // one change at a time, so that two new users do not get one number
}

// New returns the handler.
//
//   - cfg: the "scim" object; New validates it.
func New(cfg Config, deps Deps) (*Handler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	h := &Handler{token: sha256.Sum256([]byte(cfg.Token)), deps: deps, mux: http.NewServeMux()}
	h.first, h.last, _ = numberRange(cfg.Numbers)
	h.mux.HandleFunc("GET "+Prefix+"/ServiceProviderConfig", h.serviceProviderConfig)
	h.mux.HandleFunc("GET "+Prefix+"/ResourceTypes", h.resourceTypes)
	h.mux.HandleFunc("GET "+Prefix+"/Users", h.list)
	h.mux.HandleFunc("POST "+Prefix+"/Users", h.change(h.create))
	h.mux.HandleFunc("GET "+Prefix+"/Users/{id}", h.get)
	h.mux.HandleFunc("PUT "+Prefix+"/Users/{id}", h.change(h.replace))
	h.mux.HandleFunc("PATCH "+Prefix+"/Users/{id}", h.change(h.patch))
	h.mux.HandleFunc("DELETE "+Prefix+"/Users/{id}", h.change(h.remove))
	return h, nil
}

// ServeHTTP checks the bearer token and serves a request.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	sum := sha256.Sum256([]byte(tok))
	if !ok || subtle.ConstantTimeCompare(sum[:], h.token[:]) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
		fail(w, http.StatusUnauthorized, "", "the bearer token is not correct")
		return
	}
	h.mux.ServeHTTP(w, r)
}

// apiError is an error with its SCIM status and scimType.
type apiError struct {
	status int
	typ    string // the scimType, for example "uniqueness"; empty for none
	msg    string
}

func (e *apiError) Error() string { return e.msg }

// errorf returns an apiError.
func errorf(status int, typ, format string, a ...any) error {
	return &apiError{status: status, typ: typ, msg: fmt.Sprintf(format, a...)}
}

// fail writes a SCIM error.
func fail(w http.ResponseWriter, status int, typ, detail string) {
	body := map[string]any{"schemas": []string{schemaError}, "status": strconv.Itoa(status), "detail": detail}
	if typ != "" {
		body["scimType"] = typ
	}
	reply(w, status, body)
}

// reply writes a SCIM JSON body.
func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// change wraps a handler that changes the store: one change at a time,
// the reply of the user or of the error, and a reload after a change.
//
//   - f: returns the status and the user, or nil for no body.
func (h *Handler) change(f func(r *http.Request, exts []store.Extension) (int, *User, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		exts, err := h.deps.Store.ListExtensions(r.Context(), h.deps.Tenant)
		if err != nil {
			h.storeError(w, err)
			return
		}
		status, u, err := f(r, exts)
		if err != nil {
			h.writeError(w, err)
			return
		}
		if h.deps.Reload != nil {
			if err := h.deps.Reload(r.Context()); err != nil {
				h.deps.Log.Warn("scim: reload", "err", err)
			}
		}
		if u == nil {
			w.WriteHeader(status)
			return
		}
		reply(w, status, u)
	}
}

// writeError writes an apiError, or a store error as 500.
func (h *Handler) writeError(w http.ResponseWriter, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		fail(w, ae.status, ae.typ, ae.msg)
		return
	}
	h.storeError(w, err)
}

// storeError logs a store error and writes 500.
func (h *Handler) storeError(w http.ResponseWriter, err error) {
	h.deps.Log.Error("scim: store", "err", err)
	fail(w, http.StatusInternalServerError, "", "the database is not available")
}

// find returns the extension of a path id.
func find(exts []store.Extension, id string) (store.Extension, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err == nil {
		for _, e := range exts {
			if e.ID == n {
				return e, nil
			}
		}
	}
	return store.Extension{}, errorf(http.StatusNotFound, "", "no user has the id %q", id)
}

// get serves GET /Users/{id}.
func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	exts, err := h.deps.Store.ListExtensions(r.Context(), h.deps.Tenant)
	if err != nil {
		h.storeError(w, err)
		return
	}
	e, err := find(exts, r.PathValue("id"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	reply(w, http.StatusOK, toUser(e))
}

// list serves GET /Users, with an optional filter and paging.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	match, err := parseFilter(q.Get("filter"))
	if err != nil {
		h.writeError(w, err)
		return
	}
	exts, err := h.deps.Store.ListExtensions(r.Context(), h.deps.Tenant)
	if err != nil {
		h.storeError(w, err)
		return
	}
	var users []*User
	for _, e := range exts {
		if u := toUser(e); match(u) {
			users = append(users, u)
		}
	}
	// startIndex counts from 1. A count of 0 asks for the total only.
	total := len(users)
	start, _ := strconv.Atoi(q.Get("startIndex"))
	start = max(start, 1)
	users = users[min(start-1, total):]
	if c, err := strconv.Atoi(q.Get("count")); err == nil && c >= 0 && c < len(users) {
		users = users[:c]
	}
	if users == nil {
		users = []*User{}
	}
	reply(w, http.StatusOK, map[string]any{"schemas": []string{schemaList}, "totalResults": total,
		"startIndex": start, "itemsPerPage": len(users), "Resources": users})
}

// create serves POST /Users.
func (h *Handler) create(r *http.Request, exts []store.Extension) (int, *User, error) {
	var u User
	if err := decode(r, &u); err != nil {
		return 0, nil, err
	}
	e := store.Extension{Enabled: true, SIPSecret: h.deps.Secret()}
	if err := h.apply(&e, &u, exts); err != nil {
		return 0, nil, err
	}
	id, err := h.deps.Store.AddExtension(r.Context(), h.deps.Tenant, e)
	if err != nil {
		return 0, nil, err
	}
	e.ID = id
	h.deps.Log.Info("scim: user added", "user", e.DirectoryUser, "number", e.Number)
	return http.StatusCreated, toUser(e), nil
}

// replace serves PUT /Users/{id}.
func (h *Handler) replace(r *http.Request, exts []store.Extension) (int, *User, error) {
	e, err := find(exts, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	var u User
	if err := decode(r, &u); err != nil {
		return 0, nil, err
	}
	return h.save(r.Context(), e, &u, exts)
}

// patch serves PATCH /Users/{id}.
func (h *Handler) patch(r *http.Request, exts []store.Extension) (int, *User, error) {
	e, err := find(exts, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	var req patchRequest
	if err := decode(r, &req); err != nil {
		return 0, nil, err
	}
	u := toUser(e)
	for _, op := range req.Operations {
		if err := u.applyOp(op); err != nil {
			return 0, nil, err
		}
	}
	return h.save(r.Context(), e, u, exts)
}

// save applies a user to its extension and writes it.
func (h *Handler) save(ctx context.Context, e store.Extension, u *User, exts []store.Extension) (int, *User, error) {
	if err := h.apply(&e, u, exts); err != nil {
		return 0, nil, err
	}
	if err := h.deps.Store.UpdateExtension(ctx, h.deps.Tenant, e); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, toUser(e), nil
}

// remove serves DELETE /Users/{id}. When the database keeps the
// extension (for example, a device line uses it), the extension is
// disabled and leaves the directory instead.
func (h *Handler) remove(r *http.Request, exts []store.Extension) (int, *User, error) {
	e, err := find(exts, r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	if err := h.deps.Store.DeleteExtension(r.Context(), h.deps.Tenant, e.ID); err != nil {
		h.deps.Log.Warn("scim: cannot remove the extension; disabled it", "number", e.Number, "err", err)
		e.Enabled, e.DirectoryUser, e.ExternalID = false, "", ""
		if err := h.deps.Store.UpdateExtension(r.Context(), h.deps.Tenant, e); err != nil {
			return 0, nil, err
		}
	}
	h.deps.Log.Info("scim: user removed", "number", e.Number)
	return http.StatusNoContent, nil, nil
}

// decode reads a JSON body of at most 1 MiB.
func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v); err != nil {
		return errorf(http.StatusBadRequest, "invalidSyntax", "the body is not valid JSON: %v", err)
	}
	return nil
}

// apply copies a user to an extension. It checks that the user name and
// the number are unique, and gives a new user a free number.
//
//   - e: the extension; its ID is 0 for a new user.
//   - exts: all extensions of the tenant.
func (h *Handler) apply(e *store.Extension, u *User, exts []store.Extension) error {
	if strings.TrimSpace(u.UserName) == "" {
		return errorf(http.StatusBadRequest, "invalidValue", "userName is necessary")
	}
	used := map[string]bool{}
	for _, o := range exts {
		if o.ID == e.ID {
			continue
		}
		if strings.EqualFold(o.DirectoryUser, u.UserName) {
			return errorf(http.StatusConflict, "uniqueness", "the user %q exists", u.UserName)
		}
		used[o.Number] = true
	}
	switch n := u.workPhone(); {
	case validNumber(n) && !used[n]:
		e.Number = n
	case validNumber(n):
		return errorf(http.StatusConflict, "uniqueness", "the number %s has an extension", n)
	case e.Number == "":
		for i := h.first; i <= h.last && e.Number == ""; i++ {
			if s := strconv.Itoa(i); !used[s] {
				e.Number = s
			}
		}
		if e.Number == "" {
			return errorf(http.StatusInsufficientStorage, "", "no number of the range is free")
		}
	}
	if e.SIPUser == "" {
		e.SIPUser = e.Number
	}
	e.DirectoryUser, e.ExternalID, e.Name = u.UserName, u.ExternalID, u.fullName()
	if u.Active != nil {
		e.Enabled = bool(*u.Active)
	}
	return nil
}

// validNumber tells if a phone number can be an extension number: 2 to
// 8 digits. A full phone number such as +1 555 0100 is not.
func validNumber(n string) bool {
	return len(n) >= 2 && len(n) <= 8 && strings.Trim(n, "0123456789") == ""
}

// serviceProviderConfig serves GET /ServiceProviderConfig.
func (h *Handler) serviceProviderConfig(w http.ResponseWriter, _ *http.Request) {
	no := map[string]bool{"supported": false}
	reply(w, http.StatusOK, map[string]any{
		"schemas": []string{schemaSPC}, "patch": map[string]bool{"supported": true},
		"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         map[string]any{"supported": true, "maxResults": 1000},
		"changePassword": no, "sort": no, "etag": no,
		"authenticationSchemes": []map[string]any{{"type": "oauthbearertoken", "name": "Bearer token",
			"description": "The token of the \"scim\" object", "primary": true}},
	})
}

// resourceTypes serves GET /ResourceTypes.
func (h *Handler) resourceTypes(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]any{"schemas": []string{schemaList}, "totalResults": 1, "Resources": []map[string]any{{
		"schemas": []string{schemaRT}, "id": "User", "name": "User", "endpoint": "/Users", "schema": schemaUser,
	}}})
}
