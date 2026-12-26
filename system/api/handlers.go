package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// Call is a call in the JSON of the API.
type Call struct {
	ID      string    `json:"id"`
	From    string    `json:"from"`
	Trunk   string    `json:"trunk,omitempty"`
	Context string    `json:"context"`
	Dest    string    `json:"dest"`
	App     string    `json:"app"`
	Start   time.Time `json:"start"`
}

// listCalls answers GET /api/v1/calls: the calls that run now.
func (s *Server) listCalls(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Calls == nil {
		notImplemented(w)
		return
	}
	out := []Call{}
	for _, c := range s.deps.Calls() {
		out = append(out, Call{ID: c.ID, From: c.From, Trunk: c.Trunk, Context: c.Context, Dest: c.Dest, App: c.App, Start: c.Start})
	}
	writeJSON(w, http.StatusOK, out)
}

// endCall answers DELETE /api/v1/calls/{id}: hang up a call.
func (s *Server) endCall(w http.ResponseWriter, r *http.Request) {
	if s.deps.EndCall == nil {
		notImplemented(w)
		return
	}
	if !s.deps.EndCall(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, "no such call")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// redirectReq is the body of POST /api/v1/calls/{id}/redirect.
type redirectReq struct {
	Exten   string `json:"exten"`   // the number to move the call to
	Context string `json:"context"` // the context of the number; default the context of the call
}

// redirect answers POST /api/v1/calls/{id}/redirect: move a call to a
// number, for example the phone of a user or a parking space.
func (s *Server) redirect(w http.ResponseWriter, r *http.Request) {
	if s.deps.Redirect == nil {
		notImplemented(w)
		return
	}
	var req redirectReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return
	}
	if req.Exten == "" {
		writeError(w, http.StatusBadRequest, `"exten" is necessary`)
		return
	}
	if !s.deps.Redirect(r.PathValue("id"), req.Context, req.Exten) {
		writeError(w, http.StatusNotFound, "no such call")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// originateReq is the body of POST /api/v1/originate.
type originateReq struct {
	Target  string `json:"target"`  // what to dial first, for example "sip:201"
	Exten   string `json:"exten"`   // the number to route the answered leg to
	Context string `json:"context"` // the context of the route; default Config.Context
	Caller  string `json:"caller"`  // the user of the route; default "api"
	Ring    int    `json:"ring"`    // ring seconds; default 30, at most 300
}

// originate answers POST /api/v1/originate: dial a target and, when it
// answers, route it to a number. It returns when the target answers.
func (s *Server) originate(w http.ResponseWriter, r *http.Request) {
	if s.deps.Originate == nil {
		notImplemented(w)
		return
	}
	var req originateReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return
	}
	if req.Target == "" || req.Exten == "" || !strings.Contains(req.Target, ":") {
		writeError(w, http.StatusBadRequest, `"target" (for example "sip:201") and "exten" are necessary`)
		return
	}
	if req.Context == "" {
		req.Context = s.cfg.Context
	}
	if req.Caller == "" {
		req.Caller = "api"
	}
	ring := 30 * time.Second
	if req.Ring > 0 {
		ring = time.Duration(min(req.Ring, 300)) * time.Second
	}
	caller := guard.Caller{User: req.Caller, Authenticated: true, Context: req.Context}
	id, _, err := s.deps.Originate(req.Target, req.Exten, caller, ring)
	if err != nil {
		status := http.StatusBadGateway
		if de, ok := errors.AsType[*module.DialError](err); ok {
			writeJSON(w, status, map[string]any{"error": de.Text, "cause": de.Cause})
			return
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// registrations answers GET /api/v1/registrations, sorted by user.
func (s *Server) registrations(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Registrations == nil {
		notImplemented(w)
		return
	}
	out := s.deps.Registrations()
	if out == nil {
		out = []Registration{}
	}
	slices.SortFunc(out, func(a, b Registration) int { return strings.Compare(a.User, b.User) })
	writeJSON(w, http.StatusOK, out)
}

// voicemail answers GET /api/v1/voicemail/{box}: the message counts.
func (s *Server) voicemail(w http.ResponseWriter, r *http.Request) {
	if s.deps.Voicemail == nil {
		notImplemented(w)
		return
	}
	box := r.PathValue("box")
	if !s.deps.Voicemail.HasMailbox(box) {
		writeError(w, http.StatusNotFound, "no such box")
		return
	}
	n, o := s.deps.Voicemail.Counts(box)
	writeJSON(w, http.StatusOK, map[string]any{"box": box, "new": n, "old": o})
}

// conferences answers GET /api/v1/conferences: the rooms that have
// members, sorted by name.
func (s *Server) conferences(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Conferences == nil {
		notImplemented(w)
		return
	}
	out := s.deps.Conferences()
	if out == nil {
		out = []Conference{}
	}
	writeJSON(w, http.StatusOK, out)
}

// queues answers GET /api/v1/queues: the state of the call queues,
// sorted by name.
func (s *Server) queues(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Queues == nil {
		notImplemented(w)
		return
	}
	out := s.deps.Queues()
	if out == nil {
		out = []Queue{}
	}
	writeJSON(w, http.StatusOK, out)
}

// schedules answers GET /api/v1/schedules: the time condition
// schedules, sorted by name.
func (s *Server) schedules(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Schedules == nil {
		notImplemented(w)
		return
	}
	out := s.deps.Schedules()
	if out == nil {
		out = []Schedule{}
	}
	writeJSON(w, http.StatusOK, out)
}

// setSchedule answers PUT /api/v1/schedules/{name} with the body
// {"override": "open"}: day and night mode.
func (s *Server) setSchedule(w http.ResponseWriter, r *http.Request) {
	if s.deps.SetSchedule == nil {
		notImplemented(w)
		return
	}
	var body struct {
		Override string `json:"override"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON")
		return
	}
	if err := s.deps.SetSchedule(r.PathValue("name"), body.Override); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// reload answers POST /api/v1/reload: apply the configuration again.
func (s *Server) reload(w http.ResponseWriter, r *http.Request) {
	if s.deps.Reload == nil {
		notImplemented(w)
		return
	}
	if err := s.deps.Reload(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// reminders answers GET /api/v1/reminders: the wake-up and reminder
// calls, sorted by time.
func (s *Server) reminders(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Reminders == nil {
		notImplemented(w)
		return
	}
	out := s.deps.Reminders()
	if out == nil {
		out = []Reminder{}
	}
	writeJSON(w, http.StatusOK, out)
}

// reminderResults answers GET /api/v1/reminders/results: the results
// of the reminder calls, the oldest first.
func (s *Server) reminderResults(w http.ResponseWriter, _ *http.Request) {
	if s.deps.ReminderResults == nil {
		notImplemented(w)
		return
	}
	out := s.deps.ReminderResults()
	if out == nil {
		out = []ReminderResult{}
	}
	writeJSON(w, http.StatusOK, out)
}

// aiServers answers GET /api/v1/ai: the AI servers and their state.
func (s *Server) aiServers(w http.ResponseWriter, _ *http.Request) {
	if s.deps.AIServers == nil {
		notImplemented(w)
		return
	}
	out := s.deps.AIServers()
	if out == nil {
		out = []AIServer{}
	}
	writeJSON(w, http.StatusOK, out)
}

// addReminder answers POST /api/v1/reminders with the body
// {"user": "201", "at": "2027-01-05T09:00:00-06:00", "text": "..."}.
// A target, for example "sip:+15551234567@pstn", calls a number
// outside.
func (s *Server) addReminder(w http.ResponseWriter, r *http.Request) {
	if s.deps.AddReminder == nil {
		notImplemented(w)
		return
	}
	var req Reminder
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return
	}
	switch {
	case req.User == "" && req.Target == "":
		writeError(w, http.StatusBadRequest, `"user" or "target" is necessary`)
		return
	case req.Target != "" && !strings.Contains(req.Target, ":"):
		writeError(w, http.StatusBadRequest, `"target" must be a dial target, for example "sip:201"`)
		return
	case req.At.IsZero():
		writeError(w, http.StatusBadRequest, `"at" is necessary`)
		return
	case len(req.Text) > 1000:
		writeError(w, http.StatusBadRequest, `"text" is too long`)
		return
	}
	req.ID = ""
	id, err := s.deps.AddReminder(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// deleteReminder answers DELETE /api/v1/reminders/{id}.
func (s *Server) deleteReminder(w http.ResponseWriter, r *http.Request) {
	if s.deps.DeleteReminder == nil {
		notImplemented(w)
		return
	}
	if !s.deps.DeleteReminder(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, "no such call")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// campaigns answers GET /api/v1/campaigns: the outbound campaigns.
func (s *Server) campaigns(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Campaigns == nil {
		notImplemented(w)
		return
	}
	out := s.deps.Campaigns()
	if out == nil {
		out = []Campaign{}
	}
	writeJSON(w, http.StatusOK, out)
}

// campaign checks that the {name} of a campaign endpoint exists, and
// writes 501 or 404 if not.
//
//   - have: the function of the endpoint is set.
func (s *Server) campaign(w http.ResponseWriter, r *http.Request, have bool) (string, bool) {
	if s.deps.Campaigns == nil || !have {
		notImplemented(w)
		return "", false
	}
	name := r.PathValue("name")
	if !slices.ContainsFunc(s.deps.Campaigns(), func(c Campaign) bool { return c.Name == name }) {
		writeError(w, http.StatusNotFound, "no such campaign")
		return "", false
	}
	return name, true
}

// setCampaign answers PUT /api/v1/campaigns/{name} with the body
// {"running": true} or {"running": false}.
func (s *Server) setCampaign(w http.ResponseWriter, r *http.Request) {
	name, ok := s.campaign(w, r, s.deps.SetCampaign != nil)
	if !ok {
		return
	}
	var body struct {
		Running *bool `json:"running"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || body.Running == nil {
		writeError(w, http.StatusBadRequest, `the body must be {"running": true} or {"running": false}`)
		return
	}
	if err := s.deps.SetCampaign(name, *body.Running); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setMember answers PUT /api/v1/queues/members/{target} with the body
// {"paused": true} or {"paused": false}: it pauses the member in all its
// queues, or ends the pause.
func (s *Server) setMember(w http.ResponseWriter, r *http.Request) {
	if s.deps.SetPaused == nil {
		notImplemented(w)
		return
	}
	var body struct {
		Paused *bool `json:"paused"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || body.Paused == nil {
		writeError(w, http.StatusBadRequest, `the body must be {"paused": true} or {"paused": false}`)
		return
	}
	if err := s.deps.SetPaused(r.PathValue("target"), *body.Paused); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// campaignNumbers answers GET /api/v1/campaigns/{name}/numbers: the
// numbers and their results.
func (s *Server) campaignNumbers(w http.ResponseWriter, r *http.Request) {
	name, ok := s.campaign(w, r, s.deps.CampaignNumbers != nil)
	if !ok {
		return
	}
	out, err := s.deps.CampaignNumbers(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if out == nil {
		out = []CampaignNumber{}
	}
	writeJSON(w, http.StatusOK, out)
}

// maxNumbers is the most numbers in one POST.
const maxNumbers = 100000

// addNumbers answers POST /api/v1/campaigns/{name}/numbers with the
// body {"numbers": ["+15551234567", ...]}.
func (s *Server) addNumbers(w http.ResponseWriter, r *http.Request) {
	name, ok := s.campaign(w, r, s.deps.AddNumbers != nil)
	if !ok {
		return
	}
	var body struct {
		Numbers []string `json:"numbers"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return
	}
	if len(body.Numbers) == 0 || len(body.Numbers) > maxNumbers {
		writeError(w, http.StatusBadRequest, `"numbers" must have 1 to 100000 numbers`)
		return
	}
	n, err := s.deps.AddNumbers(name, body.Numbers)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"added": n})
}

// clearNumbers answers DELETE /api/v1/campaigns/{name}/numbers: it
// removes the numbers that do not ring now.
func (s *Server) clearNumbers(w http.ResponseWriter, r *http.Request) {
	name, ok := s.campaign(w, r, s.deps.ClearNumbers != nil)
	if !ok {
		return
	}
	if err := s.deps.ClearNumbers(name); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// doors answers GET /api/v1/doors: the names of the doors.
func (s *Server) doors(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Doors == nil {
		notImplemented(w)
		return
	}
	out := s.deps.Doors()
	if out == nil {
		out = []string{}
	}
	writeJSON(w, http.StatusOK, out)
}

// openDoor answers POST /api/v1/doors/{name}/open: 204 when the door
// opens, 404 for an unknown door, 502 when the station fails.
func (s *Server) openDoor(w http.ResponseWriter, r *http.Request) {
	if s.deps.Doors == nil || s.deps.OpenDoor == nil {
		notImplemented(w)
		return
	}
	name := r.PathValue("name")
	if !slices.Contains(s.deps.Doors(), name) {
		writeError(w, http.StatusNotFound, "no such door")
		return
	}
	if err := s.deps.OpenDoor(r.Context(), name); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// alerts answers GET /api/v1/alerts: the names of the alerts.
func (s *Server) alerts(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Alerts == nil {
		notImplemented(w)
		return
	}
	out := s.deps.Alerts()
	if out == nil {
		out = []string{}
	}
	writeJSON(w, http.StatusOK, out)
}

// sendAlert answers POST /api/v1/alerts/{name}/send: 202 when the alert
// starts, 404 for an unknown alert.
func (s *Server) sendAlert(w http.ResponseWriter, r *http.Request) {
	if s.deps.Alerts == nil || s.deps.SendAlert == nil {
		notImplemented(w)
		return
	}
	name := r.PathValue("name")
	if !slices.Contains(s.deps.Alerts(), name) {
		writeError(w, http.StatusNotFound, "no such alert")
		return
	}
	if err := s.deps.SendAlert(r.Context(), name, "api"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// hotDesks answers GET /api/v1/hotdesks: the users at shared phones,
// sorted by desk.
func (s *Server) hotDesks(w http.ResponseWriter, _ *http.Request) {
	if s.deps.HotDesks == nil {
		notImplemented(w)
		return
	}
	out := s.deps.HotDesks()
	if out == nil {
		out = []HotDesk{}
	}
	writeJSON(w, http.StatusOK, out)
}

// hotLogout answers DELETE /api/v1/hotdesks/{desk}: it logs out the
// user of the desk.
func (s *Server) hotLogout(w http.ResponseWriter, r *http.Request) {
	if s.deps.HotLogout == nil {
		notImplemented(w)
		return
	}
	desk := r.PathValue("desk")
	if !s.deps.HotLogout(desk) {
		writeError(w, http.StatusNotFound, "no user at the desk")
		return
	}
	s.deps.Log.Info("api: hot desk logout", "desk", desk)
	w.WriteHeader(http.StatusNoContent)
}

// cluster answers GET /api/v1/cluster: the nodes of the cluster, this
// node first.
func (s *Server) cluster(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Cluster == nil {
		notImplemented(w)
		return
	}
	writeJSON(w, http.StatusOK, s.deps.Cluster())
}
