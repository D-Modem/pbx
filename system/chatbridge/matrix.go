package chatbridge

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/module"
)

// MatrixConfig is the "matrix" object of the chat bridge. D-PBX is an
// application service of the homeserver: the homeserver sends the
// events to Listen, and D-PBX acts as its bot and its puppets with
// ASToken.
type MatrixConfig struct {
	Homeserver string `json:"homeserver"` // the client API, for example "https://matrix.example.org"
	Domain     string `json:"domain"`     // the server name in the user IDs, for example "example.org"
	Listen     string `json:"listen"`     // the address for the events of the homeserver, for example "127.0.0.1:29331"
	ASToken    string `json:"as_token"`   // the token of D-PBX at the homeserver
	HSToken    string `json:"hs_token"`   // the token of the homeserver at D-PBX
	Bot        string `json:"bot"`        // the local part of the bot (sender_localpart); default "pbx"
	Prefix     string `json:"prefix"`     // the local part of a puppet before the user; default "pbx_"
	// Rooms links D-PBX chat rooms to Matrix room IDs, for example
	// {"sales": "!abc123:example.org"}. Invite the bot to each room.
	Rooms map[string]string `json:"rooms"`
}

// validate checks the configuration and sets the defaults.
func (c *MatrixConfig) validate() error {
	switch {
	case c.Homeserver == "" || c.Domain == "" || c.Listen == "":
		return errors.New("homeserver, domain and listen are necessary")
	case c.ASToken == "" || c.HSToken == "":
		return errors.New("as_token and hs_token are necessary")
	}
	if u, err := url.Parse(c.Homeserver); err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("homeserver %q is not an http or https URL", c.Homeserver)
	}
	c.Homeserver = strings.TrimRight(c.Homeserver, "/")
	c.Bot = cmp.Or(c.Bot, "pbx")
	c.Prefix = cmp.Or(c.Prefix, "pbx_")
	for local, remote := range c.Rooms {
		if !strings.HasPrefix(remote, "!") {
			return fmt.Errorf("rooms.%s: %q is not a room ID (!id:server)", local, remote)
		}
	}
	return nil
}

// matrix is the Matrix network of the bridge.
type matrix struct {
	*base
	cfg    MatrixConfig
	client *http.Client
	txn    atomic.Int64 // the number of the last message sent

	mu         sync.Mutex
	registered map[string]bool      // the puppets that exist
	joined     map[string]bool      // "room|user ID": the puppet is in the room
	names      map[string]string    // the display names of the remote users
	seenTxn    map[string]time.Time // the transactions of the homeserver, against repeats
	addr       net.Addr             // the address of the listener, for the tests
}

// newMatrix makes the Matrix network.
func newMatrix(cfg MatrixConfig, b *base) *matrix {
	_ = cfg.validate() // the defaults; Config.Validate reported the errors
	return &matrix{base: b, cfg: cfg, client: &http.Client{Timeout: 30 * time.Second},
		registered: map[string]bool{}, joined: map[string]bool{}, names: map[string]string{}, seenTxn: map[string]time.Time{}}
}

// name returns "matrix".
func (m *matrix) name() string { return "matrix" }

// run serves the events of the homeserver until ctx ends.
func (m *matrix) run(ctx context.Context) error {
	m.restore(m.take)
	defer m.closeInboxes()
	ln, err := net.Listen("tcp", m.cfg.Listen)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.addr = ln.Addr()
	m.mu.Unlock()
	srv := &http.Server{Handler: m.handler(ctx), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	m.bridge.log.Info("chatbridge: matrix application service", "listen", ln.Addr().String())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return ctx.Err()
}

// handler returns the application service API that the homeserver
// calls.
func (m *matrix) handler(ctx context.Context) http.Handler {
	mux := http.NewServeMux()
	for _, base := range []string{"/_matrix/app/v1", ""} { // "" is the old API without a version
		mux.HandleFunc("PUT "+base+"/transactions/{txn}", func(w http.ResponseWriter, r *http.Request) { m.transaction(ctx, w, r) })
		mux.HandleFunc("GET "+base+"/users/{user}", m.queryUser)
		mux.HandleFunc("GET "+base+"/rooms/{alias}", func(w http.ResponseWriter, r *http.Request) { m.reply(w, r, http.StatusNotFound) })
	}
	mux.HandleFunc("POST /_matrix/app/v1/ping", func(w http.ResponseWriter, r *http.Request) { m.reply(w, r, http.StatusOK) })
	return mux
}

// authorized tells if a request has the token of the homeserver, in
// the Authorization header or, for an old homeserver, in the URL.
func (m *matrix) authorized(r *http.Request) bool {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		tok = r.URL.Query().Get("access_token")
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(m.cfg.HSToken)) == 1
}

// reply writes an empty JSON answer, or 403 if the request does not
// have the token of the homeserver.
//
//   - code: the status for an authorized request.
func (m *matrix) reply(w http.ResponseWriter, r *http.Request, code int) bool {
	w.Header().Set("Content-Type", "application/json")
	if !m.authorized(r) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"errcode":"M_FORBIDDEN"}`)
		return false
	}
	w.WriteHeader(code)
	if code == http.StatusNotFound {
		_, _ = io.WriteString(w, `{"errcode":"M_NOT_FOUND"}`)
	} else {
		_, _ = io.WriteString(w, `{}`)
	}
	return true
}

// queryUser answers the homeserver when a user writes to a puppet that
// does not exist yet: D-PBX makes the puppet.
func (m *matrix) queryUser(w http.ResponseWriter, r *http.Request) {
	user, ok := m.userOf(r.PathValue("user"))
	if !ok || !m.authorized(r) {
		m.reply(w, r, http.StatusNotFound)
		return
	}
	if err := m.register(r.Context(), user); err != nil {
		m.bridge.log.Warn("chatbridge: no matrix puppet", "user", user, "err", err)
		m.reply(w, r, http.StatusNotFound)
		return
	}
	m.reply(w, r, http.StatusOK)
}

// event is a Matrix event of a transaction.
type event struct {
	Type     string `json:"type"`
	RoomID   string `json:"room_id"`
	Sender   string `json:"sender"`
	StateKey string `json:"state_key"`
	Content  struct {
		MsgType    string `json:"msgtype"`
		Body       string `json:"body"`
		Membership string `json:"membership"`
		IsDirect   bool   `json:"is_direct"`
	} `json:"content"`
}

// transaction takes the events that the homeserver sends. The
// homeserver sends a transaction again until it gets 200, so a
// transaction that came before is not done again.
func (m *matrix) transaction(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if !m.authorized(r) {
		m.reply(w, r, http.StatusForbidden)
		return
	}
	var body struct {
		Events []event `json:"events"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	txn := r.PathValue("txn")
	m.mu.Lock()
	_, seen := m.seenTxn[txn]
	now := time.Now()
	m.seenTxn[txn] = now
	for id, t := range m.seenTxn {
		if now.Sub(t) > time.Hour {
			delete(m.seenTxn, id)
		}
	}
	m.mu.Unlock()
	if !seen {
		for _, ev := range body.Events {
			m.handle(ctx, ev)
		}
	}
	m.reply(w, r, http.StatusOK)
}

// handle takes one event: an invite of a puppet or the bot, or a
// message in a linked room or a direct chat.
func (m *matrix) handle(ctx context.Context, ev event) {
	if ev.Type == "m.room.member" && ev.Content.Membership == "invite" {
		m.invited(ctx, ev)
		return
	}
	if ev.Type != "m.room.message" || m.ours(ev.Sender) {
		return
	}
	text := ev.Content.Body
	switch ev.Content.MsgType {
	case "m.text", "m.notice":
	case "m.emote":
		text = "* " + text
	default:
		return // pictures and files do not go to a phone
	}
	name := m.displayName(ctx, ev.Sender)
	if room, ok := m.localRoom(ev.RoomID); ok {
		m.bridge.fromRoom(ctx, m, room, name, text)
		return
	}
	user, remote, ok := strings.Cut(m.bridge.state.get(m.net, "dm:"+ev.RoomID), "|")
	if !ok || remote != ev.Sender {
		return
	}
	m.toPhone(ctx, user, m.contact(remote, m.take(remote)), name, text)
}

// invited joins a puppet or the bot to the room of an invite. An invite
// of a puppet to a room that is not linked starts a direct chat.
func (m *matrix) invited(ctx context.Context, ev event) {
	who := ev.StateKey
	if who == m.botID() {
		if err := m.join(ctx, ev.RoomID, who); err != nil {
			m.bridge.log.Warn("chatbridge: the matrix bot did not join", "room", ev.RoomID, "err", err)
		}
		return
	}
	user, ok := m.userOf(who)
	if !ok || m.ours(ev.Sender) {
		return
	}
	err := m.register(ctx, user)
	if err == nil {
		err = m.join(ctx, ev.RoomID, who)
	}
	if err != nil {
		m.bridge.log.Warn("chatbridge: the matrix puppet did not join", "user", user, "room", ev.RoomID, "err", err)
		return
	}
	if _, linked := m.localRoom(ev.RoomID); !linked {
		m.bridge.state.set(m.net, "dm:"+ev.RoomID, user+"|"+ev.Sender)
		m.bridge.state.set(m.net, "room:"+user+"|"+ev.Sender, ev.RoomID)
		m.contact(ev.Sender, m.take(ev.Sender))
	}
}

// take returns the inbox function of a remote user: a phone that
// answers sends the message to the direct chat of its puppet with the
// remote user, and D-PBX makes the chat if it does not exist.
//
//   - remote: the Matrix user, for example "@alice:example.org".
func (m *matrix) take(remote string) func(module.Text) {
	return func(t module.Text) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		puppet := m.puppetID(t.From)
		if err := m.register(ctx, t.From); err != nil {
			m.bridge.log.Warn("chatbridge: no matrix puppet", "user", t.From, "err", err)
			return
		}
		room := m.bridge.state.get(m.net, "room:"+t.From+"|"+remote)
		if room == "" {
			var out struct {
				RoomID string `json:"room_id"`
			}
			body := map[string]any{"invite": []string{remote}, "is_direct": true, "preset": "trusted_private_chat"}
			if err := m.call(ctx, http.MethodPost, "/_matrix/client/v3/createRoom", puppet, body, &out); err != nil {
				m.bridge.log.Warn("chatbridge: no matrix direct chat", "user", t.From, "to", remote, "err", err)
				return
			}
			room = out.RoomID
			m.bridge.state.set(m.net, "dm:"+room, t.From+"|"+remote)
			m.bridge.state.set(m.net, "room:"+t.From+"|"+remote, room)
		}
		if err := m.send(ctx, room, puppet, t.Body); err != nil {
			m.bridge.log.Warn("chatbridge: no matrix message", "user", t.From, "to", remote, "err", err)
		}
	}
}

// roomText sends a message of a D-PBX room to its linked Matrix room.
// A D-PBX user sends as its puppet, with its display name. If the
// puppet cannot join the room, and for a message from another network,
// the bot sends the message with the name of the sender in front.
func (m *matrix) roomText(ctx context.Context, room, user, name, text string) {
	remote, ok := m.remoteRoom(room)
	if !ok {
		return
	}
	if user != "" {
		puppet := m.puppetID(user)
		err := m.register(ctx, user)
		if err == nil {
			err = m.setName(ctx, user, cmp.Or(name, user))
		}
		if err == nil {
			err = m.join(ctx, remote, puppet)
		}
		if err == nil {
			if err = m.send(ctx, remote, puppet, text); err == nil {
				return
			}
		}
		m.bridge.log.Info("chatbridge: the matrix puppet cannot send; the bot sends", "user", user, "room", remote, "err", err)
	}
	if err := m.send(ctx, remote, m.botID(), cmp.Or(name, user)+": "+text); err != nil {
		m.bridge.log.Warn("chatbridge: no matrix message", "room", remote, "err", err)
	}
}

// presence sets the presence of the puppet of a user. Matrix has
// online, unavailable and offline; busy and away are unavailable.
func (m *matrix) presence(ctx context.Context, user string, p Presence) {
	state := map[string]string{"online": "online", "offline": "offline"}[p.Show]
	if state == "" {
		state = "unavailable"
	}
	if err := m.register(ctx, user); err != nil {
		m.bridge.log.Warn("chatbridge: no matrix puppet", "user", user, "err", err)
		return
	}
	puppet := m.puppetID(user)
	body := map[string]string{"presence": state, "status_msg": p.Note}
	if err := m.call(ctx, http.MethodPut, "/_matrix/client/v3/presence/"+url.PathEscape(puppet)+"/status", puppet, body, nil); err != nil {
		m.bridge.log.Warn("chatbridge: no matrix presence", "user", user, "err", err)
	}
}

// botID returns the user ID of the bot, for example "@pbx:example.org".
func (m *matrix) botID() string { return "@" + m.cfg.Bot + ":" + m.cfg.Domain }

// puppetID returns the user ID of the puppet of a D-PBX user:
// "@pbx_201:example.org", or "@pbx_201=acme:example.org" for user
// "201@acme" of tenant acme.
func (m *matrix) puppetID(user string) string {
	return "@" + m.localpart(user) + ":" + m.cfg.Domain
}

// localpart returns the local part of the puppet of a user.
func (m *matrix) localpart(user string) string {
	return m.cfg.Prefix + strings.ToLower(strings.ReplaceAll(user, "@", "="))
}

// userOf returns the D-PBX user of a puppet ID.
func (m *matrix) userOf(id string) (string, bool) {
	local, ok := strings.CutSuffix(strings.TrimPrefix(id, "@"), ":"+m.cfg.Domain)
	if !ok {
		return "", false
	}
	user, ok := strings.CutPrefix(local, m.cfg.Prefix)
	if !ok || user == "" {
		return "", false
	}
	return strings.ReplaceAll(user, "=", "@"), true
}

// ours tells if a Matrix user is the bot or a puppet, so that the
// bridge does not send its own messages back.
func (m *matrix) ours(id string) bool {
	_, puppet := m.userOf(id)
	return puppet || id == m.botID()
}

// register makes the puppet of a user once. A puppet that exists is
// not an error.
func (m *matrix) register(ctx context.Context, user string) error {
	m.mu.Lock()
	done := m.registered[user]
	m.mu.Unlock()
	if done {
		return nil
	}
	body := map[string]string{"type": "m.login.application_service", "username": m.localpart(user)}
	err := m.call(ctx, http.MethodPost, "/_matrix/client/v3/register", "", body, nil)
	var me *matrixError
	if errors.As(err, &me) && me.Code == "M_USER_IN_USE" {
		err = nil
	}
	if err == nil {
		m.mu.Lock()
		m.registered[user] = true
		m.mu.Unlock()
	}
	return err
}

// setName sets the display name of a puppet, once for each name.
func (m *matrix) setName(ctx context.Context, user, name string) error {
	key := "name:" + user
	if m.bridge.state.get(m.net, key) == name {
		return nil
	}
	puppet := m.puppetID(user)
	err := m.call(ctx, http.MethodPut, "/_matrix/client/v3/profile/"+url.PathEscape(puppet)+"/displayname", puppet, map[string]string{"displayname": name}, nil)
	if err == nil {
		m.bridge.state.set(m.net, key, name)
	}
	return err
}

// join puts the bot or a puppet in a room, once.
func (m *matrix) join(ctx context.Context, room, who string) error {
	key := room + "|" + who
	m.mu.Lock()
	done := m.joined[key]
	m.mu.Unlock()
	if done {
		return nil
	}
	if err := m.call(ctx, http.MethodPost, "/_matrix/client/v3/join/"+url.PathEscape(room), who, struct{}{}, nil); err != nil {
		return err
	}
	m.mu.Lock()
	m.joined[key] = true
	m.mu.Unlock()
	return nil
}

// send sends a text message to a room as the bot or a puppet.
func (m *matrix) send(ctx context.Context, room, who, text string) error {
	txn := strconv.FormatInt(time.Now().UnixMilli(), 36) + "." + strconv.FormatInt(m.txn.Add(1), 10)
	path := "/_matrix/client/v3/rooms/" + url.PathEscape(room) + "/send/m.room.message/" + txn
	return m.call(ctx, http.MethodPut, path, who, map[string]string{"msgtype": "m.text", "body": text}, nil)
}

// displayName returns the display name of a Matrix user, or its local
// part if it has none.
func (m *matrix) displayName(ctx context.Context, id string) string {
	m.mu.Lock()
	name, ok := m.names[id]
	m.mu.Unlock()
	if ok {
		return name
	}
	var out struct {
		Name string `json:"displayname"`
	}
	local, _, _ := strings.Cut(strings.TrimPrefix(id, "@"), ":")
	name = local
	if err := m.call(ctx, http.MethodGet, "/_matrix/client/v3/profile/"+url.PathEscape(id)+"/displayname", m.botID(), nil, &out); err == nil && out.Name != "" {
		name = out.Name
	}
	m.mu.Lock()
	m.names[id] = name
	m.mu.Unlock()
	return name
}

// matrixError is an error answer of the homeserver.
type matrixError struct {
	Status int
	Code   string `json:"errcode"`
	Text   string `json:"error"`
}

// Error returns the error code and text.
func (e *matrixError) Error() string {
	return fmt.Sprintf("matrix: %d %s %s", e.Status, e.Code, e.Text)
}

// call sends a request to the client API of the homeserver with the
// token of the application service.
//
//   - method, path: the request, for example PUT and
//     "/_matrix/client/v3/rooms/.../send/...".
//   - as: the user ID that D-PBX acts as; empty for the bot.
//   - body: the JSON body; nil for none.
//   - out: gets the JSON answer; nil to ignore it.
func (m *matrix) call(ctx context.Context, method, path, as string, body, out any) error {
	u := m.cfg.Homeserver + path
	if as != "" {
		u += "?user_id=" + url.QueryEscape(as)
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.cfg.ASToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		me := &matrixError{Status: res.StatusCode}
		_ = json.Unmarshal(b, me)
		return me
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}
