package console

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Iface is a network interface and its addresses.
type Iface struct {
	Name  string
	MAC   string
	Up    bool
	Addrs []string // CIDR, for example "192.0.2.10/24"
}

// NetConfig is the setting of one interface.
type NetConfig struct {
	Iface   string
	DHCP    bool
	Address string // CIDR, for a static address
	Gateway string
	DNS     []string
}

// System is what the console reads and changes on the machine. Alpine
// is the implementation for the D-PBX distribution; tests use a fake.
type System interface {
	Hostname() string
	Model() string // the maker and model of the machine; "" if not known
	FQDN() string  // the canonical (fully qualified) name; "" if not known
	// AssetTag returns the asset tag that the firmware keeps; "" if
	// there is none.
	AssetTag() string
	Uptime() time.Duration
	Ifaces() []Iface
	Running() bool        // the D-PBX service runs
	Restart() error       // restart the D-PBX service
	SSH() bool            // the SSH server runs
	SetSSH(on bool) error // start or stop the SSH server, now and at boot
	Logs(n int) []string  // the last n lines of the D-PBX log
	Network(iface string) NetConfig
	SetNetwork(c NetConfig) error // write the setting and apply it
	Reboot() error
	PowerOff() error
}

// Alpine is the System of Alpine Linux with OpenRC and ifupdown.
type Alpine struct {
	Service    string // the OpenRC service of D-PBX; default "dpbx"
	LogFile    string // default "/var/log/dpbx.log"
	Interfaces string // default "/etc/network/interfaces"
	Resolv     string // default "/etc/resolv.conf"
}

// run runs a command with a time limit and returns its error with its
// output.
//
//   - name, args: the command.
func run(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// or returns s, or def if s is empty.
func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Hostname returns the name of the machine.
func (Alpine) Hostname() string {
	h, _ := os.Hostname()
	return h
}

// FQDN returns the canonical name of the machine, as "hostname -f"
// tells it: from /etc/hosts, else from DNS. A name with no domain is
// not canonical, so FQDN then returns "".
func (Alpine) FQDN() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}
	if strings.Contains(host, ".") {
		return host
	}
	if name := hostsFQDN("/etc/hosts", host); name != "" {
		return name
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if name, err := net.DefaultResolver.LookupCNAME(ctx, host); err == nil {
		if name = strings.TrimSuffix(name, "."); strings.Contains(name, ".") {
			return name
		}
	}
	return ""
}

// hostsFQDN finds a host name in a hosts file and returns the first
// name of its line that has a domain, as the C library does.
//
//   - path: the hosts file.
//   - host: the host name with no domain.
func hostsFQDN(path, host string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(b)) {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if len(f) < 2 || !slices.Contains(f[1:], host) {
			continue
		}
		for _, name := range f[1:] {
			if strings.HasPrefix(name, host+".") {
				return name
			}
		}
	}
	return ""
}

// dmi reads one value of the DMI data of the firmware. The
// placeholders that some firmware gives become "".
//
//   - name: the file in /sys/class/dmi/id, for example "sys_vendor".
func dmi(name string) string {
	b, _ := os.ReadFile("/sys/class/dmi/id/" + name)
	v := strings.TrimSpace(string(b))
	switch strings.ToLower(v) {
	case "to be filled by o.e.m.", "system manufacturer", "system product name",
		"default string", "not specified", "no asset tag", "asset-1234567890", "none", "0":
		return ""
	}
	return v
}

// Model returns the maker and the model of the machine from the DMI
// data of the firmware, for example "Dell Inc. PowerEdge R250".
func (Alpine) Model() string {
	return strings.TrimSpace(dmi("sys_vendor") + " " + dmi("product_name"))
}

// AssetTag returns the asset tag of the chassis from the DMI data of
// the firmware.
func (Alpine) AssetTag() string { return dmi("chassis_asset_tag") }

// Uptime returns the time since the boot, from /proc/uptime.
func (Alpine) Uptime() time.Duration {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f, _ := strconv.ParseFloat(strings.Fields(string(b) + " 0")[0], 64)
	return time.Duration(f) * time.Second
}

// Ifaces returns the interfaces that are not loopback.
func (Alpine) Ifaces() []Iface {
	list, _ := net.Interfaces()
	var out []Iface
	for _, i := range list {
		if i.Flags&net.FlagLoopback != 0 {
			continue
		}
		it := Iface{Name: i.Name, MAC: i.HardwareAddr.String(), Up: i.Flags&net.FlagUp != 0}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLinkLocalUnicast() {
				it.Addrs = append(it.Addrs, n.String())
			}
		}
		out = append(out, it)
	}
	return out
}

// Running reports whether the D-PBX service runs.
func (a Alpine) Running() bool { return run("rc-service", or(a.Service, "dpbx"), "status") == nil }

// Restart restarts the D-PBX service.
func (a Alpine) Restart() error { return run("rc-service", or(a.Service, "dpbx"), "restart") }

// SSH reports whether the SSH server runs.
func (Alpine) SSH() bool { return run("rc-service", "sshd", "status") == nil }

// SetSSH starts the SSH server and adds it to the boot, or stops it and
// removes it from the boot.
//
//   - on: true to start.
func (Alpine) SetSSH(on bool) error {
	if on {
		return errors.Join(run("rc-update", "add", "sshd", "default"), run("rc-service", "sshd", "start"))
	}
	return errors.Join(run("rc-update", "del", "sshd", "default"), run("rc-service", "sshd", "stop"))
}

// Logs returns the last lines of the log file.
//
//   - n: the number of lines.
func (a Alpine) Logs(n int) []string {
	f, err := os.Open(or(a.LogFile, "/var/log/dpbx.log"))
	if err != nil {
		return []string{err.Error()}
	}
	defer f.Close()
	// Read only the end of a large file.
	if st, err := f.Stat(); err == nil && st.Size() > 1<<20 {
		f.Seek(-1<<20, 2)
	}
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > 2*n {
			lines = append(lines[:0], lines[len(lines)-n:]...)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// Network reads the setting of an interface from the ifupdown file and
// the name servers.
//
//   - iface: the interface name.
func (a Alpine) Network(iface string) NetConfig {
	b, _ := os.ReadFile(or(a.Interfaces, "/etc/network/interfaces"))
	c := ReadStanza(string(b), iface)
	r, _ := os.ReadFile(or(a.Resolv, "/etc/resolv.conf"))
	c.DNS = ReadResolv(string(r))
	return c
}

// SetNetwork writes the setting of an interface, and its name servers
// for a static address, then takes the interface down and up.
//
//   - c: the setting.
func (a Alpine) SetNetwork(c NetConfig) error {
	path := or(a.Interfaces, "/etc/network/interfaces")
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := writeFile(path, SetStanza(string(b), c)); err != nil {
		return err
	}
	if !c.DHCP && len(c.DNS) > 0 {
		var s strings.Builder
		for _, d := range c.DNS {
			fmt.Fprintf(&s, "nameserver %s\n", d)
		}
		if err := writeFile(or(a.Resolv, "/etc/resolv.conf"), s.String()); err != nil {
			return err
		}
	}
	run("ifdown", c.Iface) // an interface that is down already gives an error
	return run("ifup", c.Iface)
}

// writeFile replaces a file through a temporary file, so that a crash
// leaves the old or the new file.
//
//   - path: the file.
//   - text: the new content.
func writeFile(path, text string) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Reboot restarts the machine.
func (Alpine) Reboot() error { return run("reboot") }

// PowerOff shuts the machine down.
func (Alpine) PowerOff() error { return run("poweroff") }

// ReadStanza finds the setting of an interface in an ifupdown file. An
// interface with no stanza uses DHCP.
//
//   - file: the text of /etc/network/interfaces.
//   - iface: the interface name.
func ReadStanza(file, iface string) NetConfig {
	c := NetConfig{Iface: iface, DHCP: true}
	in := false
	for _, line := range strings.Split(file, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		switch {
		case f[0] == "iface":
			in = len(f) >= 4 && f[1] == iface && f[2] == "inet"
			if in {
				c.DHCP = f[3] != "static"
			}
		case f[0] == "auto" || f[0] == "allow-hotplug" || f[0] == "source":
			in = false
		case in && len(f) >= 2 && f[0] == "address":
			c.Address = f[1]
		case in && len(f) >= 2 && f[0] == "netmask" && !strings.Contains(c.Address, "/"):
			if ip := net.ParseIP(f[1]).To4(); ip != nil {
				ones, _ := net.IPMask(ip).Size()
				c.Address += "/" + strconv.Itoa(ones)
			}
		case in && len(f) >= 2 && f[0] == "gateway":
			c.Gateway = f[1]
		}
	}
	return c
}

// SetStanza returns an ifupdown file with a new IPv4 stanza for one
// interface. It removes the old "iface NAME inet" stanza and keeps the
// rest of the file. It adds "auto NAME" when the file has none.
//
//   - file: the text of /etc/network/interfaces.
//   - c: the new setting.
func SetStanza(file string, c NetConfig) string {
	var out []string
	in, auto := false, false
	for _, line := range strings.Split(strings.TrimRight(file, "\n"), "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			in = f[0] == "iface" && len(f) >= 3 && f[1] == c.Iface && f[2] == "inet"
			if f[0] == "auto" && len(f) >= 2 && f[1] == c.Iface {
				auto = true
			}
		}
		if !in && !(line == "" && len(out) > 0 && out[len(out)-1] == "") {
			out = append(out, line)
		}
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) > 0 {
		out = append(out, "")
	}
	if !auto {
		out = append(out, "auto "+c.Iface)
	}
	if c.DHCP {
		out = append(out, "iface "+c.Iface+" inet dhcp")
	} else {
		out = append(out, "iface "+c.Iface+" inet static", "\taddress "+c.Address)
		if c.Gateway != "" {
			out = append(out, "\tgateway "+c.Gateway)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

// ReadResolv returns the name servers of a resolv.conf file.
//
//   - file: the text of the file.
func ReadResolv(file string) []string {
	var out []string
	for _, line := range strings.Split(file, "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "nameserver" {
			out = append(out, f[1])
		}
	}
	return out
}
