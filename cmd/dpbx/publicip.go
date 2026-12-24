package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"log/slog"
	"net"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/service/acme"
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

// netServices are the services of the public address: the port
// mapper, the public address watcher, the dynamic DNS and ACME. Each is
// nil if the configuration does not need it.
type netServices struct {
	mapper  *portmap.Mapper
	watcher *publicip.Watcher
	ddns    *ddns.Updater
	acme    *acme.Manager
}

// checkDNS checks the "public_ip", "dns", "port_forward" and "acme"
// objects, before serve starts anything.
func (cfg *fileConfig) checkDNS(log *slog.Logger) error {
	_, err := cfg.openNet(log)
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

// openNet makes the services of the public address.
func (cfg *fileConfig) openNet(log *slog.Logger) (netServices, error) {
	var ns netServices
	var err error
	if cfg.PortForward != nil {
		if ns.mapper, err = portmap.New(*cfg.PortForward, []string{"udp:" + cfg.sipPort()}, log); err != nil {
			return ns, err
		}
	}
	if cfg.needsPublicIP() {
		var pc publicip.Config
		if cfg.PublicIP != nil {
			pc = *cfg.PublicIP
		}
		if ns.watcher, err = publicip.New(pc, log); err != nil {
			return ns, err
		}
	}
	var provs dnsprov.Set
	if cfg.DNS != nil {
		if provs, err = dnsprov.OpenAll(cfg.DNS.Providers); err != nil {
			return ns, err
		}
		if len(cfg.DNS.DDNS) > 0 {
			if ns.ddns, err = ddns.New(cfg.DNS.DDNS, provs, log); err != nil {
				return ns, err
			}
		}
	}
	if cfg.ACME != nil {
		if ns.acme, err = acme.New(*cfg.ACME, provs, log); err != nil {
			return ns, err
		}
	}
	return ns, nil
}

// startNet starts the services of the public address until ctx ends,
// and gives the public address and the ACME certificate to the
// modules. The returned function waits until the port mapper removed
// its mappings after ctx ended.
func startNet(ctx context.Context, cfg *fileConfig, sw *core.Switch, log *slog.Logger) (ns netServices, wait func(), err error) {
	wait = func() {}
	if ns, err = cfg.openNet(log); err != nil {
		return ns, wait, err
	}
	if ns.mapper != nil {
		done := make(chan struct{})
		go func() { ns.mapper.Run(ctx); close(done) }() // it removes the mappings when ctx ends
		wait = func() {
			select {
			case <-done:
			case <-time.After(6 * time.Second):
			}
		}
	}
	if ns.acme != nil {
		sw.SetCertificate(ns.acme)
		go ns.acme.Run(ctx)
	}
	if w := ns.watcher; w != nil {
		// The first check runs now, so that the SIP sockets start with
		// the public address. With no internet, it waits 5 seconds at
		// most.
		first, cancel := context.WithTimeout(ctx, 5*time.Second)
		w.Check(first)
		cancel()
		go w.Run(ctx)
		sw.SetPublicIP(w)
		if ns.ddns != nil {
			go ns.ddns.Run(ctx, w)
		}
	}
	return ns, wait, nil
}

// getCertificate returns the GetCertificate of ACME, or nil.
func (ns netServices) getCertificate() func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	if ns.acme == nil {
		return nil
	}
	return ns.acme.GetCertificate
}
