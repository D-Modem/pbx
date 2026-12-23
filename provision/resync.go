package provision

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/D-Modem/pbx/store"
)

// Resyncer makes a device get its configuration again: it tells the
// device to fetch its files, or it sends them.
type Resyncer func(ctx context.Context, s *Server, dev store.Device) error

// resyncers are the resync methods by name. cmd/dpbx adds "sip-notify"
// with RegisterResyncer, because it needs the SIP channel.
var resyncers = map[string]Resyncer{
	"ssh-push": func(ctx context.Context, s *Server, dev store.Device) error {
		if s.opt.SSH == nil {
			return errors.New("provision: ssh-push: no SSH client (set provision.ssh)")
		}
		return s.opt.SSH.Push(ctx, s, dev)
	},
	// sip-notify needs the SIP channel: cmd/dpbx replaces this one with
	// RegisterResyncer.
	"sip-notify": func(context.Context, *Server, store.Device) error {
		return errors.New("provision: sip-notify: no SIP channel")
	},
}

// RegisterResyncer adds a resync method that manifests can name. Call it
// before LoadCatalog.
func RegisterResyncer(name string, r Resyncer) { resyncers[name] = r }

// ErrNoResync tells that the profile of a device has no resync method.
var ErrNoResync = errors.New("provision: the profile has no resync method")

// Resync runs the resync method of the profile of a device.
func (s *Server) Resync(ctx context.Context, dev store.Device) error {
	p := s.catalog.Profile(dev.Profile)
	if p == nil {
		return fmt.Errorf("provision: no profile %q", dev.Profile)
	}
	r, ok := resyncers[p.Resync.Method]
	if !ok {
		return ErrNoResync
	}
	return r(ctx, s, dev)
}

// resyncLater runs Resync after ResyncDelay, in its own goroutine. It
// tries again 5 times, each 1 minute later, because a device that
// applies a new file can need some minutes (an IOS gateway makes its
// SSH keys).
func (s *Server) resyncLater(dev store.Device) {
	go func() {
		wait := s.opt.ResyncDelay
		for try := 1; try <= 6; try++ {
			time.Sleep(wait)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			err := s.Resync(ctx, dev)
			cancel()
			if err == nil {
				s.opt.Log.Info("provision: resync done", "device", dev.MAC)
				return
			}
			s.opt.Log.Warn("provision: resync failed", "device", dev.MAC, "try", try, "err", err)
			wait = time.Minute
		}
	}()
}
