package guard

import "time"

// Banlist bans a key (an IP address or a user name) after too many
// failed authentications in a time window, as fail2ban does.
type Banlist struct {
	max    int           // failures that start a ban
	window time.Duration // the time in which the failures count
	ban    time.Duration // the length of a ban
	now    Clock
	t      *keyed[failures]
}

// failures is the state of one key.
type failures struct {
	count  int
	first  time.Time // the first failure in the current window
	banEnd time.Time
}

// NewBanlist returns a Banlist.
//
//   - max: the number of failures in window that starts a ban.
//   - window: the time in which failures count.
//   - ban: the length of a ban.
//   - now: the clock; nil for time.Now.
func NewBanlist(max int, window, ban time.Duration, now Clock) *Banlist {
	if now == nil {
		now = time.Now
	}
	return &Banlist{max: max, window: window, ban: ban, now: now, t: newKeyed[failures]()}
}

// Banned tells if key is banned now.
func (b *Banlist) Banned(key string) bool {
	now := b.now()
	banned := false
	b.t.with(key, func(f *failures) { banned = now.Before(f.banEnd) })
	return banned
}

// Fail records a failed authentication. It returns true if the key is
// banned after it.
func (b *Banlist) Fail(key string) bool {
	now := b.now()
	banned := false
	b.t.with(key, func(f *failures) {
		if now.Sub(f.first) > b.window {
			f.count, f.first = 0, now
		}
		f.count++
		if f.count >= b.max {
			f.banEnd = now.Add(b.ban)
			f.count = 0
		}
		banned = now.Before(f.banEnd)
	})
	return banned
}

// Success clears the failures of a key after a good authentication. It
// does not end a ban.
func (b *Banlist) Success(key string) {
	b.t.with(key, func(f *failures) { f.count = 0 })
}

// Prune removes the keys with no ban and no recent failure.
func (b *Banlist) Prune() {
	now := b.now()
	b.t.prune(func(f *failures) bool { return now.After(f.banEnd) && now.Sub(f.first) > b.window })
}
