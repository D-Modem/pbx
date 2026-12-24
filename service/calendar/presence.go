package calendar

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"
)

// Presence is one user whose presence follows a calendar.
type Presence struct {
	User     string `json:"user"`     // the SIP user
	Calendar string `json:"calendar"` // the name of a calendar in "sources"
	Note     string `json:"note"`     // the note during a busy event; default "In a meeting"
	Summary  bool   `json:"summary"`  // add the summary of the event to the note
}

// StatusSetter sets the published status of a SIP user for a time.
// The SIP channel implements it.
type StatusSetter interface {
	SetStatus(user, basic, note string, d time.Duration)
}

// checkEvery is the time between two looks at the presence calendars.
const checkEvery = time.Minute

// Follower sets the presence of users from their calendars.
type Follower struct {
	set   *Set
	users []Presence
	to    StatusSetter
	sent  map[string]Event // the event of each user whose status Follower set
}

// NewFollower checks the presence entries against the calendars.
func NewFollower(s *Set, users []Presence, to StatusSetter) (*Follower, error) {
	for i, p := range users {
		if p.User == "" {
			return nil, fmt.Errorf("calendars.presence[%d]: no user", i)
		}
		if !s.Has(p.Calendar) {
			return nil, fmt.Errorf("calendars.presence[%d]: no calendar %q in sources", i, p.Calendar)
		}
	}
	return &Follower{set: s, users: slices.Clone(users), to: to, sent: map[string]Event{}}, nil
}

// note returns the note of a user during an event.
func (p Presence) note(ev Event) string {
	n := cmp.Or(p.Note, "In a meeting")
	if p.Summary && ev.Summary != "" {
		n += ": " + ev.Summary
	}
	return n + " until " + ev.End.Local().Format("15:04")
}

// Sync sets the status of each user once. A user with a busy event
// gets the note until the end of the event. If the event goes away
// before its end, for example when a person cancels it, Sync removes
// the note that it set.
func (f *Follower) Sync(now time.Time) {
	for _, p := range f.users {
		ev, busy := f.set.At(p.Calendar, now)
		last, had := f.sent[p.User]
		switch {
		case busy && (!had || last != ev):
			f.to.SetStatus(p.User, "open", p.note(ev), ev.End.Sub(now))
			f.sent[p.User] = ev
		case !busy && had:
			if last.End.After(now) {
				f.to.SetStatus(p.User, "open", "", 0) // the event went away early
			}
			delete(f.sent, p.User)
		}
	}
}

// Run calls Sync each minute until ctx ends.
func (f *Follower) Run(ctx context.Context) {
	t := time.NewTicker(checkEvery)
	defer t.Stop()
	for {
		f.Sync(f.set.now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
