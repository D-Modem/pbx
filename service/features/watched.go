package features

import (
	"context"
	"sync"

	"github.com/D-Modem/pbx/module"
)

// Watched tells the watchers of each change of the settings of a user,
// for example the SIP channel, which shows DND and the forwards on the
// keys of the phones (as-feature-event). Each part of D-PBX that
// changes the settings (the web GUI, the user portal, the feature
// codes, the phone keys) goes through it.
type Watched struct {
	module.Features

	mu       sync.Mutex
	watchers []func(user string, f module.UserFeatures)
}

// Watch adds a watcher. It gets the user and the new settings after
// each change.
func (w *Watched) Watch(fn func(user string, f module.UserFeatures)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.watchers = append(w.watchers, fn)
}

// SetUserFeatures replaces the settings of a user and tells the
// watchers. A save that changes nothing tells no one.
func (w *Watched) SetUserFeatures(ctx context.Context, user string, f module.UserFeatures) error {
	old, err := w.Features.UserFeatures(ctx, user)
	if err := w.Features.SetUserFeatures(ctx, user, f); err != nil {
		return err
	}
	if err == nil && old.Equal(f) {
		return nil
	}
	w.mu.Lock()
	list := w.watchers
	w.mu.Unlock()
	for _, fn := range list {
		fn(user, f)
	}
	return nil
}
