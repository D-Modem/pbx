// Package api is the control API of D-PBX: HTTP with JSON, for other
// programs. It lists and ends calls, starts calls (originate), shows
// the registrations and the voicemail counts, applies the
// configuration again, and sends the call events as a stream
// (Server-Sent Events).
//
// Each request needs a bearer token. The configuration keeps only the
// SHA-256 of each token.
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/intercept"
	"github.com/D-Modem/pbx/service/analytics"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/prepaid"
	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/health"
)

// Config is the "api" object of the configuration file.
type Config struct {
	// Addr is the listen address; default "127.0.0.1:8090".
	Addr string `json:"addr"`
	// Network is the network (from "networks") to listen on, usually
	// the management network. dpbx puts its address in Addr and keeps
	// the port of Addr.
	Network string `json:"network"`
	// Tokens are the SHA-256 hashes (hex) of the bearer tokens that
	// may use the API. Make one with "dpbx -hash-token".
	Tokens []string `json:"tokens"`
	// Context is the dialplan context of originated calls; default
	// "local".
	Context string `json:"context"`
	// HooksFile is a JSON file for the webhooks that clients make with
	// POST /api/v1/hooks. Empty: they stop at a restart.
	HooksFile string `json:"hooks_file"`
	// HooksAllow are the private or local networks (CIDR) that the
	// webhooks of POST /api/v1/hooks can reach. Empty: only public
	// addresses.
	HooksAllow []string `json:"hooks_allow"`
}

// Registration is the current address of a registered SIP user.
type Registration struct {
	User    string    `json:"user"`
	Contact string    `json:"contact"`
	Source  string    `json:"source"`
	Network string    `json:"network,omitempty"`
	Expires time.Time `json:"expires"`
}

// Conference is a conference room that has members.
type Conference struct {
	Name    string `json:"name"`
	Members int    `json:"members"`
}

// Queue is the state of a call queue. The fields are those of
// dial.QueueStatus.
type Queue struct {
	Name    string        `json:"name"`
	Waiting int           `json:"waiting"`
	Longest int           `json:"longest"`
	Members []QueueMember `json:"members"`
	// The live service level: Level percent of Calls calls in the last
	// Window minutes were answered in Seconds or less. Target is the
	// level of the alarm; 0 for none.
	Level   float64 `json:"service_level"`
	Calls   int     `json:"service_calls"`
	Seconds int     `json:"service_seconds"`
	Target  int     `json:"service_target,omitempty"`
	Window  int     `json:"service_window"`
}

// QueueMember is one member of a call queue.
type QueueMember struct {
	Target  string `json:"target"`
	Dynamic bool   `json:"dynamic"`
	Busy    bool   `json:"busy"`
	Calls   int    `json:"calls"`
	// Skills are the skills of the member and their levels; empty
	// for none.
	Skills map[string]int `json:"skills,omitempty"`
	// State is the live state: idle, ringing, on-call, wrap-up or
	// paused. Since is when it started.
	State string    `json:"state"`
	Since time.Time `json:"since"`
}

// Campaign is the state of an outbound campaign of a queue. The fields
// are those of dial.CampaignStatus.
type Campaign struct {
	Name      string `json:"name"`
	Queue     string `json:"queue"`
	Running   bool   `json:"running"`
	Pending   int    `json:"pending"`
	Calling   int    `json:"calling"`
	Connected int    `json:"connected"`
	Abandoned int    `json:"abandoned"`
	Failed    int    `json:"failed"`
	Blocked   int    `json:"blocked"`
	Machine   int    `json:"machine"` // answered by an answering machine (amd)
}

// CampaignNumber is one number of a campaign and its result. The
// fields are those of dial.Number.
type CampaignNumber struct {
	Number string    `json:"number"`
	State  string    `json:"state"`
	Tries  int       `json:"tries"`
	Cause  int       `json:"cause,omitempty"`
	Agent  string    `json:"agent,omitempty"`
	Next   time.Time `json:"next,omitzero"`
	Ended  time.Time `json:"ended,omitzero"`
}

// Schedule is the state of a time condition schedule.
type Schedule struct {
	Name     string `json:"name"`
	Open     bool   `json:"open"`     // open now, with the override
	Override string `json:"override"` // "auto", "open" or "closed"
}

// Reminder is a wake-up or reminder call. The fields are those of
// wakeup.Call.
type Reminder struct {
	ID     string    `json:"id"`
	User   string    `json:"user"`             // the user or number to call
	Target string    `json:"target,omitempty"` // a dial target in place of the user, for example "sip:+15551234567@pstn"
	At     time.Time `json:"at"`               // the time of the call (RFC 3339)
	Daily  bool      `json:"daily"`
	Text   string    `json:"text"` // the text of the reminder; empty for a wake-up call
	// Appointment asks the person to confirm with 1 or cancel with 2
	// (appointment reminder).
	Appointment bool `json:"appointment,omitempty"`
}

// ReminderResult is the result of one reminder call. The fields are
// those of wakeup.Result.
type ReminderResult struct {
	ID          string    `json:"id"`
	User        string    `json:"user"`
	Target      string    `json:"target,omitempty"`
	Text        string    `json:"text"`
	Appointment bool      `json:"appointment,omitempty"`
	Tag         string    `json:"tag,omitempty"` // the program that added the call, for example "hotel"
	Result      string    `json:"result"`        // heard, confirmed, canceled, reschedule, nokey, machine or noanswer
	Tries       int       `json:"tries"`
	Time        time.Time `json:"time"`
}

// AIServer is the state of one AI server. The fields are those of
// ai.Status.
type AIServer struct {
	URL      string   `json:"url"`
	Tasks    []string `json:"tasks,omitempty"`  // asr, tts and llm; empty: all
	Up       bool     `json:"up"`               // false: the server failed and is down for a short time
	Active   int64    `json:"active"`           // the requests that run now
	Requests int64    `json:"requests"`         // all requests since the start
	Failures int64    `json:"failures"`         // the requests that failed
	Models   string   `json:"models,omitempty"` // the download of the models: pulling, ready or "failed: ..."
}

// HotDesk is a user that is logged in at a shared phone (app.hotdesk).
type HotDesk struct {
	Desk  string    `json:"desk"`           // the device account of the phone
	User  string    `json:"user"`           // the user that is logged in
	Since time.Time `json:"since"`          // when the user logged in
	Until time.Time `json:"until,omitzero"` // when the log-in ends; absent for no end
}

// ClusterNode is one node of a cluster of D-PBX servers.
type ClusterNode struct {
	Name     string    `json:"name"`
	Self     bool      `json:"self"`     // the node that answers
	Up       bool      `json:"up"`       // the node sends heartbeats
	Active   bool      `json:"active"`   // the node has the active role
	Priority int       `json:"priority"` // the priority of the node
	LastSeen time.Time `json:"last_seen,omitzero"`
}

// Deps are what the API uses from the rest of D-PBX. A nil function
// turns its endpoint off (501).
type Deps struct {
	Log *slog.Logger
	// Calls lists the calls that run now.
	Calls func() []core.CallInfo
	// EndCall ends a call by ID, and tells if it was found.
	EndCall func(id string) bool
	// Hotel is the rooms of app.hotel.
	Hotel Hotel
	// Prepaid returns the accounts of app.prepaid; nil, or a nil
	// result, for no app.prepaid.
	Prepaid func() *prepaid.Store
	// Changes returns the changed numbers of app.intercept; nil, or a
	// nil result, for no app.intercept.
	Changes func() *intercept.Changes
	// Redirect moves a call by ID to a number, and tells if it was
	// found (core.Dialplan.Redirect).
	Redirect func(id, context, exten string) bool
	// Originate dials a target and routes it to a number when it
	// answers (core.Switch.Originate).
	Originate func(target, dest string, caller guard.Caller, ring time.Duration) (string, <-chan error, error)
	// Registrations lists the SIP registrations.
	Registrations func() []Registration
	// Voicemail gives the counts of the boxes; nil for no voicemail.
	Voicemail module.Voicemail
	// Conferences lists the conference rooms that have members.
	Conferences func() []Conference
	// Queues lists the call queues.
	Queues func() []Queue
	// Schedules lists the time condition schedules.
	Schedules func() []Schedule
	// SetSchedule sets the override of a schedule: "open", "closed",
	// "auto" or "toggle".
	SetSchedule func(name, mode string) error
	// Reminders lists the wake-up and reminder calls (app.wakeup).
	Reminders func() []Reminder
	// AddReminder schedules a reminder call and returns its ID.
	AddReminder func(r Reminder) (string, error)
	// ReminderResults lists the results of the reminder calls, the
	// oldest first.
	ReminderResults func() []ReminderResult
	// AIServers lists the AI servers and their state.
	AIServers func() []AIServer
	// DeleteReminder removes a wake-up or reminder call, and tells if
	// it was found.
	DeleteReminder func(id string) bool
	// Campaigns lists the outbound campaigns (app.queue), sorted.
	Campaigns func() []Campaign
	// CampaignNumbers returns the numbers of a campaign and their
	// results.
	CampaignNumbers func(name string) ([]CampaignNumber, error)
	// AddNumbers adds numbers to a campaign and returns the count of
	// the new numbers.
	AddNumbers func(name string, numbers []string) (int, error)
	// ClearNumbers removes the numbers that do not ring now.
	ClearNumbers func(name string) error
	// SetCampaign starts or stops a campaign.
	SetCampaign func(name string, run bool) error
	// SetPaused pauses a queue member in all its queues, or ends the
	// pause.
	SetPaused func(target string, paused bool) error
	// Phones controls the calls of the desk phones; nil answers 501.
	Phones PhoneControl
	// Doors lists the names of the doors (app.door), sorted.
	Doors func() []string
	// OpenDoor opens a door. The name is one of Doors.
	OpenDoor func(ctx context.Context, name string) error
	// Alerts lists the names of the mass notifications (app.alert),
	// sorted.
	Alerts func() []string
	// SendAlert sends an alert. The name is one of Alerts.
	SendAlert func(ctx context.Context, name, by string) error
	// HotDesks lists the users at shared phones (app.hotdesk).
	HotDesks func() []HotDesk
	// HotLogout logs out the user of a desk, and tells if a user was
	// logged in.
	HotLogout func(desk string) bool
	// Cluster lists the nodes of the cluster, this node first.
	Cluster func() []ClusterNode
	// Reload applies the configuration again.
	Reload func(ctx context.Context) error
	// Events gets the call events for the stream.
	Events *Hub
	// Hooks keeps the webhooks that clients make with the API (REST
	// hooks for Zapier, Make and n8n); nil for none.
	Hooks Hooks
	// Alarms are the system alarms; nil for none.
	Alarms *alarm.Board
	// Health returns the last run of each health check; nil for none.
	Health func() []health.State
	// Analytics returns the call analytics of the calls that started
	// at or after from and before to; nil for none.
	Analytics func(ctx context.Context, from, to time.Time) (analytics.Summary, error)
}

// Server is the HTTP server of the API.
type Server struct {
	cfg    Config
	deps   Deps
	tokens [][sha256.Size]byte
	ban    *guard.Banlist // failed tokens by IP address
	mux    *http.ServeMux
}

// New checks the configuration and makes the server.
func New(cfg Config, deps Deps) (*Server, error) {
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:8090"
	}
	if cfg.Context == "" {
		cfg.Context = core.ContextLocal
	}
	if deps.Log == nil {
		deps.Log = slog.New(slog.DiscardHandler)
	}
	s := &Server{cfg: cfg, deps: deps, ban: guard.NewBanlist(5, 10*time.Minute, time.Hour, nil), mux: http.NewServeMux()}
	if len(cfg.Tokens) == 0 {
		return nil, errors.New(`api: "tokens" is empty: make one with dpbx -hash-token`)
	}
	for i, t := range cfg.Tokens {
		b, err := hex.DecodeString(strings.TrimPrefix(t, "sha256:"))
		if err != nil || len(b) != sha256.Size {
			return nil, fmt.Errorf("api: tokens[%d] is not a SHA-256 in hex", i)
		}
		s.tokens = append(s.tokens, [sha256.Size]byte(b))
	}
	s.routes()
	return s, nil
}

// HashToken returns the value for "tokens" of a token.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// routes registers the endpoints.
func (s *Server) routes() {
	s.handle("GET /api/v1/calls", s.listCalls)
	s.handle("DELETE /api/v1/calls/{id}", s.endCall)
	s.handle("POST /api/v1/calls/{id}/redirect", s.redirect)
	s.handle("POST /api/v1/originate", s.originate)
	s.handle("GET /api/v1/registrations", s.registrations)
	s.handle("GET /api/v1/voicemail/{box}", s.voicemail)
	s.handle("GET /api/v1/conferences", s.conferences)
	s.handle("GET /api/v1/queues", s.queues)
	s.handle("PUT /api/v1/queues/members/{target}", s.setMember)
	s.handle("GET /api/v1/schedules", s.schedules)
	s.handle("PUT /api/v1/schedules/{name}", s.setSchedule)
	s.handle("GET /api/v1/reminders", s.reminders)
	s.handle("GET /api/v1/reminders/results", s.reminderResults)
	s.handle("POST /api/v1/reminders", s.addReminder)
	s.handle("DELETE /api/v1/reminders/{id}", s.deleteReminder)
	s.handle("GET /api/v1/campaigns", s.campaigns)
	s.handle("PUT /api/v1/campaigns/{name}", s.setCampaign)
	s.handle("GET /api/v1/campaigns/{name}/numbers", s.campaignNumbers)
	s.handle("POST /api/v1/campaigns/{name}/numbers", s.addNumbers)
	s.handle("DELETE /api/v1/campaigns/{name}/numbers", s.clearNumbers)
	s.handle("GET /api/v1/doors", s.doors)
	s.handle("POST /api/v1/doors/{name}/open", s.openDoor)
	s.handle("GET /api/v1/alerts", s.alerts)
	s.handle("POST /api/v1/alerts/{name}/send", s.sendAlert)
	s.handle("POST /api/v1/phones/{user}/{action}", s.phoneAction)
	s.handle("GET /api/v1/hotdesks", s.hotDesks)
	s.handle("DELETE /api/v1/hotdesks/{desk}", s.hotLogout)
	s.handle("GET /api/v1/cluster", s.cluster)
	s.handle("GET /api/v1/ai", s.aiServers)
	s.handle("GET /api/v1/rooms", s.rooms)
	s.handle("POST /api/v1/rooms/{room}/checkin", s.checkIn)
	s.handle("POST /api/v1/rooms/{room}/checkout", s.checkOut)
	s.handle("PUT /api/v1/rooms/{room}", s.setRoom)
	s.handle("GET /api/v1/prepaid", s.prepaidAccounts)
	s.handle("PUT /api/v1/prepaid/{id}", s.putPrepaid)
	s.handle("POST /api/v1/prepaid/{id}/topup", s.topUp)
	s.handle("DELETE /api/v1/prepaid/{id}", s.deletePrepaid)
	s.handle("GET /api/v1/changed-numbers", s.changedNumbers)
	s.handle("PUT /api/v1/changed-numbers/{old}", s.putChange)
	s.handle("DELETE /api/v1/changed-numbers/{old}", s.deleteChange)
	s.handle("POST /api/v1/reload", s.reload)
	s.handle("GET /api/v1/events", s.events)
	s.handle("GET /api/v1/events/recent", s.recentEvents)
	s.handle("GET /api/v1/hooks", s.listHooks)
	s.handle("POST /api/v1/hooks", s.addHook)
	s.handle("DELETE /api/v1/hooks/{id}", s.deleteHook)
	s.handle("GET /api/v1/alarms", s.alarms)
	s.handle("GET /api/v1/alarms/log", s.alarmLog)
	s.handle("POST /api/v1/alarms/{id}/ack", s.ackAlarm)
	s.handle("GET /api/v1/health", s.health)
	s.handle("GET /api/v1/analytics", s.analytics)
}

// handle registers an endpoint behind the token check.
func (s *Server) handle(pattern string, h func(http.ResponseWriter, *http.Request)) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(w, r) {
			return
		}
		h(w, r)
	})
}

// ServeHTTP serves a request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// authorized checks the bearer token. A source with too many bad
// tokens is banned for an hour.
func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if s.ban.Banned(ip) {
		writeError(w, http.StatusTooManyRequests, "too many bad tokens")
		return false
	}
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if ok {
		h := sha256.Sum256([]byte(tok))
		match := 0
		for _, t := range s.tokens {
			match |= subtle.ConstantTimeCompare(h[:], t[:])
		}
		if match == 1 {
			s.ban.Success(ip)
			return true
		}
	}
	if s.ban.Fail(ip) {
		s.deps.Log.Warn("api: source banned after bad tokens", "ip", ip)
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="dpbx"`)
	writeError(w, http.StatusUnauthorized, "bad or missing token")
	return false
}

// Listen opens the listen address.
func (s *Server) Listen() (net.Listener, error) { return net.Listen("tcp", s.cfg.Addr) }

// Serve serves the API on l until ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	s.deps.Log.Info("api: ready", "addr", l.Addr().String())
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// writeJSON writes a value as JSON with a status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeError writes {"error": msg}.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// notImplemented writes 501 for an endpoint that this server has not.
func notImplemented(w http.ResponseWriter) {
	writeError(w, http.StatusNotImplemented, "not available on this server")
}
