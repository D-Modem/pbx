package installer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/D-Modem/pbx/console"
)

// newPage returns the page of a step.
//
//   - name: the name of the step, from stepNames.
func newPage(w *Wizard, name string) view {
	switch name {
	case "keyboard":
		return keyboardPage(w)
	case "source":
		return sourcePage(w)
	case "network":
		return networkPage(w)
	case "proxy":
		return proxyPage(w)
	case "apk":
		return mirrorPage(w)
	case "timezone":
		return timezonePage(w)
	case "restore":
		return restorePage(w)
	case "storage":
		return storagePage(w)
	case "storage-layout":
		return layoutPage(w)
	case "identity":
		return identityPage(w)
	case "ssh":
		return sshPage(w)
	case "packages":
		return packagesPage(w)
	}
	panic("installer: no page " + name)
}

// keyboardPage is the keyboard configuration: a layout and a variant.
func keyboardPage(w *Wizard) *page {
	maps := w.Env.Keymaps()
	layouts := make([]string, 0, len(maps))
	for l := range maps {
		layouts = append(layouts, l)
	}
	sort.Strings(layouts)
	variant := &choice{label: "Variant:"}
	setVariants := func(layout, want string) {
		variant.options = slices.Clone(maps[layout])
		if len(variant.options) == 0 {
			variant.options = []string{layout}
		}
		variant.sel = max(slices.Index(variant.options, want), 0)
	}
	lay := &list{label: "Layout:", items: layouts, search: true, rows: 8}
	lay.moved = func(i int) { setVariants(layouts[i], "") }
	cur := w.Plan.Keyboard
	if cur.Layout == "" {
		cur = Keyboard{Layout: "us", Variant: "us"}
	}
	lay.selectItem(slices.Index(layouts, cur.Layout))
	if i := lay.selected(); i >= 0 {
		setVariants(layouts[i], cur.Variant)
	}
	return &page{
		name: "keyboard", title: "Keyboard configuration", noBack: true,
		intro:   []string{"Please select the layout of the keyboard directly attached to the system, if any."},
		widgets: []widget{lay, variant},
		done: func(w *Wizard) error {
			i := lay.selected()
			if i < 0 {
				return errors.New("select a layout")
			}
			k := Keyboard{Layout: layouts[i], Variant: variant.options[variant.sel]}
			if err := w.Env.ApplyKeymap(k); err != nil {
				return err
			}
			w.Plan.Keyboard = k
			return nil
		},
	}
}

// sourcePage is the type of the install: a new system, or a new system
// with a D-PBX backup.
func sourcePage(w *Wizard) *page {
	types := &list{label: "Choose the type of installation:", rows: 2, items: []string{
		"D-PBX: a new system with an empty phone system",
		"D-PBX, restored from a backup: a new system with the configuration, database and spool files of a D-PBX backup",
	}}
	if w.Plan.Mode == ModeRestore {
		types.sel = 1
	}
	return &page{
		name: "source", title: "Choose the type of installation",
		intro:   []string{"Both types install Alpine Linux and D-PBX " + w.Live.Version + " on a disk. A restore needs a backup file of \"dpbx -backup\", on a USB drive or at an http(s) URL."},
		widgets: []widget{types},
		done: func(w *Wizard) error {
			w.Plan.Mode = []string{ModeInstall, ModeRestore}[types.sel]
			name := w.steps[w.cur]
			w.flow()
			w.cur = slices.Index(w.steps, name)
			return nil
		},
	}
}

// ifaceLine writes an interface for the list of the network page.
//
//   - i: the interface.
func ifaceLine(i console.Iface) string {
	state := "down"
	if i.Up {
		state = "up"
	}
	addrs := strings.Join(i.Addrs, " ")
	if addrs == "" {
		addrs = "no address"
	}
	return fmt.Sprintf("%-10s %-5s %-18s %s", i.Name, state, i.MAC, addrs)
}

// networkPage is the network configuration of one interface: DHCP, a
// static IPv4 address, or no network. Done applies it to the CD too, so
// that SSH and the mirror work during the install.
func networkPage(w *Wizard) *page {
	ifaces := w.Env.Ifaces()
	items := make([]string, len(ifaces))
	for i, it := range ifaces {
		items[i] = ifaceLine(it)
	}
	mode := &choice{label: "IPv4 method:", options: []string{"Automatic (DHCP)", "Manual", "Disabled"}}
	static := func() bool { return mode.sel != 1 }
	addr := &textField{label: "Subnet and address (CIDR):", hide: static}
	gw := &textField{label: "Gateway:", hide: static}
	dns := &textField{label: "Name servers:", hide: static}
	host := &textField{label: "Server name (host name):", text: w.Plan.Hostname, max: 63}
	load := func(i int) {
		c := w.Plan.Network
		if c.Iface != ifaces[i].Name {
			c = NetConfig{Iface: ifaces[i].Name, DHCP: true}
		}
		mode.sel = map[bool]int{true: 0, false: 1}[c.DHCP]
		addr.text, gw.text, dns.text = c.Address, c.Gateway, strings.Join(c.DNS, ", ")
	}
	lst := &list{label: "Interface:", items: items, rows: min(max(len(items), 1), 4), moved: load}
	if len(ifaces) > 0 {
		lst.selectItem(max(slices.IndexFunc(ifaces, func(i console.Iface) bool { return i.Name == w.Plan.Network.Iface }), 0))
		load(lst.selected())
		if w.netOff {
			mode.sel = 2 // the user chose "Disabled" before
		}
	}
	p := &page{
		name: "network", title: "Network configuration",
		intro: []string{"Configure at least one interface this server can use to talk to other machines, and which preferably provides sufficient access for updates."},
		help:  []string{"F4", "Refresh"},
	}
	if len(ifaces) == 0 {
		p.widgets = []widget{staticNote(stErr, "No network interface found. Continue without network."), host}
	} else {
		p.widgets = []widget{lst, mode, addr, gw, dns, host}
	}
	p.keys = map[console.Key]func(*Wizard){console.KeyF4: func(w *Wizard) { w.page = networkPage(w) }}
	p.done = func(w *Wizard) error {
		h := strings.TrimSpace(host.text)
		if !hostRe.MatchString(h) {
			return fmt.Errorf("%q is not a host name: use letters, digits and \"-\"", h)
		}
		w.Plan.Hostname = h
		i := lst.selected()
		w.netOff = mode.sel == 2
		if len(ifaces) == 0 || mode.sel == 2 || i < 0 {
			w.Plan.Network = NetConfig{}
			return nil
		}
		c, err := parseNet(ifaces[i].Name, mode.sel == 0, addr.text, gw.text, dns.text)
		if err != nil {
			return err
		}
		if c.Iface == w.Plan.Network.Iface && c.DHCP == w.Plan.Network.DHCP && c.Address == w.Plan.Network.Address &&
			c.Gateway == w.Plan.Network.Gateway && slices.Equal(c.DNS, w.Plan.Network.DNS) && len(ifaces[i].Addrs) > 0 {
			return nil // no change: the CD has the setting
		}
		// Apply it now; Done goes on when the CD has the setting.
		w.async("Applying the network setting of "+c.Iface+"...", func() error { return w.Env.ApplyNetwork(c) },
			func() { w.Plan.Network = c; w.next() })
		return errStay
	}
	return p
}

// errStay tells page.key that done started an action that goes to the
// next step itself.
var errStay = errors.New("")

// parseNet checks the fields of a static setting and returns it.
//
//   - iface: the interface.
//   - dhcp: the setting is DHCP.
//   - addr, gw, dns: the texts of the fields.
func parseNet(iface string, dhcp bool, addr, gw, dns string) (NetConfig, error) {
	c := NetConfig{Iface: iface, DHCP: dhcp}
	if dhcp {
		return c, nil
	}
	p, err := netip.ParsePrefix(strings.TrimSpace(addr))
	if err != nil || !p.Addr().Is4() {
		return c, errors.New("the address must be IPv4 with a prefix, for example 192.0.2.10/24")
	}
	c.Address = p.String()
	if g := strings.TrimSpace(gw); g != "" {
		ip, err := netip.ParseAddr(g)
		if err != nil || !p.Masked().Contains(ip) {
			return c, fmt.Errorf("the gateway must be an address in %s", p.Masked())
		}
		c.Gateway = g
	}
	for _, d := range strings.FieldsFunc(dns, func(r rune) bool { return r == ',' || r == ' ' }) {
		if net.ParseIP(d) == nil {
			return c, fmt.Errorf("%q is not an address", d)
		}
		c.DNS = append(c.DNS, d)
	}
	return c, nil
}

// proxyPage is the proxy configuration of apk.
func proxyPage(w *Wizard) *page {
	px := &textField{label: "Proxy address:", text: w.Plan.Proxy}
	return &page{
		name: "proxy", title: "Proxy configuration",
		intro: []string{"If this system requires a proxy to connect to the internet, enter its details here.",
			"The proxy information should be given in the standard form of \"http://[[user][:pass]@]host[:port]/\"."},
		widgets: []widget{px},
		done: func(w *Wizard) error {
			v := strings.TrimSpace(px.text)
			if v != "" {
				u, err := url.Parse(v)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					return errors.New("the proxy must be an http:// or https:// address")
				}
			}
			w.Plan.Proxy = v
			// The mirror test and the import of SSH keys use the proxy.
			for _, k := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY"} {
				os.Setenv(k, v)
			}
			return nil
		},
	}
}

// mirrorPage is the Alpine mirror of the new system. Done tests the
// mirror; a second Done uses it also when the test failed.
func mirrorPage(w *Wizard) *page {
	m := &textField{label: "Mirror address:", text: cmp.Or(w.Plan.Mirror, DefaultMirror)}
	failed := ""
	return &page{
		name: "apk", title: "Alpine archive mirror configuration",
		intro:   []string{"If you use an alternative mirror for Alpine Linux, enter its details here. The new system takes its updates from the " + w.Live.Channel + " channel of this mirror."},
		widgets: []widget{m},
		done: func(w *Wizard) error {
			v := strings.TrimRight(strings.TrimSpace(m.text), "/")
			if v == failed {
				w.Plan.Mirror = v
				return nil
			}
			w.async("Testing the mirror...", func() error {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				if err := w.Env.TestMirror(ctx, v); err != nil {
					failed = v
					return fmt.Errorf("the mirror test failed: %v. Press Done again to use it anyway", err)
				}
				return nil
			}, func() { w.Plan.Mirror = v; w.next() })
			return errStay
		},
	}
}

// timezonePage is the time zone, with the time now in the selected zone.
func timezonePage(w *Wizard) *page {
	zones := w.Env.Zones()
	lst := &list{label: "Time zone:", items: zones, search: true}
	lst.selectItem(max(slices.Index(zones, w.Plan.Timezone), 0))
	now := &note{style: stDim, lines: func(w *Wizard) []string {
		if i := lst.selected(); i >= 0 {
			return []string{"The time in " + zones[i] + " is " + w.Env.ZoneTime(zones[i]) + "."}
		}
		return []string{""}
	}}
	return &page{
		name: "timezone", title: "Time zone",
		intro:   []string{"Select the time zone of this system. Type a part of a name to find it, for example \"berlin\". The clock of the system stays in UTC; chrony sets it from the network."},
		widgets: []widget{lst, now},
		done: func(w *Wizard) error {
			i := lst.selected()
			if i < 0 {
				return errors.New("select a time zone")
			}
			w.Plan.Timezone = zones[i]
			return nil
		},
	}
}

// restorePage gets the backup of a restore: one that the wizard found
// on a drive, or a path or URL. Done copies the backup to RAM, because
// the backup can be on the disk that the install erases.
func restorePage(w *Wizard) *page {
	var found []Backup
	lst := &list{label: "Backups found on the drives (F4 finds them again):", rows: 5}
	src := &textField{label: "Or a path or URL:"}
	if w.Plan.Restore != "" && !strings.HasPrefix(w.Plan.Restore, "/dev/") {
		src.text = w.Plan.Restore
	}
	p := &page{
		name: "restore", title: "Restore a D-PBX backup",
		intro: []string{"Select the backup to restore. The restore puts the D-PBX configuration, the database rows and the spool files of the backup on the new system, after the install."},
		help:  []string{"F4", "Find backups"},
	}
	p.widgets = []widget{lst, src, &note{style: stDim, lines: func(w *Wizard) []string {
		if w.staged == "" {
			return nil
		}
		return []string{"Copied: " + w.Plan.Restore}
	}}}
	find := func(w *Wizard) {
		var res []Backup
		w.async("Looking for backups on the drives...", func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			res = w.Env.FindBackups(ctx)
			return nil
		}, func() {
			found = res
			lst.items = nil
			for _, b := range found {
				lst.items = append(lst.items, b.String())
			}
		})
	}
	p.keys = map[console.Key]func(*Wizard){console.KeyF4: find}
	p.done = func(w *Wizard) error {
		from := strings.TrimSpace(src.text)
		if from == "" {
			i := lst.selected()
			if i < 0 || i >= len(found) {
				return errors.New("select a backup, or type a path or URL")
			}
			from = found[i].Source
		}
		var b Backup
		w.async("Copying the backup...", func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			var err error
			b, err = w.Env.StageBackup(ctx, from)
			return err
		}, func() {
			w.Plan.Restore, w.staged = from, b.Local
			w.overlay = &message{title: "Backup", lines: []string{
				"Created: " + b.Manifest.Created.Local().Format("2006-01-02 15:04 MST"),
				fmt.Sprintf("Database: %s, %d rows", cmp.Or(b.Manifest.Store, "none"), b.Manifest.Rows),
				fmt.Sprintf("Files: %d", b.Manifest.Files),
				fmt.Sprintf("Configuration file: %v", b.Manifest.Config),
			}}
			w.next()
		})
		return errStay
	}
	// The first search runs when the page opens.
	if w.Env != nil {
		defer find(w)
	}
	return p
}

// storagePage is the guided storage configuration: the disk, LVM and
// LUKS.
func storagePage(w *Wizard) *page {
	disks := w.Env.Disks()
	items := make([]string, len(disks))
	for i, d := range disks {
		items[i] = d.String()
	}
	lst := &list{label: "Use an entire disk:", items: items, rows: min(max(len(items), 1), 6)}
	lst.selectItem(max(slices.IndexFunc(disks, func(d Disk) bool { return d.Path == w.Plan.Disk }), 0))
	lvm := toggle("Set up this disk as an LVM group", w.Plan.LVM)
	enc := toggle("Encrypt the LVM group with LUKS", w.Plan.Passphrase != "")
	enc.hide = func() bool { return !lvm.on() }
	noPass := func() bool { return !lvm.on() || !enc.on() }
	pass := &textField{label: "Passphrase:", secret: true, text: w.Plan.Passphrase, hide: noPass}
	again := &textField{label: "Confirm passphrase:", secret: true, text: w.Plan.Passphrase, hide: noPass}
	p := &page{
		name: "storage", title: "Guided storage configuration",
		intro:   []string{"Configure a guided storage layout. The next screen shows the partitions, and lets you change their sizes and file systems."},
		widgets: []widget{lst, lvm, enc, pass, again},
	}
	if len(disks) == 0 {
		p.widgets = []widget{staticNote(stErr, "No disk found. Connect a disk, then press F4."), lvm}
		p.keys = map[console.Key]func(*Wizard){console.KeyF4: func(w *Wizard) { w.page = storagePage(w) }}
	}
	p.done = func(w *Wizard) error {
		i := lst.selected()
		if len(disks) == 0 || i < 0 {
			return errors.New("there is no disk")
		}
		phrase := ""
		if lvm.on() && enc.on() {
			if len(pass.text) < 8 {
				return errors.New("the passphrase must have 8 characters or more")
			}
			if pass.text != again.text {
				return errors.New("the passphrases are not the same")
			}
			phrase = pass.text
		}
		if w.Plan.LVM != lvm.on() || len(w.Plan.Parts) == 0 {
			w.Plan.Parts = DefaultParts(w.Plan.Boot, lvm.on())
		}
		w.disk = disks[i]
		w.Plan.Disk, w.Plan.LVM, w.Plan.Passphrase = disks[i].Path, lvm.on(), phrase
		return nil
	}
	return p
}

// partTable is the table of the partitions on the storage layout page.
// The keys change the selected partition: Space or Left/Right its file
// system, digits and G or M its size, "a" adds a partition and "d"
// removes one.
type partTable struct {
	sel  int
	edit string // the size that the user types; empty: not editing
}

func (t *partTable) height(w *Wizard) int { return len(w.Plan.Parts) + 2 }
func (t *partTable) focusable() bool      { return true }

func (t *partTable) draw(w *Wizard, c *console.Canvas, x, y, width int, focus bool) {
	c.Text(x, y, fmt.Sprintf("%-4s %-18s %-8s %-10s %s", "", "MOUNT POINT", "SIZE", "TYPE", "DEVICE"), stBodyB)
	devs, _ := w.Plan.Devices()
	free := w.Plan.Free(w.disk.Size)
	t.sel = min(t.sel, len(w.Plan.Parts)-1)
	for i, pt := range w.Plan.Parts {
		size := FormatSize(pt.Size)
		if pt.Size == 0 {
			size = FormatSize(max(free, 0)) + "*"
		}
		if i == t.sel && t.edit != "" {
			size = t.edit + "_"
		}
		st := stBody
		mark := "    "
		if i == t.sel && focus {
			st, mark = stSel, "  > "
			c.Fill(x, y+1+i, width, 1, st)
		}
		c.Text(x, y+1+i, fmt.Sprintf("%s%-18s %-8s %-10s %s", mark, pt.Mount, size, pt.FS, devs[i]), st)
	}
	info := fmt.Sprintf("Disk %s: %s. * is the remaining space.", w.Plan.Disk, FormatSize(w.disk.Size))
	if w.Plan.LVM {
		info += " Volume group: " + VG + "."
	}
	c.Text(x, y+len(w.Plan.Parts)+1, info, stDim)
}

func (t *partTable) key(w *Wizard, e console.Event) bool {
	pts := w.Plan.Parts
	pt := &pts[t.sel]
	fixed := pt.Mount == "/boot/efi" || pt.Mount == "swap"
	commit := func() {
		if t.edit != "" {
			if v, err := ParseSize(t.edit); err == nil {
				pt.Size = v
			}
			t.edit = ""
		}
	}
	switch {
	case e.Key == console.KeyUp && t.sel > 0:
		commit()
		t.sel--
	case e.Key == console.KeyDown && t.sel < len(pts)-1:
		commit()
		t.sel++
	case !fixed && (e.Key == console.KeyLeft || e.Key == console.KeyRight || (e.Key == console.KeyRune && e.Rune == ' ')):
		step := 1
		if e.Key == console.KeyLeft {
			step = len(FileSystems) - 1
		}
		pt.FS = FileSystems[(slices.Index(FileSystems, pt.FS)+step)%len(FileSystems)]
	case e.Key == console.KeyRune && (e.Rune >= '0' && e.Rune <= '9' || strings.ContainsRune("GgMm.", e.Rune)):
		t.edit += strings.ToUpper(string(e.Rune))
	case e.Key == console.KeyRune && (e.Rune == 'r' || e.Rune == 'R'):
		// The remaining space goes to this partition.
		for i := range pts {
			if pts[i].Size == 0 {
				pts[i].Size = 1024
			}
		}
		pt.Size, t.edit = 0, ""
	case e.Key == console.KeyBackspace && t.edit != "":
		t.edit = t.edit[:len(t.edit)-1]
	case e.Key == console.KeyRune && (e.Rune == 'a' || e.Rune == 'A'):
		commit()
		for _, m := range MountChoices {
			if !slices.ContainsFunc(pts, func(p Part) bool { return p.Mount == m }) {
				w.Plan.Parts = append(w.Plan.Parts, Part{Mount: m, FS: "ext4", Size: 4096})
				w.Plan.SortParts()
				break
			}
		}
	case e.Key == console.KeyRune && (e.Rune == 'd' || e.Rune == 'D'):
		if pt.Mount != "/" && pt.Mount != "/boot/efi" && !(pt.Mount == "/boot" && w.Plan.LVM && w.Plan.Boot == BootBIOS) {
			w.Plan.Parts = slices.Delete(pts, t.sel, t.sel+1)
			t.sel = max(t.sel-1, 0)
		}
	default:
		commit()
		return false
	}
	return true
}

// layoutPage is the storage configuration: the partitions or logical
// volumes, their sizes and their file systems.
func layoutPage(w *Wizard) *page {
	t := &partTable{}
	title := "Storage configuration"
	return &page{
		name: "storage-layout", title: title, doneLabel: "Done",
		intro:   []string{"FILE SYSTEM SUMMARY. Select a partition with Up and Down. Space changes its file system, digits and G or M type its size, R gives it the remaining space, A adds a partition and D removes one."},
		help:    []string{"Space", "Type", "R", "Rest", "A", "Add", "D", "Remove"},
		widgets: []widget{t},
		done: func(w *Wizard) error {
			if t.edit != "" {
				t.key(w, console.Event{Key: console.KeyNone})
			}
			w.Plan.SortParts()
			if err := w.Plan.CheckParts(); err != nil {
				return err
			}
			return w.Plan.Fits(w.disk.Size)
		},
	}
}

// identityPage is the profile: the server name and the root password.
func identityPage(w *Wizard) *page {
	host := &textField{label: "Your server's name:", text: w.Plan.Hostname, max: 63}
	pw := &textField{label: "Choose a root password:", secret: true}
	again := &textField{label: "Confirm the root password:", secret: true}
	return &page{
		name: "identity", title: "Profile configuration",
		intro:   []string{"Enter the name of this server and the password of root. You use them to log in on the console and with SSH. The install continues in the background."},
		widgets: []widget{host, pw, again},
		done: func(w *Wizard) error {
			h := strings.TrimSpace(host.text)
			switch {
			case !hostRe.MatchString(h):
				return fmt.Errorf("%q is not a host name: use letters, digits and \"-\"", h)
			case pw.text == "" && w.Plan.RootHash != "":
				// A password from the cloud-init file stays.
			case len(pw.text) < 8:
				return errors.New("the password must have 8 characters or more")
			case pw.text != again.text:
				return errors.New("the passwords are not the same")
			default:
				hash, err := HashPassword(pw.text)
				if err != nil {
					return err
				}
				w.Plan.RootHash = hash
			}
			w.Plan.Hostname = h
			return nil
		},
	}
}

// sshPage is the SSH setup: the server, password log-in, and the import
// of keys from GitHub or Launchpad.
func sshPage(w *Wizard) *page {
	srv := toggle("Install OpenSSH server", w.Plan.SSH.Server)
	pwAuth := toggle("Allow password authentication over SSH", w.Plan.SSH.AllowPassword)
	imp := &choice{label: "Import SSH identity:", options: []string{"No", "from GitHub", "from Launchpad"}}
	user := &textField{label: "GitHub or Launchpad username:", hide: func() bool { return imp.sel == 0 }}
	keys := &note{style: stDim, lines: func(w *Wizard) []string {
		if n := len(w.Plan.SSH.Keys); n > 0 {
			return []string{fmt.Sprintf("Root has %d authorized keys.", n)}
		}
		return nil
	}}
	return &page{
		name: "ssh", title: "SSH configuration",
		intro:   []string{"You can choose to install the OpenSSH server package to enable secure remote access to your server."},
		widgets: []widget{srv, pwAuth, imp, user, keys},
		done: func(w *Wizard) error {
			w.Plan.SSH.Server, w.Plan.SSH.AllowPassword = srv.on(), pwAuth.on()
			if imp.sel == 0 {
				return nil
			}
			name := strings.TrimSpace(user.text)
			if name == "" {
				return errors.New("type the username")
			}
			site := []string{"", "github", "launchpad"}[imp.sel]
			var got []string
			w.async("Importing the SSH keys of "+name+"...", func() error {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				var err error
				got, err = w.Env.ImportKeys(ctx, site, name)
				return err
			}, func() {
				for _, k := range got {
					if !slices.Contains(w.Plan.SSH.Keys, k) {
						w.Plan.SSH.Keys = append(w.Plan.SSH.Keys, k)
					}
				}
				w.overlay = &message{title: "Confirm SSH keys", lines: append([]string{
					fmt.Sprintf("%d keys of %s were added for root:", len(got), name), ""}, keyLines(got)...)}
				w.next()
			})
			return errStay
		},
	}
}

// keyLines returns the type and comment of each key, for the message of
// the import.
//
//   - keys: the authorized keys.
func keyLines(keys []string) []string {
	var out []string
	for _, k := range keys {
		f := strings.Fields(k)
		switch {
		case len(f) >= 3:
			out = append(out, f[0]+" "+f[len(f)-1])
		case len(f) == 2:
			out = append(out, f[0]+" "+f[1][max(len(f[1])-16, 0):])
		}
	}
	return out
}

// packagesPage is the list of optional packages of the CD, as the
// featured snaps of the Ubuntu installer: prompt sets, speech models and
// other large packages.
func packagesPage(w *Wizard) *page {
	opts := w.Env.Optional()
	lst := &list{label: "Optional packages:", marks: make([]bool, len(opts))}
	for i, o := range opts {
		lst.items = append(lst.items, fmt.Sprintf("%-28s %s", o.Name, o.Description))
		lst.marks[i] = slices.Contains(w.Plan.Packages, o.Name)
	}
	return &page{
		name: "packages", title: "Optional packages",
		intro:   []string{"These are packages that you may find useful in a D-PBX server. Select or deselect with Space."},
		widgets: []widget{lst},
		help:    []string{"Space", "Select"},
		done: func(w *Wizard) error {
			var keep []string
			for _, p := range w.Plan.Packages {
				if !slices.ContainsFunc(opts, func(o Optional) bool { return o.Name == p }) {
					keep = append(keep, p)
				}
			}
			for i, o := range opts {
				if lst.marks[i] {
					keep = append(keep, o.Name)
				}
			}
			w.Plan.Packages = keep
			return nil
		},
	}
}
