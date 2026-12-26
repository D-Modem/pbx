package web

import (
	"github.com/D-Modem/pbx/module"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Queue is the state of one call queue, for the queues page.
type Queue struct {
	Name    string
	Waiting int           // the callers that wait
	Longest time.Duration // the longest wait now
	Members []QueueMember
	// Level is the live service level in percent, of LevelCalls calls
	// in the window. Target is the lowest good level; 0 for none.
	Level      float64
	LevelCalls int
	Target     int
	// Seconds is the longest wait of a call in the service level.
	Seconds int
	// Goal is the daily target of the queue as a team on the
	// leaderboard; nil for none.
	Goal *module.TeamGoal
	// Callers are the waiting callers, in their order.
	Callers []QueueCaller
}

// QueueCaller is one waiting caller of a queue.
type QueueCaller struct {
	ID     int64  // the number of the caller in the queue, for Pick
	Number string // the caller ID number; empty if not known
	Name   string // the caller ID name, also from the CRM; empty if not known
	Wait   time.Duration
	Picked string // the member that picked the caller; empty for none
}

// Below tells if the service level is under its target.
func (q Queue) Below() bool { return q.Target > 0 && q.LevelCalls > 0 && q.Level < float64(q.Target) }

// QueueMember is one member of a queue.
type QueueMember struct {
	Target string // for example "sip:201"
	Agent  bool   // logged in with the agent feature code or the GUI; false for a member of the configuration
	Busy   bool   // on a queue call, or rings for one
	Calls  int    // the queue calls that the member took
	// State is the live state: "idle", "ringing", "on-call", "wrap-up"
	// or "paused". Since is when it started.
	State string
	Since time.Time
}

// stateNames are the names of the live states of the queue members on
// the pages.
var stateNames = map[string]string{
	"idle": "Free", "ringing": "Ringing", "on-call": "On a call", "wrap-up": "Wrap-up", "paused": "Paused",
}

// agentState returns the name of a live state of a queue member.
func agentState(state string) string {
	if n, ok := stateNames[state]; ok {
		return n
	}
	return state
}

// Campaign is the state of one outbound campaign, for the queues page.
type Campaign struct {
	Name      string
	Queue     string // the queue whose members take the calls
	Running   bool
	Pending   int // the numbers that wait for a try
	Calling   int // the numbers that ring, or wait for a member
	Connected int // the numbers that a member took
	Abandoned int // the numbers that answered when no member was free
	Failed    int // the numbers with no more tries
	Blocked   int // the numbers on the do-not-call list
}

// Queues are the call queues of D-PBX, for the queues page.
type Queues interface {
	// Queues returns the state of all queues, sorted by name.
	Queues() []Queue
	// SetAgent logs a member in (in true) or out of a queue.
	SetAgent(queue, target string, in bool) error
	// SetPaused pauses a member in all its queues, or ends the pause.
	SetPaused(target string, paused bool) error
	// Pick gives a waiting caller of a queue to a member.
	Pick(queue string, id int64, target string) error
	// Campaigns returns the outbound campaigns, sorted by name.
	Campaigns() []Campaign
	// SetCampaign starts (run true) or stops a campaign.
	SetCampaign(name string, run bool) error
	// AddNumbers adds numbers to a campaign, and returns the count of
	// the new numbers.
	AddNumbers(name string, numbers []string) (int, error)
}

// Room is one conference room that has members, for the conferences
// page.
type Room struct {
	Name    string
	Members []RoomMember
}

// RoomMember is one caller in a room.
type RoomMember struct {
	ID     int
	Who    string // the user or the caller ID
	Joined time.Time
	Muted  bool
}

// Conferences are the conference rooms of D-PBX, for the conferences
// page.
type Conferences interface {
	// Rooms returns the rooms that have members, sorted by name.
	Rooms() []Room
	// Mute mutes (on true) or unmutes a member, and tells if the room
	// has it.
	Mute(room string, id int, on bool) bool
	// Kick hangs up a member, and tells if the room has it.
	Kick(room string, id int) bool
	// Owned returns the rooms of a user (the owner of the rooms),
	// sorted by name, for the user portal.
	Owned(user string) []OwnedRoom
	// SetPIN sets the PIN of a room of a user: 4 to 12 digits, or ""
	// for no PIN.
	SetPIN(user, room, pin string) error
	// SetLocked locks or unlocks a room of a user.
	SetLocked(user, room string, on bool) error
}

// OwnedRoom is a room of a user, for the user portal.
type OwnedRoom struct {
	Name    string
	PIN     string // "" for none
	Locked  bool   // the room takes no new callers
	Members []RoomMember
}

// liveNotices are the messages of the queues and conferences pages
// after a change, by the "done" value of the query.
var liveNotices = map[string]string{
	"in":       "The agent is logged in.",
	"out":      "The agent is logged out.",
	"paused":   "The agent is paused in all queues.",
	"ready":    "The agent is ready for calls.",
	"muted":    "The member is muted.",
	"unmuted":  "The member can talk.",
	"kicked":   "The member is removed from the room.",
	"started":  "The campaign is started.",
	"stopped":  "The campaign is stopped. The calls that ring now go on.",
	"notfound": "The member is not in the room now.",
}

// liveRoutes registers the queues and conferences pages, for the parts
// that D-PBX has.
func (s *Server) liveRoutes() {
	if s.deps.Queues != nil {
		s.mux.HandleFunc("GET /queues", s.auth(s.queues))
		s.mux.HandleFunc("GET /queues/report", s.auth(s.queueReport))
		s.mux.HandleFunc("POST /queues/{name}/agents", s.auth(s.setAgent))
		s.mux.HandleFunc("POST /queues/pause", s.auth(s.setPaused))
		s.mux.HandleFunc("POST /campaigns/{name}", s.auth(s.setCampaign))
		s.mux.HandleFunc("POST /campaigns/{name}/numbers", s.auth(s.addNumbers))
	}
	if s.deps.Conferences != nil {
		s.mux.HandleFunc("GET /conferences", s.auth(s.conferences))
		s.mux.HandleFunc("POST /conferences/{room}/{id}", s.auth(s.roomMember))
	}
}

// livePage makes the page of the queues or the conferences, with the
// notice or the error of the query. The pages load again every 10
// seconds.
//
//   - title: the page title.
//   - items: the rows of the page.
func livePage(r *http.Request, title string, items any) page {
	q := r.URL.Query()
	return page{Title: title, Refresh: 10, Items: items, Notice: liveNotices[q.Get("done")], Error: q.Get("error")}
}

// queues shows each queue with its callers and members, and the
// outbound campaigns.
func (s *Server) queues(w http.ResponseWriter, r *http.Request) {
	p := livePage(r, "Queues", s.deps.Queues.Queues())
	p.Item = s.deps.Queues.Campaigns()
	if n := r.URL.Query().Get("added"); n != "" {
		if _, err := strconv.Atoi(n); err == nil {
			p.Notice = n + " new numbers are in the campaign."
		}
	}
	s.render(w, r, "queues", p)
}

// setCampaign starts or stops a campaign, as the form "run" ("1" or
// "0") tells.
func (s *Server) setCampaign(w http.ResponseWriter, r *http.Request) {
	name, run := r.PathValue("name"), r.PostFormValue("run") == "1"
	user, _, _ := s.sess.user(r)
	if err := s.deps.Queues.SetCampaign(name, run); err != nil {
		http.Redirect(w, r, "/queues?error="+url.QueryEscape("No change: "+err.Error()), http.StatusSeeOther)
		return
	}
	done := "stopped"
	if run {
		done = "started"
	}
	s.deps.Log.Info("web: campaign "+done, "user", user, "campaign", name)
	http.Redirect(w, r, "/queues?done="+done, http.StatusSeeOther)
}

// addNumbers adds the numbers of the form "numbers" to a campaign: one
// or more on each line, with spaces or commas between them.
func (s *Server) addNumbers(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	numbers := strings.FieldsFunc(r.PostFormValue("numbers"), func(c rune) bool {
		return c == ',' || c == ';' || c == ' ' || c == '\t' || c == '\r' || c == '\n'
	})
	if len(numbers) == 0 {
		http.Redirect(w, r, "/queues?error="+url.QueryEscape("Type one or more numbers."), http.StatusSeeOther)
		return
	}
	user, _, _ := s.sess.user(r)
	n, err := s.deps.Queues.AddNumbers(name, numbers)
	if err != nil {
		http.Redirect(w, r, "/queues?error="+url.QueryEscape("No numbers added: "+err.Error()), http.StatusSeeOther)
		return
	}
	s.deps.Log.Info("web: campaign numbers", "user", user, "campaign", name, "added", n)
	http.Redirect(w, r, "/queues?added="+strconv.Itoa(n), http.StatusSeeOther)
}

// setPaused pauses the member of the form "target" in all its queues,
// or ends the pause, as the form "paused" ("1" or "0") tells.
func (s *Server) setPaused(w http.ResponseWriter, r *http.Request) {
	target, paused := strings.TrimSpace(r.PostFormValue("target")), r.PostFormValue("paused") == "1"
	user, _, _ := s.sess.user(r)
	if err := s.deps.Queues.SetPaused(target, paused); err != nil {
		http.Redirect(w, r, "/queues?error="+url.QueryEscape("No change: "+err.Error()), http.StatusSeeOther)
		return
	}
	done := "ready"
	if paused {
		done = "paused"
	}
	s.deps.Log.Info("web: queue agent "+done, "user", user, "target", target)
	http.Redirect(w, r, "/queues?done="+done, http.StatusSeeOther)
}

// setAgent logs the member of the form "target" in or out of a queue,
// as the form "in" ("1" or "0") tells.
func (s *Server) setAgent(w http.ResponseWriter, r *http.Request) {
	name, target, in := r.PathValue("name"), strings.TrimSpace(r.PostFormValue("target")), r.PostFormValue("in") == "1"
	if target == "" {
		http.Redirect(w, r, "/queues?error="+url.QueryEscape("Type the target of the agent, for example sip:201."), http.StatusSeeOther)
		return
	}
	user, _, _ := s.sess.user(r)
	if err := s.deps.Queues.SetAgent(name, target, in); err != nil {
		s.deps.Log.Warn("web: queue agent", "user", user, "queue", name, "target", target, "err", err)
		http.Redirect(w, r, "/queues?error="+url.QueryEscape("No change: "+err.Error()), http.StatusSeeOther)
		return
	}
	done := "out"
	if in {
		done = "in"
	}
	s.deps.Log.Info("web: queue agent "+done, "user", user, "queue", name, "target", target)
	http.Redirect(w, r, "/queues?done="+done, http.StatusSeeOther)
}

// conferences shows each room with its members.
func (s *Server) conferences(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "conferences", livePage(r, "Conferences", s.deps.Conferences.Rooms()))
}

// roomMember mutes, unmutes or removes a member of a room, as the form
// "do" ("mute", "unmute" or "kick") tells.
func (s *Server) roomMember(w http.ResponseWriter, r *http.Request) {
	user, _, _ := s.sess.user(r)
	s.memberAction(w, r, user, "/conferences")
}

// memberAction does the action of the form "do" ("mute", "unmute" or
// "kick") on the member of the path, and goes back to a page with the
// result. The caller checks that the user can change the room.
//
//   - user: the user of the GUI, for the log.
//   - back: the page to go back to.
func (s *Server) memberAction(w http.ResponseWriter, r *http.Request, user, back string) {
	room := r.PathValue("room")
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	c := s.deps.Conferences
	var found bool
	done := r.PostFormValue("do")
	switch done {
	case "mute":
		found, done = c.Mute(room, id, true), "muted"
	case "unmute":
		found, done = c.Mute(room, id, false), "unmuted"
	case "kick":
		found, done = c.Kick(room, id), "kicked"
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if !found {
		done = "notfound"
	} else {
		s.deps.Log.Info("web: conference "+done, "user", user, "room", room, "member", id)
	}
	http.Redirect(w, r, back+"?done="+done, http.StatusSeeOther)
}
