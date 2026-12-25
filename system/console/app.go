package console

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/D-Modem/pbx/system/updates"
)

// Config is the setting of the console.
type Config struct {
	Version string // the D-PBX version on the status screen
	// AssetTag is the label of the machine on the status screen. Empty:
	// the asset tag of the firmware, if it has one.
	AssetTag string
	// SaveAssetTag keeps a new AssetTag in the configuration file. nil:
	// the menu cannot change it.
	SaveAssetTag func(tag string) error
	WebPort      string // the port of the web GUI; empty: no web GUI
	WebTLS       bool   // the web GUI uses HTTPS
	WebHost      string // the address of the web GUI, if it listens on one address only
	PasswordHash string // the bcrypt hash of the web GUI password; empty: no log-in
	AdminUser    string // the user name of the web GUI administrator, with Login
	// Login checks a user name and password of a directory. With
	// Login, the log-in box asks for a user name too. nil: only the
	// password of the web GUI.
	Login   func(user, password string) bool
	Metrics Metrics       // where the status comes from
	Idle    time.Duration // the time after which the menu logs out; default 5 minutes
	// Updates looks for system updates and installs them. nil: no
	// updates item.
	Updates Updater
	// SetupCode returns the code of the setup wizard of the web GUI
	// while the wizard waits, else "". nil: no wizard.
	SetupCode func() string
	// Directory reads, tests and saves the "ldap" setting. nil: the
	// menu cannot change it.
	Directory DirectorySetting
	// Uptime keeps the longest uptime over the boots, for the "(!)" of
	// a new record. nil: no record.
	Uptime *UptimeRecord
	// Shell gives the terminal to a shell and returns when the shell
	// ends. Nil: the menu has no shell.
	Shell func() error
	// Home changes the look of the status screen.
	Home Home
	// DimAfter is the time with no key after which the screen dims;
	// default 1 minute. A negative value turns dimming off.
	DimAfter time.Duration
	// Dim dims the screen (on) or makes it bright again (off), for
	// example with the palette of the Linux console. nil: the console
	// draws a dim copy of the screen in gray.
	Dim func(on bool)
	// Linux tells that the terminal is the Linux console. Refer to
	// Canvas.Linux.
	Linux bool
}

// App is the state of the console: the view on the screen, and the
// data that the views show. One goroutine (Run) uses it.
type App struct {
	cfg     Config
	sys     System
	stats   Stats
	sample  Sample
	fqdn    string    // the canonical name of the machine; "" if not known
	fqdnAt  time.Time // the time of the last lookup of fqdn
	cpu     history   // the CPU part of each sample
	calls   history   // the calls of each sample
	tick    time.Duration
	view    view
	status  Status
	ifaces  []Iface
	lastKey time.Time
	dimmed  bool      // the screen is dim; the next key only wakes it
	out     io.Writer // the terminal, for the "please wait" box
	w, h    int
}

// view is one screen of the console.
type view interface {
	draw(a *App, c *Canvas)
	key(a *App, e Event)
}

// The styles of the console. Magenta is the purple of D-PBX.
var (
	stTop   = Style{FG: White, BG: Magenta}
	stTopB  = Style{FG: White, BG: Magenta, Bold: true}
	stBody  = Style{FG: White, BG: Black}
	stBodyB = Style{FG: White, BG: Black, Bold: true}
	stKey   = Style{FG: Yellow, BG: Black, Bold: true}
	stBox   = Style{FG: Black, BG: White}
	stBoxB  = Style{FG: Black, BG: White, Bold: true}
	stSel   = Style{FG: White, BG: Magenta, Bold: true}
	stErr   = Style{FG: Red, BG: White, Bold: true}
	stField = Style{FG: White, BG: Blue, Bold: true}
)

// New returns a console that shows the status screen.
//
//   - cfg: the setting.
//   - sys: the machine.
//   - stats: the load of the machine, for the monitor.
func New(cfg Config, sys System, stats Stats) *App {
	if cfg.Idle == 0 {
		cfg.Idle = 5 * time.Minute
	}
	if cfg.DimAfter == 0 {
		cfg.DimAfter = time.Minute
	}
	// 2 seconds for each sample: 300 samples are 10 minutes of graph.
	return &App{cfg: cfg, sys: sys, stats: stats, view: home{}, w: 80, h: 25,
		tick: 2 * time.Second, cpu: history{size: 300}, calls: history{size: 300}}
}

// refresh reads the status, the interfaces and the load again, and adds
// a value to each graph.
//
//   - ctx: the time limit of the metrics request.
func (a *App) refresh(ctx context.Context) {
	a.status = a.cfg.Metrics.Read(ctx)
	a.ifaces = a.sys.Ifaces()
	a.sample = a.stats.Sample()
	// The canonical name can need DNS: once a minute is enough.
	if time.Since(a.fqdnAt) > time.Minute {
		a.fqdn, a.fqdnAt = a.sys.FQDN(), time.Now()
	}
	a.cpu.add(a.sample.CPU)
	a.calls.add(float64(a.status.Calls))
}

// Draw draws the current view on a new canvas.
func (a *App) Draw() *Canvas {
	c := NewCanvas(a.w, a.h)
	c.Linux = a.cfg.Linux
	a.view.draw(a, c)
	if a.dimmed && a.cfg.Dim == nil {
		c.Dim()
	}
	return c
}

// setDim dims the screen or makes it bright again.
//
//   - on: true to dim.
func (a *App) setDim(on bool) {
	if a.dimmed == on {
		return
	}
	a.dimmed = on
	if a.cfg.Dim != nil {
		a.cfg.Dim(on)
	}
}

// idle dims the screen after DimAfter with no key, and goes back to
// the status screen after Idle. The monitor stays.
func (a *App) idle() {
	quiet := time.Since(a.lastKey)
	if a.cfg.DimAfter > 0 && quiet > a.cfg.DimAfter {
		a.setDim(true)
	}
	if _, ok := a.view.(home); !ok && quiet > a.cfg.Idle && !isMonitor(a.view) {
		a.view = home{}
	}
}

// Key gives one key press to the current view. On a dim screen, the
// key only makes the screen bright again, so that a key to wake the
// screen does nothing else.
//
//   - e: the key.
func (a *App) Key(e Event) {
	a.lastKey = time.Now()
	if a.dimmed {
		a.setDim(false)
		return
	}
	a.view.key(a, e)
}

// Resize sets the size of the screen.
//
//   - w, h: the columns and rows.
func (a *App) Resize(w, h int) { a.w, a.h = max(w, 40), max(h, 12) }

// Run shows the console until ctx ends. It reads keys from in and
// draws on out, and reads the status again every 2 seconds.
//
//   - ctx: the life of the console.
//   - in: the keyboard, in raw mode.
//   - out: the terminal.
//   - size: returns the size of the terminal; it is called on each draw.
func (a *App) Run(ctx context.Context, in io.Reader, out io.Writer, size func() (int, int)) error {
	a.out = out
	keys := make(chan []byte)
	// The reader reads only when the loop asks, so that it does not take
	// the keys of a shell that runs on the same terminal.
	want := make(chan struct{}, 1)
	want <- struct{}{}
	go func() {
		defer close(keys)
		for {
			select {
			case <-want:
			case <-ctx.Done():
				return
			}
			b := make([]byte, 64)
			n, err := in.Read(b)
			if err != nil {
				return
			}
			select {
			case keys <- b[:n]:
			case <-ctx.Done():
				return
			}
		}
	}()
	tick := time.NewTicker(a.tick)
	defer tick.Stop()
	defer a.setDim(false) // the shell after the console gets the bright palette
	a.lastKey = time.Now()
	a.refresh(ctx)
	for {
		a.Resize(size())
		if err := a.Draw().Render(out); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case b, ok := <-keys:
			if !ok {
				return io.EOF
			}
			wake := a.dimmed
			for _, e := range Decode(b) {
				a.Key(e)
				if wake {
					break // one press wakes the screen: drop the rest of it
				}
			}
			want <- struct{}{}
		case <-tick.C:
			a.idle()
			a.refresh(ctx)
		}
	}
}

// wait draws a "please wait" box at once, before a slow action.
//
//   - text: what the console does.
func (a *App) wait(text string) {
	if a.out == nil {
		return
	}
	c := a.Draw()
	w := len(text) + 6
	x, y := (c.W-w)/2, c.H/2-2
	c.Box(x, y, w, 5, stBox)
	c.Text(x+3, y+2, text, stBoxB)
	c.Render(a.out)
}

// do runs an action after a "please wait" box, then shows its result.
//
//   - text: what the action does.
//   - done: the message when the action works.
//   - back: the view after the message.
//   - fn: the action.
func (a *App) do(text, done string, back view, fn func() error) {
	a.wait(text + "...")
	if err := fn(); err != nil {
		a.view = message{title: "Error", text: err.Error(), back: back, err: true}
		return
	}
	a.view = message{title: "Done", text: done, back: back}
}

// login shows the log-in box, then the next view. With no password
// hash, the next view comes at once.
//
//   - next: the view after a correct password.
func (a *App) login(next view) {
	if a.cfg.PasswordHash == "" && a.cfg.Login == nil {
		a.view = next
		return
	}
	a.view = &login{next: next}
}

// urls returns the addresses of the web GUI, one for each address of
// the machine, or the one address that the web GUI listens on.
func (a *App) urls() []string {
	if a.cfg.WebPort == "" {
		return nil
	}
	scheme := "http"
	if a.cfg.WebTLS {
		scheme = "https"
	}
	var hosts []string
	if h := a.cfg.WebHost; h != "" && h != "0.0.0.0" && h != "::" {
		hosts = []string{h}
	} else {
		for _, i := range a.ifaces {
			for _, ad := range i.Addrs {
				ip, _, _ := strings.Cut(ad, "/")
				hosts = append(hosts, ip)
			}
		}
	}
	var out []string
	for _, h := range hosts {
		out = append(out, fmt.Sprintf("%s://%s/", scheme, net.JoinHostPort(h, a.cfg.WebPort)))
	}
	return out
}

// keys writes the key help on the last row.
//
//   - c: the canvas.
//   - items: pairs of a key and its meaning.
func keys(c *Canvas, items ...string) {
	y := c.H - 1
	c.Fill(0, y, c.W, 1, stBody)
	x := 1
	for i := 0; i+1 < len(items); i += 2 {
		x = c.Text(x, y, "<"+items[i]+">", stKey)
		x = c.Text(x+1, y, items[i+1], stBody) + 3
	}
}

// home is the status screen.
type home struct{}

// assetTag returns the label of the machine: the one of the
// configuration, else the one of the firmware.
func (a *App) assetTag() string {
	if a.cfg.AssetTag != "" {
		return a.cfg.AssetTag
	}
	return a.sys.AssetTag()
}

// hardware returns the line of the machine on the status screen: the
// model, the CPUs and the memory, for example
// "Dell Inc. PowerEdge R250, 4 CPUs, 16.7 GB memory".
func (a *App) hardware() string {
	parts := make([]string, 0, 3)
	if m := a.sys.Model(); m != "" {
		parts = append(parts, m)
	}
	if n := a.sample.CPUs; n > 0 {
		parts = append(parts, plural(n, "CPU"))
	}
	if a.sample.MemTotal > 0 {
		parts = append(parts, size(float64(a.sample.MemTotal))+" memory")
	}
	return strings.Join(parts, ", ")
}

// draw shows the product, the host, the status and the web addresses.
func (home) draw(a *App, c *Canvas) {
	h := a.cfg.Home
	top := c.H / 2
	st, stB := h.topStyles(a.status.Alarms)
	c.Fill(0, 0, c.W, top, st)
	title := h.Title
	if title == "" {
		title = "D-PBX " + a.cfg.Version
	}
	c.Center(2, title, stB)
	if h.shows("asset_tag") {
		c.Center(3, a.assetTag(), st)
	}
	if h.shows("hostname") {
		name := a.fqdn
		if name == "" {
			name = a.sys.Hostname()
		}
		c.Center(5, name, stB)
	}
	if h.shows("hardware") {
		c.Center(7, a.hardware(), st)
	}
	if h.shows("uptime") {
		c.Center(8, "Up "+a.uptime(), st)
	}
	// The lines of the sysop, under the uptime, as many as fit.
	for i, line := range h.Lines {
		if 10+i >= top {
			break
		}
		c.Center(10+i, line, st)
	}

	y := top + 1
	if h.shows("status") {
		home{}.status(a, c, y)
	}
	if h.shows("alarms") {
		home{}.alarms(a, c, y+2)
	}
	y += 3
	if h.shows("web") {
		home{}.web(a, c, y)
	}
	keys(c, "F2", "Customize System/View Logs", "F3", "Monitor", "F12", "Shut Down/Restart")
}

// status draws the state of D-PBX and of the cluster node.
//
//   - y: the row of the first line.
func (home) status(a *App, c *Canvas, y int) {
	st := "D-PBX is not running"
	if a.status.OK {
		st = fmt.Sprintf("D-PBX is running: %d calls, %d on trunks, %d phones registered",
			a.status.Calls, a.status.TrunkCalls, a.status.Registrations)
	} else if a.sys.Running() {
		st = "D-PBX is running (turn on \"metrics\" for the call count)"
	}
	c.Center(y, st, stBodyB)
	if a.status.Cluster {
		role := "standby"
		if a.status.Active {
			role = "active"
		}
		c.Center(y+1, "Cluster node: "+role, stBody)
	}
}

// alarmLevel is one severity of the alarms.
type alarmLevel struct {
	name, code string
	style      Style // the style of the count
	// top is the background of the top half of the status screen while
	// an alarm of this severity is active. A zero top keeps the
	// background: a warning does not change it.
	top Style
	// color is the color of the severity in the MOTD.
	color color
}

// alarmLevels are the severities of the alarms, the most severe
// first. In the D-PBX palette, yellow with no bold is orange.
var alarmLevels = []alarmLevel{
	{"critical", "CR", Style{FG: Red, BG: Black, Bold: true}, Style{FG: White, BG: Red}, cRed},
	{"major", "MJ", Style{FG: Yellow, BG: Black}, Style{FG: Black, BG: Yellow}, cOrange},
	{"minor", "MN", Style{FG: Yellow, BG: Black, Bold: true}, Style{FG: Black, BG: Yellow, Bright: true}, cYellow},
	{"warning", "WN", Style{FG: Cyan, BG: Black, Bold: true}, Style{}, cBlue},
}

// worstAlarm returns the most severe level with an active alarm.
//
//   - al: the active alarms of each severity.
func worstAlarm(al map[string]int) (alarmLevel, bool) {
	for _, l := range alarmLevels {
		if al[l.name] > 0 {
			return l, true
		}
	}
	return alarmLevel{}, false
}

// alarms draws the count of the active alarms of each severity, in
// the colors of the severities, for example "Alarms: 1 CR  2 MJ".
//
//   - y: the row.
func (home) alarms(a *App, c *Canvas, y int) {
	al := a.status.Alarms
	if al == nil {
		return // D-PBX does not run, or gives no alarms
	}
	type part struct {
		text  string
		style Style
	}
	parts := []part{{"Alarms:", stBody}}
	for _, l := range alarmLevels {
		if n := al[l.name]; n > 0 {
			parts = append(parts, part{fmt.Sprintf("%d %s", n, l.code), l.style})
		}
	}
	if len(parts) == 1 {
		parts = append(parts, part{"none", Style{FG: Green, BG: Black, Bold: true}})
	}
	width := len(parts) - 1
	for _, p := range parts {
		width += len(p.text)
	}
	x := max(0, (c.W-width)/2)
	for _, p := range parts {
		x = c.Text(x, y, p.text, p.style) + 1
	}
}

// web draws the addresses of the web GUI, or why there is none.
//
//   - y: the row of the first line.
func (home) web(a *App, c *Canvas, y int) {
	urls := a.urls()
	switch {
	case a.cfg.WebPort == "":
		c.Center(y, "The web GUI is off.", stBody)
	case len(urls) == 0:
		c.Center(y, "No network address. Press F2 to set up the network.", stBody)
	default:
		msg := "Manage this system from a web browser:"
		if code := a.setupCode(); code != "" {
			msg = "Set up this system from a web browser, with the setup code " + code + ":"
		}
		c.Center(y, msg, stBody)
		for i, u := range urls {
			if y+2+i >= c.H-2 {
				break
			}
			c.Center(y+2+i, u, stBodyB)
		}
	}
}

// key opens the menu (F2) or the power box (F12), after the log-in, or
// the monitor (F3), which needs no log-in.
func (home) key(a *App, e Event) {
	switch e.Key {
	case KeyF2:
		a.login(&menu{})
	case KeyF3:
		a.view = monitor{}
	case KeyF12:
		a.login(power{})
	}
}

// longUptime is the uptime that gets "(!)" with no record, as in htop.
const longUptime = 100 * 24 * time.Hour

// uptime returns the uptime of the machine, with "(!)" when it is longer
// than the uptime of each previous boot, or longer than 100 days, as
// htop marks a long uptime.
func (a *App) uptime() string {
	up := a.sys.Uptime()
	// Check first: it also stores a new record.
	if a.cfg.Uptime.Check(up) || up > longUptime {
		return duration(up) + " (!)"
	}
	return duration(up)
}

// duration writes a time as days, hours and minutes, with no leading
// zero parts: "17 minutes", "2 hours, 0 minutes".
//
//   - d: the time.
func duration(d time.Duration) string {
	m := int(d.Minutes())
	parts := []string{plural(m/1440, "day"), plural(m/60%24, "hour"), plural(m%60, "minute")}
	switch {
	case m >= 1440:
		return strings.Join(parts, ", ")
	case m >= 60:
		return strings.Join(parts[1:], ", ")
	}
	return parts[2]
}

// plural writes a count and a noun, with "s" when the count is not 1.
//
//   - n: the count.
//   - noun: the noun in the singular.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// login is the box that asks for the password of the web GUI, and the
// user name when a directory can log in too.
type login struct {
	next  view
	user  []rune
	pw    []rune
	field int // 0: the user name, 1: the password
	bad   bool
}

// draw shows the home screen with the box on top.
func (l *login) draw(a *App, c *Canvas) {
	home{}.draw(a, c)
	w, h := 60, 9
	x, y := (c.W-w)/2, (c.H-h)/2
	c.Box(x, y, w, h, stBox)
	c.Text(x+2, y+1, "Authentication Required", stBoxB)
	if a.cfg.Login == nil {
		c.Text(x+2, y+3, "Enter the password of the web GUI.", stBox)
	} else {
		c.Text(x+2, y+2, "Enter the web GUI administrator or a user", stBox)
		c.Text(x+2, y+3, "of the admin group of the directory.", stBox)
		c.Text(x+2, y+4, "User:", stBox)
		st := stBox
		if l.field == 0 {
			st = stField
		}
		c.Fill(x+12, y+4, w-15, 1, st)
		c.Text(x+12, y+4, string(l.user), st)
	}
	c.Text(x+2, y+5, "Password:", stBox)
	st := stField
	if l.field == 0 {
		st = stBox
	}
	c.Fill(x+12, y+5, w-15, 1, st)
	c.Text(x+12, y+5, strings.Repeat("*", len(l.pw)), st)
	if l.bad {
		c.Text(x+2, y+7, "The log-in is not correct.", stErr)
	}
	keys(c, "Enter", "OK", "Tab", "Next field", "Esc", "Cancel")
}

// key edits the fields, and checks the log-in on Enter. With no
// directory, the box has only the password field.
func (l *login) key(a *App, e Event) {
	if a.cfg.Login == nil {
		l.field = 1
	}
	f := &l.pw
	if l.field == 0 {
		f = &l.user
	}
	switch e.Key {
	case KeyRune:
		if len(*f) < 128 {
			*f = append(*f, e.Rune)
		}
	case KeyBackspace:
		if len(*f) > 0 {
			*f = (*f)[:len(*f)-1]
		}
	case KeyTab, KeyUp, KeyDown:
		if a.cfg.Login != nil {
			l.field = 1 - l.field
		}
	case KeyEsc:
		a.view = home{}
	case KeyEnter:
		if l.field == 0 {
			l.field = 1
			return
		}
		if l.check(a) {
			a.view = l.next
			return
		}
		// The user name stays; the password field takes the next try.
		l.pw, l.bad = l.pw[:0], true
	}
}

// check reports whether the log-in is correct: the password of the web
// GUI (with no user name, or the administrator's), or a directory user.
//
//   - a: the console.
func (l *login) check(a *App) bool {
	user, pw := string(l.user), string(l.pw)
	local := a.cfg.PasswordHash != "" && bcrypt.CompareHashAndPassword([]byte(a.cfg.PasswordHash), []byte(pw)) == nil
	if local && (user == "" || user == a.cfg.AdminUser) {
		return true
	}
	return a.cfg.Login != nil && user != "" && user != a.cfg.AdminUser && a.cfg.Login(user, pw)
}

// item is one line of the menu.
type item struct {
	name string
	info func(a *App) []string // the right pane
	open func(a *App, m *menu) // Enter
}

// items are the lines of the System Customization menu.
var items = []item{
	{"Configure Management Network", netInfo, func(a *App, m *menu) { a.view = newNet(a, m) }},
	{"Configure Directory (LDAP)", func(a *App) []string {
		if a.cfg.Directory == nil {
			return []string{"The directory setting is not available."}
		}
		return []string{"Reads the users from an LDAP directory,", "for example Active Directory.", "",
			"F4 tests the connection. Enter saves", "the setting and restarts D-PBX."}
	}, func(a *App, m *menu) {
		if a.cfg.Directory != nil {
			a.view = newDirForm(a, m)
		}
	}},
	{"Configure Asset Tag", func(a *App) []string {
		if a.cfg.SaveAssetTag == nil {
			return []string{"The asset tag setting is not available."}
		}
		return []string{"Sets the label on the status screen,", "for example an asset tag or a location.", "",
			"Empty: the asset tag of the firmware."}
	}, func(a *App, m *menu) {
		if a.cfg.SaveAssetTag != nil {
			a.view = newTagForm(a, m)
		}
	}},
	{"Restart D-PBX", func(a *App) []string {
		return []string{"Restarts the D-PBX service.", "", "Calls in progress end."}
	}, func(a *App, m *menu) {
		a.view = confirm{title: "Restart D-PBX", text: "Calls in progress end. Restart now?", back: m,
			yes: func() { a.do("Restarting D-PBX", "D-PBX restarted.", m, a.sys.Restart) }}
	}},
	{"Troubleshooting: SSH", func(a *App) []string {
		st := "SSH is off."
		if a.sys.SSH() {
			st = "SSH is on."
		}
		return []string{st, "", "Enter turns the SSH server on or off,", "now and at boot."}
	}, func(a *App, m *menu) {
		on := !a.sys.SSH()
		what := map[bool]string{true: "on", false: "off"}[on]
		a.do("Turning SSH "+what, "SSH is "+what+".", m, func() error { return a.sys.SetSSH(on) })
	}},
	{"View System Logs", func(a *App) []string {
		return []string{"Shows the last lines of the D-PBX log."}
	}, func(a *App, m *menu) { a.view = &logs{lines: a.sys.Logs(1000), back: m} }},
	{"System Updates", updatesInfo, func(a *App, m *menu) {
		if a.cfg.Updates == nil {
			return
		}
		ctx := context.Background()
		n := len(a.cfg.Updates.State().Packages)
		if n == 0 {
			a.do("Checking for updates", "", m, func() error { return a.cfg.Updates.Check(ctx) })
			if msg, ok := a.view.(message); ok && !msg.err {
				st := a.cfg.Updates.State()
				msg.text = "The system is up to date."
				if len(st.Packages) > 0 {
					msg.text = fmt.Sprintf("%d updates are available. Push Enter on System Updates to install them.", len(st.Packages))
				}
				a.view = msg
			}
			return
		}
		a.view = confirm{title: "System Updates", text: fmt.Sprintf("Install %d updates? An update of D-PBX restarts it.", n), back: m,
			yes: func() {
				a.do("Installing the updates", "The updates are installed.", m, func() error { return a.cfg.Updates.Install(ctx) })
				if msg, ok := a.view.(message); ok && !msg.err && a.cfg.Updates.State().Reboot {
					msg.text += " Restart the machine (F12) to use the new kernel."
					a.view = msg
				}
			}}
	}},
	{"Open a Shell", func(a *App) []string {
		if a.cfg.Shell == nil {
			return []string{"The shell is off."}
		}
		return []string{"Opens a root shell on this console.", "", "Type exit to come back to the menu."}
	}, func(a *App, m *menu) {
		if a.cfg.Shell == nil {
			return
		}
		err := a.cfg.Shell()
		a.lastKey = time.Now() // the time in the shell is not idle time
		if err != nil {
			a.view = message{title: "Error", text: err.Error(), back: m, err: true}
		}
	}},
}

// Updater looks for system updates and installs them
// (updates.Checker).
type Updater interface {
	State() updates.State
	Check(ctx context.Context) error
	Install(ctx context.Context) error
}

// updatesInfo shows the number of updates and the time of the last
// check.
//
//   - a: the console.
func updatesInfo(a *App) []string {
	if a.cfg.Updates == nil {
		return []string{"The update check is off."}
	}
	st := a.cfg.Updates.State()
	out := []string{"Never checked."}
	if !st.Checked.IsZero() {
		out = []string{"Last check: " + st.Checked.Format("2006-01-02 15:04")}
	}
	switch n := len(st.Packages); {
	case st.Running:
		out = append(out, "", "An install runs now.")
	case n > 0:
		out = append(out, "", fmt.Sprintf("%d updates are available.", n), "Enter installs them.")
		for i, p := range st.Packages {
			if i == 12 {
				out = append(out, fmt.Sprintf("  and %d more", n-i))
				break
			}
			out = append(out, "  "+p.Name+" "+p.Available)
		}
	default:
		out = append(out, "", "The system is up to date.", "Enter checks again.")
	}
	if st.Reboot {
		out = append(out, "", "Restart the machine to use the new kernel.")
	}
	if st.Err != "" {
		out = append(out, "", st.Err)
	}
	return out
}

// setupCode returns the code of the setup wizard, or "" when no wizard
// waits.
func (a *App) setupCode() string {
	if a.cfg.SetupCode == nil {
		return ""
	}
	return a.cfg.SetupCode()
}

// netInfo shows the addresses of the interfaces.
//
//   - a: the console.
func netInfo(a *App) []string {
	out := []string{"Sets the address of an interface:", "DHCP or a static address.", ""}
	for _, i := range a.ifaces {
		state := "down"
		if i.Up {
			state = "up"
		}
		out = append(out, fmt.Sprintf("%s (%s) %s", i.Name, state, i.MAC))
		for _, ad := range i.Addrs {
			out = append(out, "  "+ad)
		}
	}
	return out
}

// menu is the System Customization screen.
type menu struct{ sel int }

// frame draws the title bar and the two panes of a menu screen.
//
//   - c: the canvas.
//   - title: the text of the title bar.
//   - left: the width of the left pane.
func frame(c *Canvas, title string, left int) {
	c.Fill(0, 0, c.W, 1, stTopB)
	c.Text(1, 0, title, stTopB)
	c.Fill(0, 1, c.W, c.H-2, stBody)
	c.Box(0, 1, left, c.H-2, stBody)
	c.Box(left, 1, c.W-left, c.H-2, stBody)
}

// draw shows the items on the left and the information of the selected
// item on the right.
func (m *menu) draw(a *App, c *Canvas) {
	left := 36
	frame(c, "System Customization", left)
	for i, it := range items {
		st := stBody
		if i == m.sel {
			st = stSel
			c.Fill(1, 3+i, left-2, 1, st)
		}
		c.Text(2, 3+i, it.name, st)
	}
	for i, line := range items[m.sel].info(a) {
		if 3+i < c.H-3 {
			c.Text(left+2, 3+i, line[:min(len(line), c.W-left-4)], stBody)
		}
	}
	keys(c, "Up/Down", "Select", "Enter", "Change", "Esc", "Log Out")
}

// key moves the selection, opens an item or logs out.
func (m *menu) key(a *App, e Event) {
	switch e.Key {
	case KeyUp:
		m.sel = (m.sel + len(items) - 1) % len(items)
	case KeyDown, KeyTab:
		m.sel = (m.sel + 1) % len(items)
	case KeyEnter:
		items[m.sel].open(a, m)
	case KeyEsc:
		a.view = home{}
	}
}

// confirm is a Yes/No box.
type confirm struct {
	title, text string
	back        view
	yes         func()
}

// draw shows the box on top of the back view.
func (f confirm) draw(a *App, c *Canvas) {
	f.back.draw(a, c)
	box(c, f.title, f.text, stBox)
	keys(c, "Y", "Yes", "N/Esc", "No")
}

// key runs the action on Y and goes back on N or Esc.
func (f confirm) key(a *App, e Event) {
	switch {
	case e.Key == KeyRune && (e.Rune == 'y' || e.Rune == 'Y'):
		a.view = f.back
		f.yes()
	case e.Key == KeyEsc || (e.Key == KeyRune && (e.Rune == 'n' || e.Rune == 'N')):
		a.view = f.back
	}
}

// box draws a box with a title and a text in the middle of the screen.
//
//   - c: the canvas.
//   - title, text: the content. The text is cut at the width of the box.
//   - st: the style of the box.
func box(c *Canvas, title, text string, st Style) {
	w := min(max(len(title), len(text))+6, c.W-4)
	x, y := (c.W-w)/2, c.H/2-3
	c.Box(x, y, w, 6, stBox)
	c.Text(x+2, y+1, title, stBoxB)
	c.Fill(x+2, y+3, w-4, 1, stBox)
	c.Text(x+2, y+3, text[:min(len(text), w-4)], st)
}

// message is a box that shows the result of an action.
type message struct {
	title, text string
	back        view
	err         bool
}

// draw shows the box on top of the back view.
func (m message) draw(a *App, c *Canvas) {
	m.back.draw(a, c)
	st := stBox
	if m.err {
		st = stErr
	}
	box(c, m.title, m.text, st)
	keys(c, "Enter", "OK")
}

// key goes back on Enter or Esc.
func (m message) key(a *App, e Event) {
	if e.Key == KeyEnter || e.Key == KeyEsc {
		a.view = m.back
	}
}

// logs shows the last lines of the log, with the newest at the end.
type logs struct {
	lines []string
	top   int // the first line on the screen; -1: the end
	back  view
}

// draw shows one screen of lines.
func (l *logs) draw(a *App, c *Canvas) {
	c.Fill(0, 0, c.W, 1, stTopB)
	c.Text(1, 0, "System Logs", stTopB)
	rows := c.H - 2
	l.top = min(max(l.top, 0), max(len(l.lines)-rows, 0))
	for i := 0; i < rows && l.top+i < len(l.lines); i++ {
		c.Text(0, 1+i, l.lines[l.top+i], stBody)
	}
	keys(c, "Up/Down/PgUp/PgDn", "Scroll", "Esc", "Back")
}

// key scrolls, or goes back on Esc or q.
func (l *logs) key(a *App, e Event) {
	page := a.h - 3
	switch e.Key {
	case KeyUp:
		l.top--
	case KeyDown:
		l.top++
	case KeyPgUp:
		l.top -= page
	case KeyPgDn:
		l.top += page
	case KeyEsc:
		a.view = l.back
	case KeyRune:
		if e.Rune == 'q' {
			a.view = l.back
		}
	}
}

// power is the Shut Down/Restart box.
type power struct{}

// draw shows the box on top of the home screen.
func (power) draw(a *App, c *Canvas) {
	home{}.draw(a, c)
	box(c, "Shut Down/Restart", "Press F2 to shut down or F11 to restart.", stBox)
	keys(c, "F2", "Shut Down", "F11", "Restart", "Esc", "Cancel")
}

// key asks again, then shuts down or restarts.
func (power) key(a *App, e Event) {
	switch e.Key {
	case KeyF2:
		a.view = confirm{title: "Shut Down", text: "Calls in progress end. Shut down now?", back: home{},
			yes: func() { a.do("Shutting down", "The system shuts down.", home{}, a.sys.PowerOff) }}
	case KeyF11:
		a.view = confirm{title: "Restart", text: "Calls in progress end. Restart now?", back: home{},
			yes: func() { a.do("Restarting", "The system restarts.", home{}, a.sys.Reboot) }}
	case KeyEsc:
		a.view = home{}
	}
}

// isMonitor reports whether a view is the monitor, which stays on the
// screen with no key.
//
//   - v: the view.
func isMonitor(v view) bool {
	_, ok := v.(monitor)
	return ok
}
