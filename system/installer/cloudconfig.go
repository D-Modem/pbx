package installer

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The cloud-init file of an install. It is a "#cloud-config" document
// with an "autoinstall" key, as the installer of Ubuntu Server uses. The
// keys of "autoinstall" are a subset of the Ubuntu keys, plus "restore"
// and some keys of "storage". "network" uses the version 2 form of
// cloud-init (and netplan). "user-data" goes to cloud-init on the first
// boot of the new system. docs/install-details.md has all the keys.

// autoinstall is the "autoinstall" key.
type autoinstall struct {
	Version     int            `yaml:"version"`
	Interactive []string       `yaml:"interactive-sections,omitempty"`
	Mode        string         `yaml:"mode,omitempty"`
	Keyboard    *keyboard      `yaml:"keyboard,omitempty"`
	Proxy       string         `yaml:"proxy,omitempty"`
	APK         *apkMirror     `yaml:"apk,omitempty"`
	Early       []string       `yaml:"early-commands,omitempty"`
	OnError     []string       `yaml:"error-commands,omitempty"`
	Network     *netV2         `yaml:"network,omitempty"`
	Timezone    string         `yaml:"timezone,omitempty"`
	Storage     *storage       `yaml:"storage,omitempty"`
	Identity    *identity      `yaml:"identity,omitempty"`
	SSH         *sshKeys       `yaml:"ssh,omitempty"`
	Restore     *restore       `yaml:"restore,omitempty"`
	Channel     string         `yaml:"channel,omitempty"`
	Repos       []string       `yaml:"repositories,omitempty"`
	Packages    []string       `yaml:"packages,omitempty"`
	Late        []string       `yaml:"late-commands,omitempty"`
	UserData    map[string]any `yaml:"user-data,omitempty"`
	Shutdown    string         `yaml:"shutdown,omitempty"`
}

// keyboard is the keyboard layout, as in the Ubuntu key.
type keyboard struct {
	Layout  string `yaml:"layout"`
	Variant string `yaml:"variant,omitempty"`
}

// apkMirror is the D-PBX form of the Ubuntu "apt" key: the Alpine
// mirror.
type apkMirror struct {
	Mirror string `yaml:"mirror"`
}

// netV2 is the version 2 network setting of cloud-init, with ethernets
// only.
type netV2 struct {
	Version   int                 `yaml:"version"`
	Ethernets map[string]ethernet `yaml:"ethernets"`
}

// ethernet is one interface of netV2.
type ethernet struct {
	DHCP4       bool        `yaml:"dhcp4"`
	Addresses   []string    `yaml:"addresses,omitempty"`
	Gateway4    string      `yaml:"gateway4,omitempty"` // the old form of a default route
	Routes      []route     `yaml:"routes,omitempty"`
	Nameservers *nameserver `yaml:"nameservers,omitempty"`
}

// route is one route of an ethernet.
type route struct {
	To  string `yaml:"to"`
	Via string `yaml:"via"`
}

// nameserver is the DNS setting of an ethernet.
type nameserver struct {
	Addresses []string `yaml:"addresses"`
}

// storage is the disk and its partitions.
type storage struct {
	Layout     layout     `yaml:"layout"`
	Boot       string     `yaml:"boot,omitempty"`
	Partitions []partYAML `yaml:"partitions,omitempty"`
}

// layout selects the disk and the layout: "direct" (partitions) or
// "lvm" (logical volumes). Password encrypts the volume group with LUKS.
type layout struct {
	Name     string `yaml:"name"`
	Password string `yaml:"password,omitempty"`
	Match    *match `yaml:"match,omitempty"`
}

// match selects one disk by its path, model or serial, or by size.
type match struct {
	Path   string `yaml:"path,omitempty"`
	Model  string `yaml:"model,omitempty"`
	Serial string `yaml:"serial,omitempty"`
	Size   string `yaml:"size,omitempty"` // "largest" or "smallest"
}

// partYAML is one partition.
type partYAML struct {
	Mount string `yaml:"mount"`
	FS    string `yaml:"fs"`
	Size  string `yaml:"size"` // for example "512M", "20G"; -1 for the remaining space
}

// identity is the host name and the root password.
type identity struct {
	Hostname string `yaml:"hostname"`
	Password string `yaml:"password"` // a crypt hash
}

// sshKeys is the setting of the SSH server.
type sshKeys struct {
	Install bool     `yaml:"install-server"`
	AllowPW bool     `yaml:"allow-pw"`
	Keys    []string `yaml:"authorized-keys,omitempty"`
}

// restore is the backup to restore.
type restore struct {
	Source string `yaml:"source"`
}

// cloudConfig is the document.
type cloudConfig struct {
	Autoinstall *autoinstall `yaml:"autoinstall"`
}

// ParseSize reads a size in MiB: a number with K, M, G or T (powers of
// 1024; M if none), or -1 for the remaining space (0).
//
//   - s: the size.
func ParseSize(s string) (int64, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "-1" || s == "" {
		return 0, nil
	}
	// "20G", "20GB" and "20GiB" are the same size.
	s = strings.TrimSuffix(strings.TrimSuffix(s, "B"), "I")
	m := 1.0
	if s != "" {
		if f, ok := map[byte]float64{'K': 1.0 / 1024, 'M': 1, 'G': 1024, 'T': 1024 * 1024}[s[len(s)-1]]; ok {
			m, s = f, s[:len(s)-1]
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%q is not a size", s)
	}
	return int64(v * m), nil
}

// FormatSize writes a size in MiB as G or M; 0 is "rest".
//
//   - mib: the size.
func FormatSize(mib int64) string {
	switch {
	case mib == 0:
		return "rest"
	case mib%1024 == 0:
		return strconv.FormatInt(mib/1024, 10) + "G"
	}
	return strconv.FormatInt(mib, 10) + "M"
}

// ParseCloudConfig reads a cloud-init file into a plan. The keys that
// the file does not have keep the values of base. It returns the
// disk match too, which the caller resolves with the disks of the
// machine.
//
//   - b: the file.
//   - base: the defaults; ParseCloudConfig changes a copy.
func ParseCloudConfig(b []byte, base *Plan) (*Plan, DiskMatch, error) {
	var doc cloudConfig
	var dm DiskMatch
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, dm, fmt.Errorf("cloud-config: %w", err)
	}
	ai := doc.Autoinstall
	if ai == nil {
		return nil, dm, errors.New("cloud-config: no autoinstall key")
	}
	if ai.Version != 1 {
		return nil, dm, fmt.Errorf("cloud-config: autoinstall version %d is not 1", ai.Version)
	}
	p := *base
	p.Parts = slices.Clone(base.Parts)
	p.Interactive = ai.Interactive
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	set(&p.Mode, ai.Mode)
	set(&p.Timezone, ai.Timezone)
	set(&p.Channel, ai.Channel)
	set(&p.Shutdown, ai.Shutdown)
	set(&p.Proxy, ai.Proxy)
	p.Repos, p.Packages, p.Late, p.UserData = ai.Repos, ai.Packages, ai.Late, ai.UserData
	p.Early, p.OnError = ai.Early, ai.OnError
	if ai.Keyboard != nil {
		p.Keyboard = Keyboard{Layout: ai.Keyboard.Layout, Variant: ai.Keyboard.Variant}
	}
	if ai.APK != nil {
		p.Mirror = ai.APK.Mirror
	}
	if ai.Network != nil {
		n, err := ai.Network.netConfig()
		if err != nil {
			return nil, dm, err
		}
		p.Network = n
	}
	if s := ai.Storage; s != nil {
		switch s.Layout.Name {
		case "", "direct":
		case "lvm":
			p.LVM, p.Passphrase = true, s.Layout.Password
		default:
			return nil, dm, fmt.Errorf("cloud-config: storage layout %q is not direct or lvm", s.Layout.Name)
		}
		if m := s.Layout.Match; m != nil {
			dm = DiskMatch{Path: m.Path, Model: m.Model, Serial: m.Serial, Size: m.Size}
		}
		if s.Boot != "" {
			p.Boot = s.Boot
		}
		p.Parts = DefaultParts(p.Boot, p.LVM)
		if len(s.Partitions) > 0 {
			p.Parts = nil
			for _, pt := range s.Partitions {
				size, err := ParseSize(pt.Size)
				if err != nil {
					return nil, dm, fmt.Errorf("cloud-config: %s: %w", pt.Mount, err)
				}
				p.Parts = append(p.Parts, Part{Mount: pt.Mount, FS: pt.FS, Size: size})
			}
			p.SortParts()
		}
	}
	if id := ai.Identity; id != nil {
		set(&p.Hostname, id.Hostname)
		if id.Password != "" && !IsHash(id.Password) {
			return nil, dm, errors.New("cloud-config: identity.password must be a SHA-512 crypt hash ($6$...)")
		}
		set(&p.RootHash, id.Password)
	}
	if s := ai.SSH; s != nil {
		p.SSH = SSH{Server: s.Install, AllowPassword: s.AllowPW, Keys: s.Keys}
	}
	if ai.Restore != nil && ai.Restore.Source != "" {
		p.Restore = ai.Restore.Source
		if ai.Mode == "" {
			p.Mode = ModeRestore
		}
	}
	return &p, dm, nil
}

// netConfig returns the setting of the one interface of a netV2.
func (n *netV2) netConfig() (NetConfig, error) {
	var c NetConfig
	if len(n.Ethernets) == 0 {
		return c, nil
	}
	if len(n.Ethernets) > 1 {
		return c, errors.New("cloud-config: the network can have one interface only")
	}
	for name, e := range n.Ethernets {
		c = NetConfig{Iface: name, DHCP: e.DHCP4}
		if e.DHCP4 {
			break
		}
		if len(e.Addresses) != 1 {
			return c, fmt.Errorf("cloud-config: %s needs dhcp4 or one IPv4 address", name)
		}
		pfx, err := netip.ParsePrefix(e.Addresses[0])
		if err != nil || !pfx.Addr().Is4() {
			return c, fmt.Errorf("cloud-config: %q is not an IPv4 address with a prefix", e.Addresses[0])
		}
		c.Address, c.Gateway = pfx.String(), e.Gateway4
		for _, r := range e.Routes {
			if r.To == "default" || r.To == "0.0.0.0/0" {
				c.Gateway = r.Via
			}
		}
		if e.Nameservers != nil {
			c.DNS = e.Nameservers.Addresses
		}
	}
	return c, nil
}

// CloudConfig writes a plan as a cloud-init file that ParseCloudConfig
// reads. The file has the hash of the root password, not the password.
//
//   - p: the plan.
func (p *Plan) CloudConfig() ([]byte, error) {
	ai := autoinstall{
		Version: 1, Mode: p.Mode, Timezone: p.Timezone, Channel: p.Channel,
		Repos: p.Repos, Packages: p.Packages, Late: p.Late, UserData: p.UserData, Shutdown: p.Shutdown,
		Proxy: p.Proxy, Early: p.Early, OnError: p.OnError,
		Identity: &identity{Hostname: p.Hostname, Password: p.RootHash},
		SSH:      &sshKeys{Install: p.SSH.Server, AllowPW: p.SSH.AllowPassword, Keys: p.SSH.Keys},
		Storage:  &storage{Layout: layout{Name: "direct", Match: &match{Path: p.Disk}}, Boot: p.Boot},
	}
	if p.LVM {
		// The copy of the plan never has the passphrase.
		ai.Storage.Layout.Name = "lvm"
	}
	if p.Keyboard.Layout != "" {
		ai.Keyboard = &keyboard{Layout: p.Keyboard.Layout, Variant: p.Keyboard.Variant}
	}
	if p.Mirror != "" {
		ai.APK = &apkMirror{Mirror: p.Mirror}
	}
	for _, pt := range p.Parts {
		size := FormatSize(pt.Size)
		if pt.Size == 0 {
			size = "-1"
		}
		ai.Storage.Partitions = append(ai.Storage.Partitions, partYAML{Mount: pt.Mount, FS: pt.FS, Size: size})
	}
	if n := p.Network; n.Iface != "" {
		e := ethernet{DHCP4: n.DHCP}
		if !n.DHCP {
			e.Addresses = []string{n.Address}
			if n.Gateway != "" {
				e.Routes = []route{{To: "default", Via: n.Gateway}}
			}
			if len(n.DNS) > 0 {
				e.Nameservers = &nameserver{Addresses: n.DNS}
			}
		}
		ai.Network = &netV2{Version: 2, Ethernets: map[string]ethernet{n.Iface: e}}
	}
	if p.Restore != "" {
		ai.Restore = &restore{Source: p.Restore}
	}
	b, err := yaml.Marshal(cloudConfig{Autoinstall: &ai})
	if err != nil {
		return nil, err
	}
	return append([]byte("#cloud-config\n"), b...), nil
}

// userData writes the user-data of the new system as a cloud-init file.
//
//   - ud: the "user-data" key of the plan.
func userData(ud map[string]any) (string, error) {
	b, err := yaml.Marshal(ud)
	if err != nil {
		return "", err
	}
	return "#cloud-config\n" + string(b), nil
}
