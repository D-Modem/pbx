// Package chatbridge connects the chat of D-PBX to other chat
// networks: Matrix (as an application service) and XMPP (as a server
// component). It bridges three things:
//
//   - Chat rooms: a message to a D-PBX chat room goes to the linked
//     Matrix room or XMPP group chat, and back.
//   - Direct messages: each D-PBX user has a puppet account on the other
//     network, for example @pbx_201:example.org or 201@pbx.example.org.
//     A message to the puppet goes to the phone of the user. The phone
//     answers to a contact address, for example mx_alice_example.org.
//   - Presence: the status of each user (online, on the phone, do not
//     disturb, offline) goes to the puppet.
package chatbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
)

// Config is the "chat_bridge" object.
type Config struct {
	Matrix *MatrixConfig `json:"matrix"`
	XMPP   *XMPPConfig   `json:"xmpp"`
	// State is a JSON file for the direct chats and the contacts that
	// follow the presence of the users. Empty: D-PBX forgets them at a
	// restart.
	State string `json:"state"`
}

// Validate checks the configuration.
func (c Config) Validate() error {
	if c.Matrix == nil && c.XMPP == nil {
		return errors.New("chat_bridge: set matrix, xmpp or both")
	}
	if c.Matrix != nil {
		if err := c.Matrix.validate(); err != nil {
			return fmt.Errorf("chat_bridge.matrix: %w", err)
		}
	}
	if c.XMPP != nil {
		if err := c.XMPP.validate(); err != nil {
			return fmt.Errorf("chat_bridge.xmpp: %w", err)
		}
	}
	return nil
}

// PBX is the chat of D-PBX, as the SIP channel gives it.
type PBX interface {
	// PostToRoom sends a message from the bridge to the members of a
	// chat room.
	PostToRoom(ctx context.Context, room, who, text string) error
	// SendText sends a message to the phone of a user ("sip:201").
	SendText(ctx context.Context, target string, t module.Text) error
	// Status returns the presence of a user: the PIDF basic and note.
	Status(user string) (basic, note string)
}

// Presence is the status of a user, as the other networks show it.
type Presence struct {
	Show string // "online", "busy" (on the phone or do not disturb), "away" or "offline"
	Note string // the text of the status, for example "On the phone"
}

// presenceOf maps the status of a user in D-PBX to a Presence.
//
//   - basic, note: the PIDF basic and note (sip.Channel.Status).
func presenceOf(basic, note string) Presence {
	switch {
	case basic == "closed":
		return Presence{"offline", note}
	case note == "" || note == "Available":
		return Presence{"online", note}
	case note == "On the phone" || note == "Do not disturb":
		return Presence{"busy", note}
	}
	return Presence{"away", note}
}

// network is one chat network of the bridge.
type network interface {
	// name returns the short name of the network, for example
	// "matrix". It is the key of its part of the state file.
	name() string
	// run connects to the network and serves it until ctx ends.
	run(ctx context.Context) error
	// roomText sends a message of a D-PBX chat room to the linked room.
	// The network ignores a room that it does not link.
	//
	//   - user, name: the D-PBX user that sent it, and its display name.
	roomText(ctx context.Context, room, user, name, text string)
	// presence sends the status of a D-PBX user to its puppet.
	presence(ctx context.Context, user string, p Presence)
}

// Bridge links D-PBX to the chat networks. The SIP channel calls its
// RoomText and Presence methods (sip.ChatHook).
type Bridge struct {
	pbx   PBX
	nets  []network
	log   *slog.Logger
	state *stateFile
	// last is the last presence sent for each user, so that a status
	// that did not change goes out once.
	mu     sync.Mutex
	last   map[string]Presence
	events chan func(context.Context)
}

// New makes a bridge. Start it with Run.
//
//   - cfg: the configuration; Validate must accept it.
//   - pbx: the SIP channel.
//   - inboxes: the inboxes of the switch, for the replies to the contacts.
//   - log: the log.
func New(cfg Config, pbx PBX, inboxes module.Inboxes, log *slog.Logger) (*Bridge, error) {
	st, err := loadState(cfg.State)
	if err != nil {
		return nil, err
	}
	b := &Bridge{pbx: pbx, log: log, state: st, last: map[string]Presence{}, events: make(chan func(context.Context), 256)}
	if cfg.Matrix != nil {
		b.nets = append(b.nets, newMatrix(*cfg.Matrix, b.base("matrix", "mx_", cfg.Matrix.Rooms, inboxes)))
	}
	if cfg.XMPP != nil {
		b.nets = append(b.nets, newXMPP(*cfg.XMPP, b.base("xmpp", "xmpp_", cfg.XMPP.Rooms, inboxes)))
	}
	return b, nil
}

// base makes the shared part of a network.
//
//   - net: the name of the network.
//   - prefix: the prefix of the contact addresses, for example "mx_".
//   - rooms: the D-PBX room to the room of the network.
//   - inboxes: the inboxes of the switch.
func (b *Bridge) base(net, prefix string, rooms map[string]string, inboxes module.Inboxes) *base {
	nb := &base{bridge: b, net: net, prefix: prefix, inboxes: inboxes, rooms: rooms, byRemote: map[string]string{}}
	for local, remote := range rooms {
		nb.byRemote[remote] = local
	}
	return nb
}

// Run serves each network until ctx ends. A network that loses its
// connection connects again after a delay.
func (b *Bridge) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, n := range b.nets {
		wg.Go(func() {
			for delay := time.Second; ; delay = min(delay*2, time.Minute) {
				err := n.run(ctx)
				if ctx.Err() != nil {
					return
				}
				b.log.Warn("chatbridge: the connection stopped", "network", n.name(), "err", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		})
	}
	// One worker sends the events of the SIP channel in their order.
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case f := <-b.events:
				f(ctx)
			}
		}
	})
	wg.Wait()
}

// queue adds an event for the worker. If the queue is full, the event
// is lost: the SIP channel must not wait for a slow network.
func (b *Bridge) queue(f func(context.Context)) {
	select {
	case b.events <- f:
	default:
		b.log.Warn("chatbridge: the queue is full; an event is lost")
	}
}

// RoomText sends a message of a D-PBX chat room to each network
// (sip.ChatHook).
func (b *Bridge) RoomText(room, user, name, text string) {
	b.queue(func(ctx context.Context) {
		for _, n := range b.nets {
			n.roomText(ctx, room, user, name, text)
		}
	})
}

// Presence sends the status of a user to each network, if it changed
// (sip.ChatHook).
func (b *Bridge) Presence(user string) {
	b.queue(func(ctx context.Context) {
		p := presenceOf(b.pbx.Status(user))
		b.mu.Lock()
		same := b.last[user] == p
		b.last[user] = p
		b.mu.Unlock()
		if same {
			return
		}
		for _, n := range b.nets {
			n.presence(ctx, user, p)
		}
	})
}

// fromRoom gives a message of a linked room to D-PBX and to the other
// networks.
//
//   - from: the network of the message.
//   - room: the D-PBX room.
//   - who: the name of the sender.
func (b *Bridge) fromRoom(ctx context.Context, from network, room, who, text string) {
	if err := b.pbx.PostToRoom(ctx, room, who, text); err != nil {
		b.log.Warn("chatbridge: no message to the room", "room", room, "err", err)
	}
	for _, n := range b.nets {
		if n != from {
			n.roomText(ctx, room, "", who, text)
		}
	}
}

// base is the part that the networks share (a mixin): the linked
// rooms, the contact addresses of the remote users, and the state.
type base struct {
	bridge   *Bridge
	net      string            // the name of the network
	prefix   string            // the prefix of the contact addresses
	inboxes  module.Inboxes    // the inboxes of the switch; nil for no replies
	rooms    map[string]string // the D-PBX room to the room of the network
	byRemote map[string]string // the room of the network to the D-PBX room

	mu       sync.Mutex
	contacts map[string]string // the contact address to the remote user
	addrs    map[string]string // the remote user to its contact address
	closers  []func()
}

// localRoom returns the D-PBX room of a room of the network.
func (nb *base) localRoom(remote string) (string, bool) {
	r, ok := nb.byRemote[remote]
	return r, ok
}

// remoteRoom returns the room of the network of a D-PBX room.
func (nb *base) remoteRoom(local string) (string, bool) {
	r, ok := nb.rooms[local]
	return r, ok
}

// contact returns the contact address of a remote user, for example
// "mx_alice_example.org", and opens its inbox: a phone that answers to
// the address sends the answer to take. The address stays the same
// while D-PBX runs; the state file keeps it after a restart.
//
//   - remote: the remote user, for example "@alice:example.org".
//   - take: gets the messages of the phones to the remote user.
func (nb *base) contact(remote string, take func(module.Text)) string {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	if a, ok := nb.addrs[remote]; ok {
		return a
	}
	if nb.addrs == nil {
		nb.addrs, nb.contacts = map[string]string{}, map[string]string{}
	}
	addr := nb.bridge.state.contact(nb.net, remote, func(a string) bool { _, used := nb.contacts[a]; return used }, nb.prefix+addrPart(remote))
	nb.addrs[remote], nb.contacts[addr] = addr, remote
	if nb.inboxes != nil {
		if closeInbox, err := nb.inboxes.OpenInbox(addr, take); err == nil {
			nb.closers = append(nb.closers, closeInbox)
		} else {
			nb.bridge.log.Warn("chatbridge: no inbox for a contact", "addr", addr, "err", err)
		}
	}
	return addr
}

// restore opens the inboxes of the contacts in the state file, so that
// a phone can answer a message from before a restart.
//
//   - take: makes the inbox function of a remote user.
func (nb *base) restore(take func(remote string) func(module.Text)) {
	for remote := range nb.bridge.state.keys(nb.net, "contact:") {
		nb.contact(remote, take(remote))
	}
}

// closeInboxes closes the inboxes of the contacts.
func (nb *base) closeInboxes() {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	for _, f := range nb.closers {
		f()
	}
	nb.closers, nb.addrs, nb.contacts = nil, nil, nil
}

// toPhone sends a direct message of a remote user to the phone of a
// D-PBX user.
//
//   - user: the D-PBX user, for example "201" or "201@acme".
//   - addr: the contact address of the remote user.
//   - name: the display name of the remote user.
func (nb *base) toPhone(ctx context.Context, user, addr, name, text string) {
	err := nb.bridge.pbx.SendText(ctx, "sip:"+user, module.Text{From: addr, Name: name, To: user, Body: text})
	if err != nil {
		nb.bridge.log.Warn("chatbridge: no message to the phone", "network", nb.net, "user", user, "err", err)
	}
}

// addrPart makes the part of a contact address from a remote user:
// lower-case letters, digits, "." and "-"; each other character is "_".
func addrPart(remote string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(strings.TrimLeft(remote, "@")) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '-':
			sb.WriteRune(r)
		default:
			sb.WriteByte('_')
		}
	}
	return sb.String()
}

// stateFile keeps the state of the networks in a JSON file: for each
// network, a map of names to values (contact addresses, direct chats,
// presence subscribers).
type stateFile struct {
	path string
	mu   sync.Mutex
	data map[string]map[string]string // network to key to value
}

// loadState reads the state file. A missing file is an empty state.
//
//   - path: the file; empty for a state that is not saved.
func loadState(path string) (*stateFile, error) {
	s := &stateFile{path: path, data: map[string]map[string]string{}}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("chat_bridge: %w", err)
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return nil, fmt.Errorf("chat_bridge: %s: %w", path, err)
	}
	return s, nil
}

// get returns a value of a network.
func (s *stateFile) get(net, key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data[net][key]
}

// set changes a value of a network and writes the file; an empty
// value removes the key.
func (s *stateFile) set(net, key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setLocked(net, key, value)
}

// setLocked is set with s.mu held.
func (s *stateFile) setLocked(net, key, value string) {
	m := s.data[net]
	if m == nil {
		m = map[string]string{}
		s.data[net] = m
	}
	if m[key] == value {
		return
	}
	if value == "" {
		delete(m, key)
	} else {
		m[key] = value
	}
	if s.path == "" {
		return
	}
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err == nil {
		tmp := s.path + ".tmp"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, s.path)
		}
	}
	if err != nil {
		slog.Warn("chatbridge: the state file is not saved", "path", s.path, "err", err)
	}
}

// keys returns the keys of a network that start with prefix, without
// the prefix, and their values.
func (s *stateFile) keys(net, prefix string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, v := range s.data[net] {
		if rest, ok := strings.CutPrefix(k, prefix); ok {
			out[rest] = v
		}
	}
	return out
}

// contact returns the saved contact address of a remote user, or saves
// a new one: want, or want with "-2", "-3" and so on when used tells
// that an address is taken.
func (s *stateFile) contact(net, remote string, used func(string) bool, want string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := "contact:" + remote
	if a := s.data[net][key]; a != "" {
		return a
	}
	addr := want
	for i := 2; used(addr); i++ {
		addr = fmt.Sprintf("%s-%d", want, i)
	}
	s.setLocked(net, key, addr)
	return addr
}
