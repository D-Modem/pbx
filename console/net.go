package console

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// netForm is the Configure Management Network screen: first the
// interface, then its setting.
type netForm struct {
	back  view
	names []string // the interfaces
	pick  int      // the selected interface
	form  bool     // the setting is on the screen
	cfg   NetConfig
	field int       // the selected field: 0 mode, 1 address, 2 gateway, 3 DNS
	text  [4]string // the text of the fields 1 to 3
	bad   string    // the error of the last Enter
}

// newNet returns the network screen. With one interface, the setting
// of that interface comes at once.
//
//   - a: the console.
//   - back: the view on Esc.
func newNet(a *App, back view) *netForm {
	f := &netForm{back: back}
	for _, i := range a.ifaces {
		f.names = append(f.names, i.Name)
	}
	if len(f.names) == 1 {
		f.open(a)
	}
	return f
}

// open reads the setting of the selected interface into the form.
//
//   - a: the console.
func (f *netForm) open(a *App) {
	f.cfg = a.sys.Network(f.names[f.pick])
	f.text = [4]string{"", f.cfg.Address, f.cfg.Gateway, strings.Join(f.cfg.DNS, ", ")}
	f.form, f.field, f.bad = true, 0, ""
}

// labels are the names of the fields.
var labels = [4]string{"IPv4 configuration", "Address (CIDR)", "Default gateway", "DNS servers"}

// draw shows the interface list or the form.
func (f *netForm) draw(a *App, c *Canvas) {
	frame(c, "Configure Management Network", 36)
	if !f.form {
		for i, n := range f.names {
			st := stBody
			if i == f.pick {
				st = stSel
				c.Fill(1, 3+i, 34, 1, st)
			}
			c.Text(2, 3+i, n, st)
		}
		if len(f.names) == 0 {
			c.Text(2, 3, "No network interface.", stBody)
		}
		c.Text(38, 3, "Select the interface of the web GUI.", stBody)
		keys(c, "Up/Down", "Select", "Enter", "Open", "Esc", "Back")
		return
	}
	c.Text(2, 3, f.cfg.Iface, stBodyB)
	for i, l := range labels {
		st := stBody
		if i == f.field {
			st = stSel
			c.Fill(1, 5+2*i, 34, 1, st)
		}
		c.Text(2, 5+2*i, l, st)
		val := f.text[i]
		if i == 0 {
			val = "( ) DHCP   (o) Static"
			if f.cfg.DHCP {
				val = "(o) DHCP   ( ) Static"
			}
		}
		vs := stBody
		if i > 0 && f.cfg.DHCP {
			vs.FG = Blue // the field is not used with DHCP
		}
		if i == f.field && i > 0 {
			vs = stField
			c.Fill(38, 5+2*i, c.W-40, 1, vs)
		}
		c.Text(38, 5+2*i, val, vs)
	}
	if f.bad != "" {
		c.Text(38, 14, f.bad, Style{FG: Red, BG: Black, Bold: true})
	}
	keys(c, "Up/Down", "Field", "Space", "DHCP/Static", "Enter", "Apply", "Esc", "Back")
}

// key moves between the fields, edits them and applies the setting on
// Enter.
func (f *netForm) key(a *App, e Event) {
	if !f.form {
		switch e.Key {
		case KeyUp:
			f.pick = max(f.pick-1, 0)
		case KeyDown:
			f.pick = min(f.pick+1, max(len(f.names)-1, 0))
		case KeyEnter:
			if len(f.names) > 0 {
				f.open(a)
			}
		case KeyEsc:
			a.view = f.back
		}
		return
	}
	switch e.Key {
	case KeyUp:
		f.field = (f.field + 3) % 4
	case KeyDown, KeyTab:
		f.field = (f.field + 1) % 4
	case KeyLeft, KeyRight:
		if f.field == 0 {
			f.cfg.DHCP = !f.cfg.DHCP
		}
	case KeyRune:
		switch {
		case f.field == 0 && e.Rune == ' ':
			f.cfg.DHCP = !f.cfg.DHCP
		case f.field > 0 && len(f.text[f.field]) < 120:
			f.text[f.field] += string(e.Rune)
		}
	case KeyBackspace:
		if t := f.text[f.field]; f.field > 0 && t != "" {
			f.text[f.field] = t[:len(t)-1]
		}
	case KeyEsc:
		if len(f.names) > 1 {
			f.form = false
		} else {
			a.view = f.back
		}
	case KeyEnter:
		c, err := f.parse()
		if err != nil {
			f.bad = err.Error()
			return
		}
		f.bad = ""
		a.view = confirm{title: "Apply the network setting", text: "The interface restarts. Apply now?", back: f,
			yes: func() {
				a.do("Applying the network setting", "The network setting is applied.", f, func() error { return a.sys.SetNetwork(c) })
			}}
	}
}

// parse checks the fields and returns the setting.
func (f *netForm) parse() (NetConfig, error) {
	c := NetConfig{Iface: f.cfg.Iface, DHCP: f.cfg.DHCP}
	if c.DHCP {
		return c, nil
	}
	p, err := netip.ParsePrefix(strings.TrimSpace(f.text[1]))
	if err != nil || !p.Addr().Is4() {
		return c, fmt.Errorf("the address must be IPv4 with a prefix, for example 192.0.2.10/24")
	}
	c.Address = p.String()
	if g := strings.TrimSpace(f.text[2]); g != "" {
		ip, err := netip.ParseAddr(g)
		if err != nil || !p.Masked().Contains(ip) {
			return c, fmt.Errorf("the gateway must be an address in %s", p.Masked())
		}
		c.Gateway = g
	}
	for _, d := range strings.FieldsFunc(f.text[3], func(r rune) bool { return r == ',' || r == ' ' }) {
		if net.ParseIP(d) == nil {
			return c, fmt.Errorf("%q is not an address", d)
		}
		c.DNS = append(c.DNS, d)
	}
	return c, nil
}
