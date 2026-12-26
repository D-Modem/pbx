package chatbridge

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha1" //nolint:gosec // the handshake of XEP-0114 uses SHA-1
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
)

// XMPPConfig is the "xmpp" object of the chat bridge. D-PBX is an
// external component of the XMPP server (XEP-0114), with its own
// domain. Each D-PBX user is a puppet in the domain, for example
// 201@pbx.example.org.
type XMPPConfig struct {
	Server string `json:"server"` // the component port of the server, for example "localhost:5347"
	Domain string `json:"domain"` // the domain of the component, for example "pbx.example.org"
	Secret string `json:"secret"` // the component secret of the server
	Nick   string `json:"nick"`   // the nick of the bridge in the group chats; default "D-PBX"
	// Rooms links D-PBX chat rooms to group chats (XEP-0045), for
	// example {"sales": "sales@conference.example.org"}.
	Rooms map[string]string `json:"rooms"`
}

// validate checks the configuration and sets the defaults.
func (c *XMPPConfig) validate() error {
	if c.Server == "" || c.Domain == "" || c.Secret == "" {
		return errors.New("server, domain and secret are necessary")
	}
	if _, _, err := net.SplitHostPort(c.Server); err != nil {
		return fmt.Errorf("server %q: %w", c.Server, err)
	}
	c.Nick = cmp.Or(c.Nick, "D-PBX")
	for local, remote := range c.Rooms {
		if !strings.Contains(remote, "@") || strings.Contains(remote, "/") {
			return fmt.Errorf("rooms.%s: %q is not the address of a group chat", local, remote)
		}
	}
	return nil
}

// xmppPingTime is the time between two keepalive spaces.
const xmppPingTime = time.Minute

// xmpp is the XMPP network of the bridge.
type xmpp struct {
	*base
	cfg XMPPConfig

	mu   sync.Mutex
	conn net.Conn // the connection to the server; nil while there is none
}

// newXMPP makes the XMPP network.
func newXMPP(cfg XMPPConfig, b *base) *xmpp {
	_ = cfg.validate() // the defaults; Config.Validate reported the errors
	return &xmpp{base: b, cfg: cfg}
}

// name returns "xmpp".
func (x *xmpp) name() string { return "xmpp" }

// stanza is a message, presence or iq of the stream.
type stanza struct {
	XMLName xml.Name
	From    string `xml:"from,attr"`
	To      string `xml:"to,attr"`
	Type    string `xml:"type,attr"`
	ID      string `xml:"id,attr"`
	Body    string `xml:"body"`
	// Delay marks an old message that a group chat sends again.
	Delay *struct{} `xml:"urn:xmpp:delay delay"`
}

// run connects to the server, does the handshake, joins the group
// chats and takes the stanzas until the connection ends.
func (x *xmpp) run(ctx context.Context) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", x.cfg.Server)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	dec := xml.NewDecoder(bufio.NewReader(conn))
	if err := x.handshake(conn, dec); err != nil {
		return err
	}
	x.mu.Lock()
	x.conn = conn
	x.mu.Unlock()
	defer func() {
		x.mu.Lock()
		x.conn = nil
		x.mu.Unlock()
	}()
	x.restore(x.take)
	defer x.closeInboxes()
	x.bridge.log.Info("chatbridge: xmpp component connected", "server", x.cfg.Server, "domain", x.cfg.Domain)
	for _, room := range x.rooms {
		x.write(`<presence from='%s' to='%s/%s'><x xmlns='http://jabber.org/protocol/muc'><history maxstanzas='0'/></x></presence>`,
			x.cfg.Domain, room, x.cfg.Nick)
	}
	for user, remotes := range x.subscribers() {
		x.sendPresence(user, remotes, presenceOf(x.bridge.pbx.Status(user)))
	}
	go x.keepalive(ctx, conn)
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			var s stanza
			if err := dec.DecodeElement(&s, &t); err != nil {
				return err
			}
			x.handle(ctx, s)
		case xml.EndElement:
			return io.EOF // the server closed the stream
		}
	}
}

// handshake opens the stream and logs in with the secret (XEP-0114).
func (x *xmpp) handshake(conn net.Conn, dec *xml.Decoder) error {
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	defer conn.SetDeadline(time.Time{})
	_, err := fmt.Fprintf(conn, `<?xml version='1.0'?><stream:stream xmlns='jabber:component:accept' xmlns:stream='http://etherx.jabber.org/streams' to='%s'>`, esc(x.cfg.Domain))
	if err != nil {
		return err
	}
	var id string
	for id == "" {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "stream" {
			for _, a := range se.Attr {
				if a.Name.Local == "id" {
					id = a.Value
				}
			}
			if id == "" {
				return errors.New("xmpp: the stream has no id")
			}
		}
	}
	sum := sha1.Sum([]byte(id + x.cfg.Secret)) //nolint:gosec // XEP-0114
	if _, err := fmt.Fprintf(conn, "<handshake>%s</handshake>", hex.EncodeToString(sum[:])); err != nil {
		return err
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Local == "handshake" {
			return dec.Skip()
		}
		return fmt.Errorf("xmpp: the server refused the handshake (%s)", se.Name.Local)
	}
}

// keepalive sends a space at intervals, so that the server and the
// routers keep the connection.
func (x *xmpp) keepalive(ctx context.Context, conn net.Conn) {
	t := time.NewTicker(xmppPingTime)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := io.WriteString(conn, " "); err != nil {
				return
			}
		}
	}
}

// handle takes one stanza from the server.
func (x *xmpp) handle(ctx context.Context, s stanza) {
	switch s.XMLName.Local {
	case "message":
		x.message(ctx, s)
	case "presence":
		x.presenceIn(s)
	case "iq":
		if s.Type == "get" || s.Type == "set" { // no features: an error answer
			x.write(`<iq type='error' from='%s' to='%s' id='%s'><error type='cancel'><service-unavailable xmlns='urn:ietf:params:xml:ns:xmpp-stanzas'/></error></iq>`,
				s.To, s.From, s.ID)
		}
	}
}

// message takes a message: a group chat message to the bridge, or a
// direct message to a puppet.
func (x *xmpp) message(ctx context.Context, s stanza) {
	if s.Body == "" || s.Type == "error" || s.Delay != nil {
		return
	}
	bare, nick, _ := strings.Cut(s.From, "/")
	if s.Type == "groupchat" {
		// Each occupant gets the message: only the copy to the bridge
		// counts, and not the messages of the bridge.
		room, ok := x.localRoom(bare)
		if !ok || jidBare(s.To) != x.cfg.Domain || nick == x.cfg.Nick || nick == "" {
			return
		}
		x.bridge.fromRoom(ctx, x, room, nick, s.Body)
		return
	}
	user, ok := x.userOf(s.To)
	if !ok {
		return
	}
	name, _, _ := strings.Cut(bare, "@")
	x.toPhone(ctx, user, x.contact(bare, x.take(bare)), name, s.Body)
}

// presenceIn takes a presence: a subscription to a puppet, or a probe.
func (x *xmpp) presenceIn(s stanza) {
	user, ok := x.userOf(s.To)
	if !ok {
		return
	}
	remote := jidBare(s.From)
	key := "sub:" + user + "|" + remote
	switch s.Type {
	case "subscribe":
		x.bridge.state.set(x.net, key, "1")
		x.write(`<presence type='subscribed' from='%s' to='%s'/>`, x.jid(user), remote)
		x.sendPresence(user, []string{remote}, presenceOf(x.bridge.pbx.Status(user)))
	case "unsubscribe":
		x.bridge.state.set(x.net, key, "")
		x.write(`<presence type='unsubscribed' from='%s' to='%s'/>`, x.jid(user), remote)
	case "probe":
		if x.bridge.state.get(x.net, key) != "" {
			x.sendPresence(user, []string{remote}, presenceOf(x.bridge.pbx.Status(user)))
		}
	}
}

// take returns the inbox function of a remote user: a phone that
// answers sends a chat message from its puppet.
//
//   - remote: the bare address, for example "alice@example.org".
func (x *xmpp) take(remote string) func(module.Text) {
	return func(t module.Text) {
		x.write(`<message type='chat' from='%s' to='%s'><body>%s</body></message>`, x.jid(t.From), remote, t.Body)
	}
}

// roomText sends a message of a D-PBX room to its group chat. The
// bridge sends it with its own nick and the name of the sender in
// front.
func (x *xmpp) roomText(_ context.Context, room, user, name, text string) {
	remote, ok := x.remoteRoom(room)
	if !ok {
		return
	}
	x.write(`<message type='groupchat' from='%s' to='%s'><body>%s</body></message>`, x.cfg.Domain, remote, cmp.Or(name, user)+": "+text)
}

// presence sends the status of a user to the remote users that
// subscribed to its puppet.
func (x *xmpp) presence(_ context.Context, user string, p Presence) {
	if remotes := x.subscribers()[user]; len(remotes) > 0 {
		x.sendPresence(user, remotes, p)
	}
}

// subscribers returns the remote users that subscribed to each puppet.
func (x *xmpp) subscribers() map[string][]string {
	out := map[string][]string{}
	for k := range x.bridge.state.keys(x.net, "sub:") {
		if user, remote, ok := strings.Cut(k, "|"); ok {
			out[user] = append(out[user], remote)
		}
	}
	return out
}

// sendPresence sends a presence of a puppet to remote users.
func (x *xmpp) sendPresence(user string, remotes []string, p Presence) {
	for _, to := range remotes {
		switch p.Show {
		case "offline":
			x.write(`<presence type='unavailable' from='%s' to='%s'><status>%s</status></presence>`, x.jid(user), to, p.Note)
		case "online":
			x.write(`<presence from='%s' to='%s'><status>%s</status></presence>`, x.jid(user), to, p.Note)
		default:
			show := map[string]string{"busy": "dnd", "away": "away"}[p.Show]
			x.write(`<presence from='%s' to='%s'><show>%s</show><status>%s</status></presence>`, x.jid(user), to, show, p.Note)
		}
	}
}

// jid returns the address of the puppet of a D-PBX user. The "@" of a
// tenant user is "\40" (XEP-0106): 201@acme is 201\40acme@pbx.example.org.
func (x *xmpp) jid(user string) string {
	return strings.ReplaceAll(user, "@", `\40`) + "@" + x.cfg.Domain
}

// userOf returns the D-PBX user of a puppet address.
func (x *xmpp) userOf(addr string) (string, bool) {
	local, ok := strings.CutSuffix(jidBare(addr), "@"+x.cfg.Domain)
	if !ok || local == "" {
		return "", false
	}
	return strings.ReplaceAll(local, `\40`, "@"), true
}

// write sends a stanza. Each argument is escaped for XML. If there is
// no connection, the stanza is lost.
//
//   - format: the stanza, with %s for each argument.
func (x *xmpp) write(format string, args ...string) {
	vals := make([]any, len(args))
	for i, a := range args {
		vals[i] = esc(a)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.conn == nil {
		return
	}
	_ = x.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := fmt.Fprintf(x.conn, format, vals...); err != nil {
		x.bridge.log.Warn("chatbridge: xmpp write", "err", err)
		x.conn.Close() // run connects again
	}
}

// jidBare returns an address without its resource.
func jidBare(addr string) string {
	bare, _, _ := strings.Cut(addr, "/")
	return bare
}

// esc escapes a text for XML.
func esc(s string) string {
	var sb strings.Builder
	_ = xml.EscapeText(&sb, []byte(s))
	return sb.String()
}
