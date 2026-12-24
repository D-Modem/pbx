package core

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/network"
)

// SetNetworks sets the named networks that the modules bind to. Call it
// before the modules load.
//
//   - n: the networks; nil for none.
func (s *Switch) SetNetworks(n network.Set) { s.networks.Store(&n) }

// Networks returns the named networks (module.Networks).
func (h *host) Networks() network.Set {
	if p := h.sw.networks.Load(); p != nil {
		return *p
	}
	return nil
}

// SetPublicIP sets the source of the public address of D-PBX behind NAT
// (module.PublicIP). Call it before the modules load.
func (s *Switch) SetPublicIP(p module.PublicIP) { s.publicIP.Store(&p) }

// PublicIP returns the last public address (module.PublicIP). It is not
// valid if there is no source.
func (h *host) PublicIP() netip.Addr {
	if p := h.sw.publicIP.Load(); p != nil {
		return (*p).PublicIP()
	}
	return netip.Addr{}
}

// OnPublicIP calls f after each change of the public address
// (module.PublicIP). With no source, f is never called.
func (h *host) OnPublicIP(f func(netip.Addr)) (cancel func()) {
	if p := h.sw.publicIP.Load(); p != nil {
		return (*p).OnPublicIP(f)
	}
	return func() {}
}

// SetCertificate sets the source of the ACME certificate
// (module.Certificate). Call it before the modules load.
func (s *Switch) SetCertificate(c module.Certificate) { s.cert.Store(&c) }

// GetCertificate returns the ACME certificate (module.Certificate).
func (h *host) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if c := h.sw.cert.Load(); c != nil {
		return (*c).GetCertificate(hello)
	}
	return nil, errors.New("no \"acme\" in the configuration")
}

// SetCalendars sets the calendars (module.Calendars). Call it before
// the modules load.
func (s *Switch) SetCalendars(c module.Calendars) { s.calendars.Store(&c) }

// Busy tells if a calendar has a busy event at a time
// (module.Calendars).
func (h *host) Busy(name string, t time.Time) (bool, error) {
	if c := h.sw.calendars.Load(); c != nil {
		return (*c).Busy(name, t)
	}
	return false, fmt.Errorf("no calendar %q: no \"calendars\" in the configuration", name)
}

// RecordSession starts a recording session with the first channel that
// records sessions (module.SessionRecorder). It returns
// module.ErrNoRecorder if no channel has a recording server.
func (h *host) RecordSession(ctx context.Context, m module.RecordingMeta) (module.RecordingSession, error) {
	for _, ch := range h.sw.channels {
		if r, ok := ch.(module.SessionRecorder); ok {
			s, err := r.RecordSession(ctx, m)
			if errors.Is(err, module.ErrNoRecorder) {
				continue
			}
			return s, err
		}
	}
	return nil, module.ErrNoRecorder
}
