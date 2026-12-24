package conference

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ownerState is what the owner of a room changes in the user portal.
// The file of the app keeps it, so that a restart keeps it.
type ownerState struct {
	// PIN replaces the PIN of the configuration; nil keeps it, "" is
	// no PIN.
	PIN *string `json:"pin,omitempty"`
	// Locked rooms take no new callers.
	Locked bool `json:"locked,omitempty"`
}

// The limits of a PIN that an owner sets.
const (
	minOwnerPIN = 4
	maxOwnerPIN = 12
)

// errNotOwner tells that a user does not own a room.
var errNotOwner = errors.New("app.conference: the user does not own the room")

// OwnedRoom is a room of an owner, for the user portal.
type OwnedRoom struct {
	Name    string
	PIN     string // the PIN now; "" for none
	Locked  bool
	Members []Member
}

// loadState reads the file of the owner changes. A missing file has
// no changes.
func (a *App) loadState() error {
	a.state = map[string]ownerState{}
	if a.cfg.File == "" {
		return nil
	}
	b, err := os.ReadFile(a.cfg.File)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, &a.state)
	}
	if err != nil {
		return fmt.Errorf("app.conference: %s: %w", a.cfg.File, err)
	}
	return nil
}

// saveState writes the file of the owner changes: to a new file
// first, so that a crash does not leave half a file. The caller holds
// a.stateMu.
func (a *App) saveState() error {
	if a.cfg.File == "" {
		return nil
	}
	b, err := json.MarshalIndent(a.state, "", " ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(a.cfg.File), 0o750)
	}
	if err == nil {
		tmp := a.cfg.File + ".new"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, a.cfg.File)
		}
	}
	return err
}

// applyState returns the configuration of a room with the changes of
// its owner.
func (a *App) applyState(name string, rc RoomConfig) (RoomConfig, bool) {
	a.stateMu.Lock()
	st := a.state[name]
	a.stateMu.Unlock()
	if st.PIN != nil {
		rc.PIN = *st.PIN
	}
	return rc, st.Locked
}

// Owned returns the rooms of a user, sorted by name, with the members
// that are in them now.
//
//   - user: the owner, as "owner" of the rooms names it.
func (a *App) Owned(user string) []OwnedRoom {
	var out []OwnedRoom
	for name, rc := range a.cfg.Rooms {
		if rc.Owner == "" || rc.Owner != user {
			continue
		}
		rc, locked := a.applyState(name, rc)
		out = append(out, OwnedRoom{Name: name, PIN: rc.PIN, Locked: locked, Members: a.Members(name)})
	}
	slices.SortFunc(out, func(x, y OwnedRoom) int { return cmp.Compare(x.Name, y.Name) })
	return out
}

// Owns tells if a user owns a room.
func (a *App) Owns(user, room string) bool {
	rc, ok := a.cfg.Rooms[room]
	return ok && rc.Owner != "" && rc.Owner == user
}

// SetPIN sets the PIN of a room of a user.
//
//   - pin: 4 to 12 digits, or "" for no PIN.
func (a *App) SetPIN(user, room, pin string) error {
	if !a.Owns(user, room) {
		return errNotOwner
	}
	if pin != "" && (len(pin) < minOwnerPIN || len(pin) > maxOwnerPIN || strings.Trim(pin, "0123456789") != "") {
		return fmt.Errorf("a PIN has %d to %d digits", minOwnerPIN, maxOwnerPIN)
	}
	return a.changeState(room, func(st *ownerState) { st.PIN = &pin })
}

// SetLocked locks or unlocks a room of a user. A locked room takes no
// new callers; the callers in it stay.
func (a *App) SetLocked(user, room string, on bool) error {
	if !a.Owns(user, room) {
		return errNotOwner
	}
	return a.changeState(room, func(st *ownerState) { st.Locked = on })
}

// changeState changes the owner state of a room and saves the file.
func (a *App) changeState(room string, set func(st *ownerState)) error {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	st := a.state[room]
	set(&st)
	a.state[room] = st
	return a.saveState()
}
