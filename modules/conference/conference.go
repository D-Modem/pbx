// Package conference is the app.conference module: a room where many
// callers talk together. Each caller hears the sum of the other
// callers. A room can have a PIN and a limit of members. The caller
// presses "*" to mute or unmute, and "#" to leave.
package conference

import (
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.conference", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// Config is the configuration of app.conference.
type Config struct {
	Rooms map[string]RoomConfig `json:"rooms"` // the rooms, by name
	Open  bool                  `json:"open"`  // a call can make a room that Rooms does not name, with no PIN
	Max   int                   `json:"max"`   // the default limit of members of a room; 0 for no limit
	// File keeps the PINs and the locks that the owners set in the
	// user portal; default /var/spool/dpbx/conference.json.
	File string `json:"file"`
}

// RoomConfig is the configuration of one room.
type RoomConfig struct {
	PIN   string `json:"pin"`   // the PIN to join; empty for none
	Max   int    `json:"max"`   // the most members; 0 uses Config.Max
	Muted bool   `json:"muted"` // members join muted, for example for a lecture
	Quiet bool   `json:"quiet"` // no beep when a member joins or leaves
	// NoVideo makes the room audio only. Without it, the room forwards
	// the video of the calls that have video (docs/conference.md).
	NoVideo bool `json:"no_video"`
	// Owner is the user that manages the room in the user portal: the
	// PIN, the lock and the members. Empty for none.
	Owner string `json:"owner"`
}

// The tones of a room.
var (
	joinTone  = tone.Tone{Freqs: []float64{800}, Level: -18, On: 120 * time.Millisecond, Off: 40 * time.Millisecond, Count: 1}
	leaveTone = tone.Tone{Freqs: []float64{500}, Level: -18, On: 120 * time.Millisecond, Off: 40 * time.Millisecond, Count: 1}
	muteTone  = tone.Tone{Freqs: []float64{600}, Level: -18, On: 80 * time.Millisecond, Off: 60 * time.Millisecond, Count: 2}
	liveTone  = tone.Tone{Freqs: []float64{1000}, Level: -18, On: 80 * time.Millisecond, Off: 60 * time.Millisecond, Count: 1}
)

// The limits of a PIN entry.
const (
	pinTries   = 3
	pinKeys    = 20
	pinFirst   = 10 * time.Second
	pinBetween = 5 * time.Second
)

// The Q.850 causes of a refused caller.
const (
	causeRejected = 21 // call rejected: wrong PIN or unknown room
	causeBusy     = 17 // user busy: the room is full
)

// Errors of Run.
var (
	errNoRoom   = errors.New("app.conference: no room name")
	errUnknown  = errors.New("app.conference: unknown room")
	errFull     = errors.New("app.conference: the room is full")
	errWrongPIN = errors.New("app.conference: wrong PIN")
)

// App is the conference application. One instance holds all its rooms.
type App struct {
	cfg Config

	mu     sync.Mutex
	rooms  map[string]*room // the rooms that have members
	lastID int              // the id of the last member

	stateMu sync.Mutex
	state   map[string]ownerState // the changes of the owners, by room
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Provision reads the configuration.
func (a *App) Provision(host module.Host) error {
	if err := host.Decode(&a.cfg); err != nil {
		return err
	}
	a.rooms = map[string]*room{}
	if a.cfg.File == "" {
		a.cfg.File = "/var/spool/dpbx/conference.json"
	}
	return a.loadState()
}

// Validate makes sure that the limits are not negative.
func (a *App) Validate() error {
	if a.cfg.Max < 0 {
		return errors.New("max is negative")
	}
	for name, r := range a.cfg.Rooms {
		if r.Max < 0 {
			return fmt.Errorf("room %q: max is negative", name)
		}
	}
	return nil
}

// Room is the state of one room, for the control API and the GUI.
type Room struct {
	Name    string `json:"name"`
	Members int    `json:"members"`
}

// Rooms returns the rooms that have members, sorted by name.
func (a *App) Rooms() []Room {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Room, 0, len(a.rooms))
	for name, r := range a.rooms {
		out = append(out, Room{Name: name, Members: r.count()})
	}
	slices.SortFunc(out, func(x, y Room) int { return cmp.Compare(x.Name, y.Name) })
	return out
}

// Member is one caller in a room, for the GUI.
type Member struct {
	ID     int       `json:"id"`
	Who    string    `json:"who"` // the user or the caller ID
	Joined time.Time `json:"joined"`
	Muted  bool      `json:"muted"`
}

// Members returns the callers in a room, in the order they joined; nil
// if the room has no members.
func (a *App) Members(name string) []Member {
	r := a.room(name)
	if r == nil {
		return nil
	}
	var out []Member
	for _, m := range r.list() {
		out = append(out, Member{ID: m.id, Who: m.who, Joined: m.joined, Muted: m.isMuted()})
	}
	return out
}

// Mute mutes or unmutes a caller, and plays the tone of the change to
// the caller. It tells if the room has the caller.
//
//   - name: the room.
//   - id: the caller, from Members.
//   - on: true mutes, false unmutes.
func (a *App) Mute(name string, id int, on bool) bool {
	m := a.member(name, id)
	if m == nil {
		return false
	}
	m.setMuted(on)
	if on {
		m.play(muteTone)
	} else {
		m.play(liveTone)
	}
	return true
}

// Kick removes a caller from a room and hangs up the call. It tells if
// the room has the caller.
//
//   - name: the room.
//   - id: the caller, from Members.
func (a *App) Kick(name string, id int) bool {
	m := a.member(name, id)
	if m == nil {
		return false
	}
	m.kickOnce.Do(func() { close(m.kick) })
	return true
}

// room returns the room of a name; nil if it has no members.
func (a *App) room(name string) *room {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.rooms[name]
}

// member returns a caller in a room; nil if not found.
func (a *App) member(name string, id int) *member {
	if r := a.room(name); r != nil {
		return r.find(id)
	}
	return nil
}

// settings returns the configuration of a room.
func (a *App) settings(name string) (RoomConfig, bool) {
	rc, ok := a.cfg.Rooms[name]
	if !ok && !a.cfg.Open {
		return RoomConfig{}, false
	}
	if rc.Max == 0 {
		rc.Max = a.cfg.Max
	}
	return rc, true
}

// errLocked tells that the owner locked the room.
var errLocked = errors.New("app.conference: the room is locked")

// join adds a member to the room of a name. It makes the room if no
// room of that name has members.
func (a *App) join(name string, m *member, max int) (*room, error) {
	for {
		a.mu.Lock()
		r := a.rooms[name]
		if r == nil {
			r = newRoom(name, nil)
			r.empty = func() { a.remove(r) }
			a.rooms[name] = r
		}
		a.mu.Unlock()
		if r.join(m, max) {
			return r, nil
		}
		r.mu.Lock()
		closed := r.closed
		r.mu.Unlock()
		if !closed {
			return nil, errFull
		}
		// The mixer stopped after the lookup: its remove makes way for
		// a new room.
		a.remove(r)
	}
}

// remove forgets a room if it is still the room of its name.
func (a *App) remove(r *room) {
	a.mu.Lock()
	if a.rooms[r.name] == r {
		delete(a.rooms, r.name)
	}
	a.mu.Unlock()
}

// Run answers the call, asks for the PIN of the room if it has one,
// and puts the caller in the room until the call ends or the caller
// presses "#".
//
//   - args: args[0] is the name of the room. Other arguments are not
//     used.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 || args[0] == "" {
		return errNoRoom
	}
	name := args[0]
	rc, ok := a.settings(name)
	if !ok {
		return errors.Join(errUnknown, call.Hangup(ctx, causeRejected))
	}
	rc, locked := a.applyState(name, rc)
	if locked {
		return errors.Join(errLocked, call.Hangup(ctx, causeRejected))
	}
	video := a.acceptVideo(name, call)
	if err := call.Answer(ctx); err != nil {
		return err
	}
	ep := call.Media()
	keys := dtmf.NewReader(ctx, ep)
	defer keys.Stop()
	play := tone.NewPlayer(ep)

	if rc.PIN != "" {
		if err := askPIN(ctx, keys, play, rc.PIN); err != nil {
			if errors.Is(err, errWrongPIN) {
				return errors.Join(err, call.Hangup(ctx, causeRejected))
			}
			return err
		}
	}

	seq, ts := play.Next()
	m := newMember(ep, seq, ts)
	m.setMuted(rc.Muted)
	m.who, m.joined = callerName(call.Caller()), time.Now()
	a.mu.Lock()
	a.lastID++
	m.id = a.lastID
	a.mu.Unlock()
	r, err := a.join(name, m, rc.Max)
	if err != nil {
		_ = play.Play(ctx, tone.Busy.Source(), 3*time.Second)
		return errors.Join(err, call.Hangup(ctx, causeBusy))
	}
	keys.Tap(m.push)
	if video {
		defer joinVideo(ctx, r, m, call)()
	}
	if !rc.Quiet {
		m.play(joinTone)
		r.broadcast(joinTone, m)
	}
	defer func() {
		keys.Tap(nil)
		r.leave(m)
		if !rc.Quiet {
			r.broadcast(leaveTone, nil)
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-m.done:
			return nil // the call ended
		case <-m.kick:
			return call.Hangup(ctx, 16)
		case k := <-keys.Keys():
			switch k {
			case '*':
				if m.toggleMute() {
					m.play(muteTone)
				} else {
					m.play(liveTone)
				}
			case '#':
				return call.Hangup(ctx, 16)
			}
		}
	}
}

// callerName returns the caller for the member list: the user, with the
// caller ID name if there is one.
func callerName(c guard.Caller) string {
	switch {
	case c.Name != "" && c.User != "":
		return c.Name + " <" + c.User + ">"
	case c.User != "":
		return c.User
	}
	return c.Name
}

// askPIN asks for the PIN. A beep asks for each entry, which ends with
// "#". After pinTries wrong entries it returns errWrongPIN.
func askPIN(ctx context.Context, keys *dtmf.Reader, play *tone.Player, want string) error {
	for range pinTries {
		keys.Flush()
		if err := play.Play(ctx, tone.Beep.Source(), 0); err != nil {
			return err
		}
		got, err := keys.Collect(ctx, pinKeys, '#', pinFirst, pinBetween)
		if err != nil && !errors.Is(err, dtmf.ErrTimeout) {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
			return play.Play(ctx, tone.Accept.Source(), 0)
		}
		if err := play.Play(ctx, tone.Reorder.Source(), time.Second); err != nil {
			return err
		}
	}
	return errWrongPIN
}
