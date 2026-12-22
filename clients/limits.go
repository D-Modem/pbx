package clients

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrLimit tells that a client has used all of a limit.
var ErrLimit = errors.New("clients: limit reached")

// Limit is the use that a client can have. A zero field is no limit.
type Limit struct {
	MinutesDay  int   `json:"minutes_day"`  // connected minutes in one day
	SessionsDay int   `json:"sessions_day"` // sessions in one day
	MBMonth     int64 `json:"mb_month"`     // megabytes (10^6) in both directions in one calendar month
}

// none tells if the limit has no fields.
func (l Limit) none() bool { return l == Limit{} }

// LevelLimit is the limit of the clients with an access level of the
// BBS at or above MinLevel.
type LevelLimit struct {
	MinLevel int `json:"min_level"`
	Limit
}

// Limits selects the limit of each client.
type Limits struct {
	// Default is the limit of a client that no other entry selects.
	Default Limit `json:"default"`
	// Levels are limits by access level. The entry with the highest
	// MinLevel at or below the level of the client applies.
	Levels []LevelLimit `json:"levels"`
	// Users are limits of single clients, by user name. They apply
	// before Levels.
	Users map[string]Limit `json:"users"`
	// Sysops makes the limits apply to sysops too. By default, a sysop
	// has no limit.
	Sysops bool `json:"sysops"`
}

// For returns the limit of a client.
//
//   - c: the client.
func (l *Limits) For(c *Client) Limit {
	if l == nil || (c.Sysop && !l.Sysops) {
		return Limit{}
	}
	if u, ok := l.Users[c.Name]; ok {
		return u
	}
	best, found := Limit{}, -1
	for _, lv := range l.Levels {
		if lv.MinLevel <= c.Level && lv.MinLevel > found {
			best, found = lv.Limit, lv.MinLevel
		}
	}
	if found >= 0 {
		return best
	}
	return l.Default
}

// Allowance is what a client can still use in a new session.
type Allowance struct {
	Time     time.Duration // the connected time; valid if HasTime
	HasTime  bool
	Bytes    int64 // the bytes in both directions; valid if HasBytes
	HasBytes bool
}

// Allowance returns what a client can still use now, from the usage
// history. It returns ErrLimit if the client has used all of one
// limit.
//
//   - name: the log-in name.
//   - lim: the limit of the client (Limits.For).
//   - now: the time now. The day and the month are those of its
//     location.
func (d *Directory) Allowance(ctx context.Context, name string, lim Limit, now time.Time) (Allowance, error) {
	var a Allowance
	if lim.none() {
		return a, nil
	}
	y, m, day := now.Date()
	if lim.MinutesDay > 0 || lim.SessionsDay > 0 {
		u, err := d.Usage(ctx, name, time.Date(y, m, day, 0, 0, 0, 0, now.Location()))
		if err != nil {
			return a, err
		}
		if lim.SessionsDay > 0 && u.Sessions >= lim.SessionsDay {
			return a, fmt.Errorf("%w: %d sessions today", ErrLimit, u.Sessions)
		}
		if lim.MinutesDay > 0 {
			a.Time, a.HasTime = time.Duration(lim.MinutesDay)*time.Minute-u.Time, true
			if a.Time <= 0 {
				return a, fmt.Errorf("%w: %d minutes today", ErrLimit, lim.MinutesDay)
			}
		}
	}
	if lim.MBMonth > 0 {
		u, err := d.Usage(ctx, name, time.Date(y, m, 1, 0, 0, 0, 0, now.Location()))
		if err != nil {
			return a, err
		}
		a.Bytes, a.HasBytes = lim.MBMonth*1_000_000-u.BytesIn-u.BytesOut, true
		if a.Bytes <= 0 {
			return a, fmt.Errorf("%w: %d MB this month", ErrLimit, lim.MBMonth)
		}
	}
	return a, nil
}
