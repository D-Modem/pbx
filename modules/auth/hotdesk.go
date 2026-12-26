package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// defaultHotDeskFile keeps the log-ins of app.hotdesk over a restart.
const defaultHotDeskFile = "/var/spool/dpbx/hotdesk.json"

// causeNormal is the Q.850 cause of a normal end of the call.
const causeNormal = 16

// provisionHotDesk checks the configuration of app.hotdesk and loads
// the log-ins of the file into the host.
func (a *App) provisionHotDesk(host module.Host) error {
	d, ok := host.(module.HotDesks)
	if !ok {
		return errors.New("app.hotdesk: the host cannot keep hot-desk log-ins")
	}
	a.desks = d
	if a.cfg.File == "" {
		a.cfg.File = defaultHotDeskFile
	}
	if a.cfg.Logout != "" {
		if _, err := time.Parse("15:04", a.cfg.Logout); err != nil {
			return fmt.Errorf("app.hotdesk: logout %q is not HH:MM", a.cfg.Logout)
		}
	}
	if a.cfg.Hours < 0 {
		return errors.New("app.hotdesk: hours is less than 0")
	}
	return a.loadDesks()
}

// hotdesk is app.hotdesk: a user logs in at a shared phone (a desk)
// with the user number and the PIN. Then calls to the user ring the
// desk, and calls from the desk are calls from the user: the caller
// ID, the toll policy and the voicemail of the user.
//
//   - args: args[0] is "login", "logout" or "toggle" (the default).
//     "toggle" logs out the user of the desk, or asks for a log-in if
//     no user is at the desk.
func (a *App) hotdesk(ctx context.Context, call module.Call, args []string) error {
	from := call.Caller()
	desk := from.Desk
	if desk == "" {
		desk = from.User
	}
	if !from.Authenticated || from.Trunk != "" || !a.isDesk(desk) {
		guardLog(a, "app.hotdesk: refused", from)
		return call.Hangup(ctx, causeRejected)
	}
	mode := "toggle"
	if len(args) > 0 && args[0] != "" {
		mode = args[0]
	}
	_, busy := a.desks.DeskUser(desk)
	switch mode {
	case "logout":
	case "login":
		busy = false
	case "toggle":
	default:
		return fmt.Errorf("app.hotdesk: mode %q is not login, logout or toggle", mode)
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	s := a.session(ctx, call)
	defer s.keys.Stop()
	if mode == "logout" || busy {
		if a.Logout(desk) {
			a.log.Info("app.hotdesk: logout", "desk", desk)
		}
		return errors.Join(s.play.Play(ctx, tone.Accept.Source(), 0), call.Hangup(ctx, causeNormal))
	}
	user, err := a.login(ctx, s, "")
	if err != nil || user == "" {
		return errors.Join(err, call.Hangup(ctx, causeRejected))
	}
	if err := a.Login(desk, user); err != nil {
		return err
	}
	a.log.Info("app.hotdesk: login", "desk", desk, "user", user)
	return call.Hangup(ctx, causeNormal)
}

// isDesk tells if a device account can be a desk: it starts with a
// prefix of Config.Desks, or Config.Desks is empty.
func (a *App) isDesk(desk string) bool {
	if len(a.cfg.Desks) == 0 {
		return true
	}
	for _, p := range a.cfg.Desks {
		if strings.HasPrefix(desk, p) {
			return true
		}
	}
	return false
}

// until returns the end of a log-in that starts at now: the earlier of
// now + Config.Hours and the next Config.Logout. Zero is no end.
func (a *App) until(now time.Time) time.Time {
	var end time.Time
	if a.cfg.Hours > 0 {
		end = now.Add(time.Duration(a.cfg.Hours) * time.Hour)
	}
	if t, err := time.Parse("15:04", a.cfg.Logout); err == nil {
		at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		if !at.After(now) {
			at = at.AddDate(0, 0, 1)
		}
		if end.IsZero() || at.Before(end) {
			end = at
		}
	}
	return end
}

// Logins returns the users that are logged in at desks, sorted by
// desk.
func (a *App) Logins() []module.HotDesk { return a.desks.HotDesks() }

// Login logs a user in at a desk with no PIN, for a trusted source such
// as a paired computer (service/deskpair). The log-in has the same end
// as a log-in at the phone, and is saved.
//
//   - desk: the device account of the desk; it must be a desk.
//   - user: the user to log in.
func (a *App) Login(desk, user string) error {
	if !a.isDesk(desk) {
		return fmt.Errorf("app.hotdesk: %q is not a desk", desk)
	}
	now := a.now()
	a.desks.HotLogin(module.HotDesk{Desk: desk, User: user, Since: now, Until: a.until(now)})
	a.saveDesks()
	return nil
}

// DeskUser returns the user at a desk.
func (a *App) DeskUser(desk string) (string, bool) { return a.desks.DeskUser(desk) }

// Logout logs out the user of a desk and saves the log-ins. It tells
// if a user was logged in.
func (a *App) Logout(desk string) bool {
	_, ok := a.desks.HotLogout(desk)
	if ok {
		a.saveDesks()
	}
	return ok
}

// loadDesks reads the log-ins of the file into the host. It skips the
// expired log-ins. A missing file has no log-ins.
func (a *App) loadDesks() error {
	b, err := os.ReadFile(a.cfg.File)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("app.hotdesk: %w", err)
	}
	var ds []module.HotDesk
	if err := json.Unmarshal(b, &ds); err != nil {
		return fmt.Errorf("app.hotdesk: %s: %w", a.cfg.File, err)
	}
	now := a.now()
	for _, d := range ds {
		if d.Desk != "" && d.User != "" && (d.Until.IsZero() || d.Until.After(now)) {
			a.desks.HotLogin(d)
		}
	}
	return nil
}

// saveDesks writes the log-ins to the file: to a new file first, so
// that a crash does not leave half a file.
func (a *App) saveDesks() {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	b, err := json.MarshalIndent(a.desks.HotDesks(), "", " ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(a.cfg.File), 0o750)
	}
	if err == nil {
		tmp := a.cfg.File + ".new"
		if err = os.WriteFile(tmp, b, 0o640); err == nil {
			err = os.Rename(tmp, a.cfg.File)
		}
	}
	if err != nil {
		a.log.Error("app.hotdesk: the log-ins are not saved", "file", a.cfg.File, "err", err)
	}
}
