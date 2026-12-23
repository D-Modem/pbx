package provision

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/D-Modem/pbx/system/store"
)

// Resyncer makes a device get its configuration again: it tells the
// device to fetch its files, or it sends them.
type Resyncer func(ctx context.Context, s *Server, dev store.Device) error

// resyncers are the resync methods by name. More methods can be added
// with RegisterResyncer.
var resyncers = map[string]Resyncer{
	"ssh-push": func(ctx context.Context, s *Server, dev store.Device) error {
		if s.opt.SSH == nil {
			return errors.New("provision: ssh-push: no SSH client (set provision.ssh)")
		}
		return s.opt.SSH.Push(ctx, s, dev)
	},
	"sip-notify": sipNotify,
}

// Notifier sends an out-of-dialog SIP NOTIFY to a registered user, for
// example (*sip.Channel).Notify.
type Notifier func(ctx context.Context, user, event string) error

// SetNotifier gives the server the SIP channel for the "sip-notify"
// resync method. Until then, that method returns an error.
func (s *Server) SetNotifier(n Notifier) { s.notify.Store(&n) }

// sipNotify sends the NOTIFY event of the profile (default "check-sync")
// to the SIP user of each line, until one line answers. One registered
// account is enough: the device then fetches all its files.
func sipNotify(ctx context.Context, s *Server, dev store.Device) error {
	n := s.notify.Load()
	if n == nil {
		return errors.New("provision: sip-notify: no SIP channel")
	}
	event := cmpOr(s.catalog.Profile(dev.Profile).Resync.Event, "check-sync")
	lines, err := s.store.DeviceLines(ctx, dev.ID)
	if err != nil {
		return err
	}
	if len(lines) == 0 {
		return errors.New("provision: sip-notify: the device has no lines")
	}
	var errs []error
	for _, l := range lines {
		err := (*n)(ctx, l.Extension.SIPUser, event)
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", l.Extension.SIPUser, err))
	}
	return fmt.Errorf("provision: sip-notify: %w", errors.Join(errs...))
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
