package guard

import "time"

// Limiter is a token bucket for each key: for example, at most 5 SIP
// REGISTER requests each minute from one IP address, with a burst of 10.
type Limiter struct {
	rate  float64 // tokens each second
	burst float64
	now   Clock
	t     *keyed[bucket]
}

// bucket is the state of one key.
type bucket struct {
	tokens float64
	last   time.Time
}

// NewLimiter returns a Limiter.
//
//   - perMinute: the steady number of requests each minute for one key.
//   - burst: the number of requests that a key can send at once.
//   - now: the clock; nil for time.Now.
func NewLimiter(perMinute, burst int, now Clock) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{rate: float64(perMinute) / 60, burst: float64(burst), now: now, t: newKeyed[bucket]()}
}

// Allow takes one token for key. It returns false if the key has no
// token.
//
//   - key: for example the source IP address.
func (l *Limiter) Allow(key string) bool {
	now := l.now()
	ok := false
	l.t.with(key, func(b *bucket) {
		if b.last.IsZero() {
			b.tokens = l.burst
		} else {
			b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
		}
		b.last = now
		if b.tokens >= 1 {
			b.tokens--
			ok = true
		}
	})
	return ok
}

// Prune removes the keys whose buckets are full again. Call it each
// few minutes.
func (l *Limiter) Prune() {
	now := l.now()
	full := time.Duration(l.burst / l.rate * float64(time.Second))
	l.t.prune(func(b *bucket) bool { return now.Sub(b.last) > full })
}
