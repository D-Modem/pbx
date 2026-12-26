package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
)

// Meet is the SIP channel for the meeting page of the user portal.
type Meet interface {
	// MeetPass makes a one-time SIP password of a user, good for one
	// INVITE for a short time.
	MeetPass(user string) string
}

// MeetConfig is the meeting page of the user portal: a video meeting in
// the browser, at /phone/meet/<room>. The browser calls the number of
// the room with SIP over WebSocket and WebRTC.
type MeetConfig struct {
	// WebSocket is the URL of the SIP WebSocket socket, as the browser
	// sees it, for example "wss://pbx.example.com:8089". Empty: no
	// meeting page.
	WebSocket string `json:"websocket"`
	// TURN are the TURN and STUN servers of the browser, for a browser
	// that cannot send UDP to D-PBX. Empty: the browser uses only its
	// own addresses.
	TURN []ICEServer `json:"turn"`
}

// ICEServer is one STUN or TURN server for the browser, as in the
// RTCIceServer of the WebRTC API.
type ICEServer struct {
	URLs       []string `json:"urls"`                 // for example "turn:turn.example.com:3478"
	Username   string   `json:"username,omitempty"`   // for TURN
	Credential string   `json:"credential,omitempty"` // for TURN
}

// meetRoom is the pattern of a room number on the meeting page: what a
// SIP URI user part can hold with no escapes.
var meetRoom = regexp.MustCompile(`^[0-9A-Za-z*#+._-]{1,32}$`)

// meetView is the data of the meeting page and of the browser phone.
type meetView struct {
	Room      string // the room of a meeting; empty on the browser phone
	Number    string // the number to call on the browser phone, or empty
	WebSocket string
	ICE       string // the ICE servers in JSON
	Domain    string // the host of the SIP URIs
}

// meetRoutes registers the meeting page of the user portal.
func (s *Server) meetRoutes() {
	if s.deps.Meet == nil || s.cfg.Meet.WebSocket == "" {
		return
	}
	s.mux.HandleFunc("GET /phone/meet", s.phoneAuth(s.meetForm))
	s.mux.HandleFunc("GET /phone/meet/{room}", s.phoneAuth(s.meetPage))
	s.mux.HandleFunc("POST /phone/meet/{room}/pass", s.phoneAuth(s.meetPass))
	s.mux.HandleFunc("GET /phone/call", s.phoneAuth(s.callPage))
	s.mux.HandleFunc("POST /phone/call/pass", s.phoneAuth(s.callPass))
}

// meetForm sends the form of the portal page ("room") to the meeting
// page of the room.
func (s *Server) meetForm(w http.ResponseWriter, r *http.Request) {
	room := r.URL.Query().Get("room")
	if !meetRoom.MatchString(room) {
		http.Redirect(w, r, "/phone?error="+url.QueryEscape("Type the number of the room."), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/phone/meet/"+room, http.StatusSeeOther)
}

// meetPage shows the meeting of a room. The script of the page
// (static/meet.js) does the call.
func (s *Server) meetPage(w http.ResponseWriter, r *http.Request) {
	room := r.PathValue("room")
	if !meetRoom.MatchString(room) {
		http.NotFound(w, r)
		return
	}
	s.renderCall(w, r, "meet", "Meeting "+room, meetView{Room: room})
}

// renderCall shows a page that calls with the browser: the meeting
// page or the browser phone. It adds the settings of the SIP WebSocket
// to the view.
//
//   - name: the template.
//   - title: the title of the page.
//   - v: the view, with Room or Number.
func (s *Server) renderCall(w http.ResponseWriter, r *http.Request, name, title string, v meetView) {
	ws, err := url.Parse(s.cfg.Meet.WebSocket)
	if err != nil {
		http.Error(w, "the websocket setting is not a URL", http.StatusInternalServerError)
		return
	}
	ice, _ := json.Marshal(s.cfg.Meet.TURN)
	if s.cfg.Meet.TURN == nil {
		ice = []byte("[]")
	}
	// The script connects to the SIP WebSocket, which is not this
	// origin.
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' "+ws.Scheme+"://"+ws.Host+"; frame-ancestors 'none'; form-action 'self'")
	v.WebSocket, v.ICE, v.Domain = s.cfg.Meet.WebSocket, string(ice), ws.Hostname()
	s.render(w, r, name, page{Title: title, Phone: true, Item: v})
}

// meetPass gives the browser a one-time SIP password for the call to
// the room.
func (s *Server) meetPass(w http.ResponseWriter, r *http.Request) {
	if !meetRoom.MatchString(r.PathValue("room")) {
		http.NotFound(w, r)
		return
	}
	s.sendPass(w, r, "meeting", "room", r.PathValue("room"))
}

// callPage shows the browser phone: a call with audio and real-time
// text. The script of the page (static/call.js) does the call. A link
// can give the number: "/phone/call?number=201".
func (s *Server) callPage(w http.ResponseWriter, r *http.Request) {
	n, ok := dialNumber(r.URL.Query().Get("number"))
	if !ok {
		n = ""
	}
	s.renderCall(w, r, "phone-call", "Browser phone", meetView{Number: n})
}

// callPass gives the browser phone a one-time SIP password for one
// call.
func (s *Server) callPass(w http.ResponseWriter, r *http.Request) {
	s.sendPass(w, r, "browser phone")
}

// sendPass sends a one-time SIP password of the user as JSON:
// {"user": ..., "password": ...}, and logs it.
//
//   - what: the page, for the log.
//   - args: more key and value pairs for the log.
func (s *Server) sendPass(w http.ResponseWriter, r *http.Request, what string, args ...any) {
	e := phoneUser(r)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]string{"user": e.Number, "password": s.deps.Meet.MeetPass(e.SIPUser)})
	s.deps.Log.Info("web: user portal: "+what, append([]any{"user", e.Number}, args...)...)
}
