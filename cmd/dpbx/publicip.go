package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/service/ddns"
	"github.com/D-Modem/pbx/service/dnsprov"
	"github.com/D-Modem/pbx/service/portmap"
	"github.com/D-Modem/pbx/service/publicip"
)

// dnsConfig is the "dns" object of the configuration file: the DNS
// providers, and the names that follow the public address.
type dnsConfig struct {
	// Providers are the DNS providers, by a name that the other
	// settings use (docs/dns.md).
	Providers dnsprov.Config `json:"providers"`
	// DDNS are the host names to keep at the public address.
	DDNS []ddns.Name `json:"ddns"`
}

// needsPublicIP tells if a setting needs the public address: a
// "public_ip" object, a name of the dynamic DNS, "host": "auto" in
// "sip", or "public": "auto" on a network.
func (cfg *fileConfig) needsPublicIP() bool {
	if cfg.PublicIP != nil || (cfg.DNS != nil && len(cfg.DNS.DDNS) > 0) {
		return true
	}
	var s struct {
		Host string `json:"host"`
	}
	if json.Unmarshal(cfg.SIP, &s) == nil && s.Host == "auto" {
		return true
	}
	for _, name := range cfg.Networks.Names() {
		if cfg.Networks.PublicAuto(name) {
			return true
		}
	}
	return false
}

// checkDNS checks the "public_ip", "dns" and "port_forward" objects,
// before serve starts anything.
func (cfg *fileConfig) checkDNS(log *slog.Logger) error {
	if _, _, err := cfg.openDNS(log); err != nil {
		return err
	}
	_, err := cfg.openPortForward(log)
	return err
}

// sipPort returns the UDP port of "sip.addr"; default 5060.
func (cfg *fileConfig) sipPort() string {
	var s struct {
		Addr string `json:"addr"`
	}
	if json.Unmarshal(cfg.SIP, &s) == nil && s.Addr != "" {
		if _, port, err := net.SplitHostPort(s.Addr); err == nil {
			return port
		}
	}
	return "5060"
}

// openPortForward makes the port mapper of "port_forward"; nil if the
// configuration has none. The default port is the SIP port.
func (cfg *fileConfig) openPortForward(log *slog.Logger) (*portmap.Mapper, error) {
	if cfg.PortForward == nil {
		return nil, nil
	}
	return portmap.New(*cfg.PortForward, []string{"udp:" + cfg.sipPort()}, log)
}

// openDNS makes the public address watcher and the dynamic DNS updater
// of the configuration. Each is nil if the configuration does not need
// it.
func (cfg *fileConfig) openDNS(log *slog.Logger) (*publicip.Watcher, *ddns.Updater, error) {
	var w *publicip.Watcher
	if cfg.needsPublicIP() {
		var pc publicip.Config
		if cfg.PublicIP != nil {
			pc = *cfg.PublicIP
		}
		var err error
		if w, err = publicip.New(pc, log); err != nil {
			return nil, nil, err
		}
	}
	if cfg.DNS == nil || len(cfg.DNS.DDNS) == 0 {
		if cfg.DNS != nil {
			if _, err := dnsprov.OpenAll(cfg.DNS.Providers); err != nil {
				return nil, nil, err
			}
		}
		return w, nil, nil
	}
	provs, err := dnsprov.OpenAll(cfg.DNS.Providers)
	if err != nil {
		return nil, nil, err
	}
	u, err := ddns.New(cfg.DNS.DDNS, provs, log)
	if err != nil {
		return nil, nil, err
	}
	return w, u, nil
}

// startDNS starts the port mapper, the public address watcher and the
// dynamic DNS until ctx ends, and gives the public address to the
// modules. The returned function waits until the port mapper removed
// its mappings after ctx ended.
func startDNS(ctx context.Context, cfg *fileConfig, sw *core.Switch, log *slog.Logger) (wait func(), err error) {
	wait = func() {}
	pm, err := cfg.openPortForward(log)
	if err != nil {
		return wait, err
	}
	if pm != nil {
		done := make(chan struct{})
		go func() { pm.Run(ctx); close(done) }() // it removes the mappings when ctx ends
		wait = func() {
			select {
			case <-done:
			case <-time.After(6 * time.Second):
			}
		}
	}
	w, u, err := cfg.openDNS(log)
	if err != nil || w == nil {
		return wait, err
	}
	// The first check runs now, so that the SIP sockets start with the
	// public address. With no internet, it waits 5 seconds at most.
	first, cancel := context.WithTimeout(ctx, 5*time.Second)
	w.Check(first)
	cancel()
	go w.Run(ctx)
	sw.SetPublicIP(w)
	if u != nil {
		go u.Run(ctx, w)
	}
	return wait, nil
}
