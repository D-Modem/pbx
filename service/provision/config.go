package provision

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/D-Modem/pbx/system/network"
)

// Config is the "provision" object of the configuration file.
type Config struct {
	// Network is the network (from "networks") that the file servers
	// listen on and that the devices are on; default: the first voice
	// network, or all addresses if there are no networks.
	Network   string `json:"network"`
	HTTPPort  uint16 `json:"http_port"`  // default 8088; 0 with HTTPSPort set for no HTTP
	HTTPSPort uint16 `json:"https_port"` // default 8443
	// TFTPPort is the TFTP port; 0 (the default) for no TFTP server.
	// Devices use port 69, which needs CAP_NET_BIND_SERVICE on Linux.
	TFTPPort uint16 `json:"tftp_port"`
	// SSH is the client of the "ssh-push" method, for Cisco IOS
	// gateways; nil for no SSH push.
	SSH  *SSHConfig `json:"ssh"`
	Cert string     `json:"cert"` // a PEM certificate file; empty for a self-signed one
	Key  string     `json:"key"`  // its PEM key file
	// ACME uses the certificate of "acme" for HTTPS, in place of Cert
	// and Key. Until D-PBX has that certificate, HTTPS uses a
	// self-signed one.
	ACME bool `json:"acme"`
	// GetCertificate gives the ACME certificate; dpbx sets it.
	GetCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error) `json:"-"`
	Allow          []string                                             `json:"allow"`    // source prefixes; default the private address ranges
	Profiles       string                                               `json:"profiles"` // a folder of more profiles; empty for the built-in ones
	SIPHost        string                                               `json:"sip_host"` // the SIP server for the devices; default the address of Network
	SIPPort        int                                                  `json:"sip_port"` // default 5060
	NTP            string                                               `json:"ntp"`      // the time server for the devices; empty for none
	// MinTLS is the lowest TLS version of the HTTPS server: "1.2"
	// (the default) or "1.3". Devices with firmware that has only TLS
	// 1.0 or 1.1 must use HTTP on the voice network.
	MinTLS string `json:"min_tls"`
}

// SSHConfig is the "ssh" object of the provisioning configuration.
type SSHConfig struct {
	// Network is the network of the SSH connections; default the first
	// management network.
	Network string `json:"network"`
	// Timeout is the time for one push, in seconds; default 120.
	Timeout int `json:"timeout"`
}

// Service is a running provisioning server.
type Service struct {
	*Server
	servers []*http.Server
	tftp    net.PacketConn
	done    chan error
}

// Start loads the profiles and starts the HTTP and HTTPS servers.
//
//   - cfg: the configuration.
//   - nets: the "networks" object; nil for none.
//   - s: the store.
//   - log: the log; nil for none.
func Start(ctx context.Context, cfg Config, nets network.Set, s Store, log *slog.Logger) (*Service, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	cat, err := LoadCatalog(cfg.Profiles)
	if err != nil {
		return nil, err
	}
	opt, err := options(&cfg, nets, log)
	if err != nil {
		return nil, err
	}
	svc := &Service{Server: NewServer(s, cat, opt), done: make(chan error, 2)}
	host := opt.Addresses.SIPHost

	type listener struct {
		port uint16
		tls  bool
	}
	var ls []listener
	if cfg.HTTPPort != 0 {
		ls = append(ls, listener{cfg.HTTPPort, false})
	}
	if cfg.HTTPSPort != 0 {
		ls = append(ls, listener{cfg.HTTPSPort, true})
	}
	for _, l := range ls {
		addr, err := nets.Listen(cfg.Network, l.port)
		if err != nil {
			return nil, errors.Join(err, svc.Close())
		}
		hs := &http.Server{Addr: addr, Handler: svc, ReadHeaderTimeout: 10 * time.Second, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
		if l.tls {
			cert, err := certificate(cfg, host)
			if err != nil {
				return nil, errors.Join(err, svc.Close())
			}
			minTLS := uint16(tls.VersionTLS12)
			if cfg.MinTLS == "1.3" {
				minTLS = tls.VersionTLS13
			} else if cfg.MinTLS != "" && cfg.MinTLS != "1.2" {
				return nil, errors.Join(fmt.Errorf("provision: min_tls %q is not 1.2 or 1.3", cfg.MinTLS), svc.Close())
			}
			hs.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: minTLS}
			if cfg.ACME && cfg.GetCertificate != nil {
				get := cfg.GetCertificate
				hs.TLSConfig.GetCertificate = func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
					if c, err := get(h); err == nil {
						return c, nil
					}
					return &cert, nil // no ACME certificate yet: the self-signed one
				}
			}
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, errors.Join(err, svc.Close())
		}
		svc.servers = append(svc.servers, hs)
		go func() {
			var err error
			if l.tls {
				err = hs.ServeTLS(ln, "", "")
			} else {
				err = hs.Serve(ln)
			}
			if errors.Is(err, http.ErrServerClosed) {
				err = nil
			}
			svc.done <- err
		}()
		log.Info("provision: listening", "addr", ln.Addr().String(), "tls", l.tls)
	}
	if cfg.TFTPPort != 0 {
		addr, err := nets.Listen(cfg.Network, cfg.TFTPPort)
		if err != nil {
			return nil, errors.Join(err, svc.Close())
		}
		if svc.tftp, err = net.ListenPacket("udp", addr); err != nil {
			return nil, errors.Join(err, svc.Close())
		}
		go func() { svc.done <- NewTFTP(svc.Server, svc.tftp).Serve(ctx) }()
		log.Info("provision: TFTP listening", "addr", svc.tftp.LocalAddr().String())
	}
	context.AfterFunc(ctx, func() { _ = svc.Close() })
	return svc, nil
}

// Close stops the servers.
func (svc *Service) Close() error {
	var errs []error
	for _, hs := range svc.servers {
		errs = append(errs, hs.Close())
	}
	if svc.tftp != nil {
		if err := svc.tftp.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// options makes the Server options from the configuration.
func options(cfg *Config, nets network.Set, log *slog.Logger) (Options, error) {
	if cfg.HTTPPort == 0 && cfg.HTTPSPort == 0 {
		cfg.HTTPPort, cfg.HTTPSPort = 8088, 8443
	}
	if cfg.SIPPort == 0 {
		cfg.SIPPort = 5060
	}
	if cfg.Network == "" {
		cfg.Network = nets.First(network.RoleVoice)
	}
	opt := Options{Log: log, TFTPPort: cfg.TFTPPort}
	for _, a := range cfg.Allow {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			addr, err2 := netip.ParseAddr(a)
			if err2 != nil {
				return opt, fmt.Errorf("provision: allow %q: %w", a, err)
			}
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		opt.Allow = append(opt.Allow, p)
	}
	host := cfg.SIPHost
	var vlan, mgmtVLAN int
	if cfg.Network != "" {
		a, err := nets.Advertise(cfg.Network)
		if err != nil {
			return opt, fmt.Errorf("provision: %w", err)
		}
		if host == "" {
			host = a.String()
		}
		vlan = nets[cfg.Network].VLAN
		if m := nets.First(network.RoleManagement); m != "" {
			mgmtVLAN = nets[m].VLAN
		}
	}
	if host == "" {
		return opt, errors.New("provision: set sip_host, or a voice network in \"networks\"")
	}
	if cfg.SSH != nil {
		opt.SSH = &SSHPusher{Timeout: time.Duration(cfg.SSH.Timeout) * time.Second}
		if n := cmpOr(cfg.SSH.Network, nets.First(network.RoleManagement)); n != "" {
			a, err := nets.Addr(n)
			if err != nil {
				return opt, fmt.Errorf("provision: ssh: %w", err)
			}
			opt.SSH.Local = a
		}
	}
	opt.Addresses = Addresses{SIPHost: host, SIPPort: cfg.SIPPort, Transport: "udp",
		VoiceVLAN: vlan, MgmtVLAN: mgmtVLAN, NTP: cfg.NTP, ports: map[string]uint16{}}
	if cfg.HTTPPort != 0 {
		opt.Addresses.ports["http"] = cfg.HTTPPort
	}
	if cfg.HTTPSPort != 0 {
		opt.Addresses.ports["https"] = cfg.HTTPSPort
	}
	return opt, nil
}

// certificate loads the HTTPS certificate, or makes a self-signed one.
func certificate(cfg Config, host string) (tls.Certificate, error) {
	if cfg.Cert != "" && !cfg.ACME {
		return tls.LoadX509KeyPair(cfg.Cert, cfg.Key)
	}
	return SelfSigned([]string{host})
}
