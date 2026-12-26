package main

import (
	"errors"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/modules/conference"
	"github.com/D-Modem/pbx/modules/dial"
	"github.com/D-Modem/pbx/system/health"
	"github.com/D-Modem/pbx/system/web"
)

// errNoQueues tells that no route uses app.queue.
var errNoQueues = errors.New("no route uses app.queue")

// liveApps gives the GUI the queues of app.queue and the rooms of
// app.conference. It finds the app at each use, because a reload can
// make a new instance.
type liveApps struct{ dp *core.Dialplan }

// setLive gives the GUI the queues and conferences pages, for the apps
// that the routes use.
//
//   - deps: the dependencies of the GUI.
//   - dp: the dialplan, which has the apps.
func setLive(deps *web.Deps, dp *core.Dialplan) {
	l := liveApps{dp}
	if _, ok := l.queueApp(); ok {
		deps.Queues = l
	}
	if _, ok := l.conferenceApp(); ok {
		deps.Conferences = l
	}
}

// queueApp returns app.queue, if a route uses it.
func (l liveApps) queueApp() (*dial.App, bool) {
	a, _ := l.dp.App("app.queue")
	q, ok := a.(*dial.App)
	return q, ok
}

// conferenceApp returns app.conference, if a route uses it.
func (l liveApps) conferenceApp() (*conference.App, bool) {
	a, _ := l.dp.App("app.conference")
	c, ok := a.(*conference.App)
	return c, ok
}

// Queues returns the state of the queues (web.Queues).
func (l liveApps) Queues() []web.Queue {
	q, ok := l.queueApp()
	if !ok {
		return nil
	}
	var out []web.Queue
	for _, s := range q.Queues() {
		wq := web.Queue{Name: s.Name, Waiting: s.Waiting, Longest: time.Duration(s.Longest) * time.Second,
			Level: s.Level, LevelCalls: s.Calls, Target: s.Target, Seconds: s.Seconds, Goal: s.Goal}
		for _, m := range s.Members {
			wq.Members = append(wq.Members, web.QueueMember{Target: m.Target, Agent: m.Dynamic, Busy: m.Busy, Calls: m.Calls,
				State: m.State, Since: m.Since})
		}
		for _, c := range s.Callers {
			wq.Callers = append(wq.Callers, web.QueueCaller{ID: c.ID, Number: c.Number, Name: c.Name, Wait: time.Duration(c.Wait) * time.Second, Picked: c.Picked})
		}
		out = append(out, wq)
	}
	return out
}

// serviceLevels returns the live service level of each queue, for the
// health check of the queues.
func (l liveApps) serviceLevels() []health.Queue {
	q, ok := l.queueApp()
	if !ok {
		return nil
	}
	var out []health.Queue
	for _, s := range q.Queues() {
		out = append(out, health.Queue{Name: s.Name, Level: s.Level, Calls: s.Calls, Target: s.Target, MinCalls: s.MinCalls})
	}
	return out
}

// SetPaused pauses a member in all its queues, or ends the pause
// (web.Queues).
func (l liveApps) SetPaused(target string, paused bool) error {
	q, ok := l.queueApp()
	if !ok {
		return errNoQueues
	}
	return q.SetPaused(target, paused)
}

// Pick gives a waiting caller to a member (web.Queues).
func (l liveApps) Pick(queue string, id int64, target string) error {
	q, ok := l.queueApp()
	if !ok {
		return errNoQueues
	}
	return q.Pick(queue, id, target)
}

// SetAgent logs a member in or out of a queue (web.Queues).
func (l liveApps) SetAgent(queue, target string, in bool) error {
	q, ok := l.queueApp()
	if !ok {
		return errNoQueues
	}
	return q.SetAgent(queue, target, in)
}

// Campaigns returns the outbound campaigns (web.Queues).
func (l liveApps) Campaigns() []web.Campaign {
	q, ok := l.queueApp()
	if !ok {
		return nil
	}
	var out []web.Campaign
	for _, c := range q.Campaigns() {
		out = append(out, web.Campaign{Name: c.Name, Queue: c.Queue, Running: c.Running, Pending: c.Pending,
			Calling: c.Calling, Connected: c.Connected, Abandoned: c.Abandoned, Failed: c.Failed, Blocked: c.Blocked})
	}
	return out
}

// SetCampaign starts or stops a campaign (web.Queues).
func (l liveApps) SetCampaign(name string, run bool) error {
	q, ok := l.queueApp()
	if !ok {
		return errNoQueues
	}
	return q.SetCampaign(name, run)
}

// AddNumbers adds numbers to a campaign (web.Queues).
func (l liveApps) AddNumbers(name string, numbers []string) (int, error) {
	q, ok := l.queueApp()
	if !ok {
		return 0, errNoQueues
	}
	return q.AddNumbers(name, numbers)
}

// Rooms returns the rooms that have members (web.Conferences).
func (l liveApps) Rooms() []web.Room {
	c, ok := l.conferenceApp()
	if !ok {
		return nil
	}
	var out []web.Room
	for _, r := range c.Rooms() {
		wr := web.Room{Name: r.Name}
		for _, m := range c.Members(r.Name) {
			wr.Members = append(wr.Members, web.RoomMember(m))
		}
		out = append(out, wr)
	}
	return out
}

// Mute mutes or unmutes a member of a room (web.Conferences).
func (l liveApps) Mute(room string, id int, on bool) bool {
	c, ok := l.conferenceApp()
	return ok && c.Mute(room, id, on)
}

// Kick hangs up a member of a room (web.Conferences).
func (l liveApps) Kick(room string, id int) bool {
	c, ok := l.conferenceApp()
	return ok && c.Kick(room, id)
}

// Owned returns the rooms of a user (web.Conferences).
func (l liveApps) Owned(user string) []web.OwnedRoom {
	c, ok := l.conferenceApp()
	if !ok {
		return nil
	}
	var out []web.OwnedRoom
	for _, r := range c.Owned(user) {
		wr := web.OwnedRoom{Name: r.Name, PIN: r.PIN, Locked: r.Locked}
		for _, m := range r.Members {
			wr.Members = append(wr.Members, web.RoomMember(m))
		}
		out = append(out, wr)
	}
	return out
}

// errNoConferences tells that no route uses app.conference.
var errNoConferences = errors.New("no route uses app.conference")

// SetPIN sets the PIN of a room of a user (web.Conferences).
func (l liveApps) SetPIN(user, room, pin string) error {
	c, ok := l.conferenceApp()
	if !ok {
		return errNoConferences
	}
	return c.SetPIN(user, room, pin)
}

// SetLocked locks or unlocks a room of a user (web.Conferences).
func (l liveApps) SetLocked(user, room string, on bool) error {
	c, ok := l.conferenceApp()
	if !ok {
		return errNoConferences
	}
	return c.SetLocked(user, room, on)
}
