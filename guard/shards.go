// Package guard protects D-PBX against toll fraud: password guessing,
// registration floods, outbound calls without authentication, calls to
// costly destinations, and too many calls or too much spend on a trunk.
//
// Each check is fast and safe for use by many goroutines, because the
// SIP layer calls them for each request.
package guard

import (
	"hash/maphash"
	"sync"
	"time"
)

// Clock returns the current time. Tests give a fake clock.
type Clock func() time.Time

// numShards is the number of locks in a keyed table. More shards mean
// less lock contention when many sources send requests at once.
const numShards = 64

// keyed is a table of per-key state (for example, per source IP) split
// into shards, each with its own lock. Limiter and Banlist use it.
type keyed[T any] struct {
	seed   maphash.Seed
	shards [numShards]struct {
		sync.Mutex
		m map[string]*T
	}
}

// newKeyed returns an empty table.
func newKeyed[T any]() *keyed[T] {
	k := &keyed[T]{seed: maphash.MakeSeed()}
	for i := range k.shards {
		k.shards[i].m = map[string]*T{}
	}
	return k
}

// with runs fn on the state of key while it holds the shard lock. It
// makes the state if it does not exist.
//
//   - key: for example a source IP address.
//   - fn: reads and changes the state. It must be fast.
func (k *keyed[T]) with(key string, fn func(v *T)) {
	s := &k.shards[maphash.String(k.seed, key)%numShards]
	s.Lock()
	v, ok := s.m[key]
	if !ok {
		v = new(T)
		s.m[key] = v
	}
	fn(v)
	s.Unlock()
}

// prune removes each state for which drop returns true. Call it from
// time to time, so that the table does not grow without limit.
//
//   - drop: tells if a state is old.
func (k *keyed[T]) prune(drop func(v *T) bool) {
	for i := range k.shards {
		s := &k.shards[i]
		s.Lock()
		for key, v := range s.m {
			if drop(v) {
				delete(s.m, key)
			}
		}
		s.Unlock()
	}
}

// size returns the number of keys. Only the tests use it.
func (k *keyed[T]) size() int {
	n := 0
	for i := range k.shards {
		k.shards[i].Lock()
		n += len(k.shards[i].m)
		k.shards[i].Unlock()
	}
	return n
}
