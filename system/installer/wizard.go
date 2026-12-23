package installer

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/D-Modem/pbx/system/console"
)

// Env is what the wizard reads and changes on the install CD. LiveEnv
// is the implementation of the CD; the tests use a fake.
type Env interface {
	Ifaces() []console.Iface
	// ApplyNetwork sets the network of the CD, so that SSH and the
	// mirror work during the install.
	ApplyNetwork(c NetConfig) error
	// Keymaps returns the keyboard layouts and their variants.
	Keymaps() map[string][]string
	ApplyKeymap(k Keyboard) error
	TestMirror(ctx context.Context, url string) error
	Zones() []string
	ZoneTime(zone string) string
	Disks() []Disk
	FindBackups(ctx context.Context) []Backup
	StageBackup(ctx context.Context, src string) (Backup, error)
	// ImportKeys gets the SSH keys of a user of "github" or
	// "launchpad".
	ImportKeys(ctx context.Context, site, user string) ([]string, error)
	Optional() []Optional
	// SSHAccess returns the lines of the SSH help: the addresses, the
	// user and its password, and the fingerprints of the host keys.
	SSHAccess() []string
	Power(reboot bool) error
	Engine(p *Plan) *Engine
}

// Optional is a package that the user can add on the optional packages
// screen.
type Optional struct {
	Name, Description string
}

// view is a screen or a box of the wizard.
type view interface {
	draw(w *Wizard, c *console.Canvas)
	key(w *Wizard, e console.Event)
}

// The steps of the wizard, in order. The names are those of
// "interactive-sections" in the cloud-init file, as in the Ubuntu
// installer where the step is the same.
var stepNames = []string{
	"keyboard", "source", "network", "proxy", "apk", "timezone", "restore",
	"storage", "storage-layout", "identity", "ssh", "packages",
}

// beforeInstall are the steps before the install starts. The install
// erases the disk after the last of them.
var beforeInstall = map[string]bool{"keyboard": true, "source": true, "network": true, "proxy": true,
	"apk": true, "timezone": true, "restore": true, "storage": true, "storage-layout": true}

// Wizard is the state of the setup wizard. The terminals of a Session
// show it. The methods need the lock of the session.
type Wizard struct {
	Plan *Plan
	Live Live
	Env  Env
	// Auto is true for a plan from a cloud-init file: only the steps in
	// its "interactive-sections" show.
	Auto bool
	// Sync runs a change of the wizard from another goroutine (the
	// install) with the lock, then draws all the terminals again.
	Sync func(func())
	// Shell gives the terminal of the last key to a shell. Nil: no
	// shell.
	Shell func()
	// LogFile, if set, gets a copy of the install log, as
	// /var/log/installer of the Ubuntu installer.
	LogFile string

	disk      Disk // the disk of the storage screen
	steps     []string
	cur       int  // the index in steps
	page      view // the current page
	overlay   view // a box over the page, or nil
	terminals int  // the count of terminals, for the title bar
	inst      *install
	staged    string // the local copy of the backup of a restore
	asked     bool   // the wizard asks to confirm the autoinstall
	netOff    bool   // the user chose no network
}

// install is the state of the install that runs.
type install struct {
	ready     chan struct{} // closed when the last step is done
	readyOnce sync.Once
	cancel    context.CancelFunc
	log       []string
	n, total  int
	name      string
	started   bool // the user saw the progress page
	done      bool
	err       error
}

// NewWizard returns a wizard. Begin shows its first step. With an
// automatic plan and no interactive step before the install, Begin
// starts the install.
//
//   - p: the plan with the defaults or from a cloud-init file.
//   - live: the CD.
//   - env: the CD actions.
//   - auto: p came from a cloud-init file.
//   - ask: with auto, ask first, as the Ubuntu installer does for a
//     file that the kernel command line did not ask for. No gives the
//     full wizard with the answers of the file.
func NewWizard(p *Plan, live Live, env Env, auto, ask bool) *Wizard {
	w := &Wizard{Plan: p, Live: live, Env: env, Auto: auto && !ask, terminals: 1}
	w.Sync = func(f func()) { f() }
	for _, d := range env.Disks() {
		if d.Path == p.Disk {
			w.disk = d
		}
	}
	if !auto || !ask {
		return w
	}
	w.Auto = false
	w.asked = true
	w.flow()
	w.show()
	w.overlay = &confirm{
		title: "Confirm autoinstall",
		lines: []string{
			"Autoinstall configuration has been found and will be used.",
			"Continue with autoinstall? This erases " + p.Disk + ".",
			"No shows all the screens with the answers of the file.",
		},
		yesLabel: "Yes", noLabel: "No",
		yes: func() { w.Auto = true; w.begin() },
	}
	return w
}

// Begin shows the first step, or starts the install when no step comes
// before it. Call it after NewSession, because the install changes the
// wizard with Sync.
func (w *Wizard) Begin() {
	if !w.asked {
		w.begin()
	}
}

// begin computes the steps and shows the first one, or starts the
// install when no step comes before it.
func (w *Wizard) begin() {
	w.flow()
	w.cur = 0
	if len(w.steps) > 0 && beforeInstall[w.steps[0]] {
		w.show()
		return
	}
	w.start()
	if len(w.steps) == 0 {
		w.finishSteps()
		return
	}
	w.show()
}

// SetTerminals sets the count of terminals for the title bar.
//
//   - n: the count.
func (w *Wizard) SetTerminals(n int) { w.terminals = n }

// flow computes the steps of the plan: the restore step only for a
// restore, the packages step only if the CD has optional packages, and
// with an automatic plan only the interactive steps.
func (w *Wizard) flow() {
	w.steps = nil
	for _, s := range stepNames {
		switch {
		case s == "restore" && w.Plan.Mode != ModeRestore:
		case s == "packages" && len(w.Env.Optional()) == 0:
		case s == "keyboard" && len(w.Env.Keymaps()) == 0:
		case w.Auto && !w.Plan.Asks(s):
		default:
			w.steps = append(w.steps, s)
		}
	}
}

// Draw draws the wizard on a canvas.
//
//   - c: the canvas of a terminal.
func (w *Wizard) Draw(c *console.Canvas) {
	w.page.draw(w, c)
	if w.overlay != nil {
		w.overlay.draw(w, c)
	}
}

// Key gives a key to the box on top, or to the page. F1 opens the help
// menu on all screens.
//
//   - e: the key.
func (w *Wizard) Key(e console.Event) {
	if e.Key == console.KeyF1 && w.overlay == nil {
		w.overlay = newHelp(w)
		return
	}
	if w.overlay != nil {
		w.overlay.key(w, e)
		return
	}
	w.page.key(w, e)
}

// show makes the page of the current step.
func (w *Wizard) show() {
	w.page = newPage(w, w.steps[w.cur])
}

// next goes to the step after the current one. After the last step
// before the install, it asks to confirm the erase of the disk, then
// starts the install. After the last step, it shows the progress.
func (w *Wizard) next() {
	name := w.steps[w.cur]
	if w.cur+1 < len(w.steps) && beforeInstall[name] && !beforeInstall[w.steps[w.cur+1]] && w.inst == nil {
		w.confirmErase(func() { w.cur++; w.start(); w.show() })
		return
	}
	if w.cur+1 >= len(w.steps) {
		if w.inst == nil {
			w.confirmErase(func() { w.start(); w.finishSteps() })
			return
		}
		w.finishSteps()
		return
	}
	w.cur++
	w.show()
}

// back goes to the step before the current one. After the install
// started, the steps before it do not open again.
func (w *Wizard) back() {
	if w.cur == 0 || (w.inst != nil && beforeInstall[w.steps[w.cur-1]]) {
		return
	}
	w.cur--
	w.show()
}

// confirmErase asks to confirm the erase of the disk, as the Ubuntu
// installer does after the storage screens.
//
//   - yes: what to do on Continue.
func (w *Wizard) confirmErase(yes func()) {
	w.overlay = &confirm{
		title: "Confirm destructive action",
		lines: []string{
			"Selecting Continue will start the installation process.",
			"This erases ALL the data on " + strings.TrimSpace(w.Plan.Disk+" "+w.disk.Model) + ".",
			"You cannot go back to the previous screens after this.",
		},
		yesLabel: "Continue", noLabel: "Back",
		yes: yes,
	}
}

// finishSteps marks that the user gave all the answers. The install
// configures the system when it gets to that step.
func (w *Wizard) finishSteps() {
	w.inst.readyOnce.Do(func() { close(w.inst.ready) })
	w.inst.started = true
	w.page = &progress{}
}

// start checks the plan and starts the install in a goroutine. The
// install stops before "Configure the system" until finishSteps.
func (w *Wizard) start() {
	ctx, cancel := context.WithCancel(context.Background())
	in := &install{ready: make(chan struct{}), cancel: cancel}
	w.inst = in
	e := w.Env.Engine(w.Plan.Clone())
	e.Staged = w.staged
	var logf *os.File
	if w.LogFile != "" {
		logf, _ = os.OpenFile(w.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	}
	e.Log = func(l string) {
		l = cleanLine(l)
		if logf != nil {
			logf.WriteString(l + "\n")
		}
		w.Sync(func() {
			in.log = append(in.log, l)
			if len(in.log) > 5000 {
				in.log = in.log[1000:]
			}
		})
	}
	e.Step = func(n, total int, name string) { w.Sync(func() { in.n, in.total, in.name = n, total, name }) }
	e.Ready = func(ctx context.Context) (*Plan, error) {
		select {
		case <-in.ready:
			// The profile, SSH and packages steps changed the plan of
			// the wizard: the install takes a copy of it.
			var p *Plan
			w.Sync(func() { p = w.Plan.Clone() })
			return p, p.Check()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	go func() {
		err := e.Install(ctx)
		w.Sync(func() {
			in.done, in.err = true, err
			if err != nil {
				w.page, w.overlay = &progress{}, nil
			}
		})
	}()
}

// confirm is a box with a question and two buttons.
type confirm struct {
	title             string
	lines             []string
	yesLabel, noLabel string
	yes               func()
	sel               int // 0: yes, 1: no
}

func (b *confirm) draw(w *Wizard, c *console.Canvas) {
	lines := append(slices.Clone(b.lines), "")
	x, y, bw, bh := box(c, b.title, lines, stBox)
	labels := []string{"[ " + b.yesLabel + " ]", "[ " + b.noLabel + " ]"}
	bx := x + (bw-len(labels[0])-len(labels[1])-2)/2
	for i, l := range labels {
		st := stBoxB
		if i == b.sel {
			st = stSel
		}
		bx = c.Text(bx, y+bh-2, l, st) + 2
	}
	keyHelp(c, "Left/Right", "Select", "Enter", "OK", "Esc", b.noLabel)
}

func (b *confirm) key(w *Wizard, e console.Event) {
	switch e.Key {
	case console.KeyLeft, console.KeyRight, console.KeyTab:
		b.sel = 1 - b.sel
	case console.KeyEsc:
		w.overlay = nil
	case console.KeyEnter:
		w.overlay = nil
		if b.sel == 0 {
			b.yes()
		}
	}
}

// message is a box with lines and an OK button.
type message struct {
	title string
	lines []string
	err   bool
}

// showError shows an error box.
//
//   - title: the title.
//   - err: the error.
func (w *Wizard) showError(title string, err error) {
	w.overlay = &message{title: title, lines: wrap(err.Error(), 66), err: true}
}

func (m *message) draw(w *Wizard, c *console.Canvas) {
	st := stBox
	if m.err {
		st = stBoxErr
	}
	x, y, bw, bh := box(c, m.title, append(slices.Clone(m.lines), ""), st)
	c.Text(x+(bw-8)/2, y+bh-2, "[ OK ]", stSel)
	keyHelp(c, "Enter", "OK")
}

func (m *message) key(w *Wizard, e console.Event) {
	if e.Key == console.KeyEnter || e.Key == console.KeyEsc {
		w.overlay = nil
	}
}

// menu is a box with a list of actions, for the help menu.
type menu struct {
	title string
	items []string
	acts  []func()
	sel   int
}

// newHelp returns the help menu, as the Help menu of the Ubuntu
// installer.
func newHelp(w *Wizard) *menu {
	m := &menu{title: "Help"}
	add := func(name string, f func()) { m.items, m.acts = append(m.items, name), append(m.acts, f) }
	add("About this installer", func() {
		w.overlay = &message{title: "About this installer", lines: []string{
			"D-PBX Setup " + w.Live.Version + " (" + w.Live.Channel + " channel)",
			"",
			"It installs Alpine Linux and D-PBX on a disk, or a",
			"new system with a D-PBX backup on it.",
			"",
			"The same wizard shows on this console and on SSH.",
		}}
	})
	add("Keyboard shortcuts", func() {
		w.overlay = &message{title: "Keyboard shortcuts", lines: []string{
			"Tab, Up, Down     Go to the next or previous field",
			"Left, Right, Space  Change a choice or a check box",
			"Enter             Done (or the selected button)",
			"Esc               Back",
			"F1                This help menu",
			"Alt+F2 ... F6     A log-in on another console",
		}}
	})
	add("Help on SSH access", func() {
		w.overlay = &message{title: "Help on SSH access", lines: w.Env.SSHAccess()}
	})
	if w.Shell != nil {
		add("Enter shell", func() { w.overlay = nil; w.Shell() })
	}
	if w.inst != nil {
		add("View the full log", func() { w.overlay = &logView{} })
	}
	add("Close this menu", func() { w.overlay = nil })
	return m
}

func (m *menu) draw(w *Wizard, c *console.Canvas) {
	x, y, bw, _ := box(c, m.title, m.items, stBox)
	c.Fill(x+1, y+3+m.sel, bw-2, 1, stSel)
	c.Text(x+3, y+3+m.sel, m.items[m.sel], stSel)
	keyHelp(c, "Up/Down", "Select", "Enter", "Open", "Esc", "Close")
}

func (m *menu) key(w *Wizard, e console.Event) {
	switch e.Key {
	case console.KeyUp:
		m.sel = (m.sel + len(m.items) - 1) % len(m.items)
	case console.KeyDown, console.KeyTab:
		m.sel = (m.sel + 1) % len(m.items)
	case console.KeyEsc, console.KeyF1:
		w.overlay = nil
	case console.KeyEnter:
		m.acts[m.sel]()
	}
}

// logView shows the full log of the install, with the end at the
// bottom until the user scrolls.
type logView struct {
	top    int
	follow bool
	moved  bool
}

func (l *logView) draw(w *Wizard, c *console.Canvas) {
	frame(w, c, "Full installer log")
	rows := c.H - 3
	lines := w.inst.log
	if !l.moved {
		l.top = len(lines) - rows
	}
	l.top = min(max(l.top, 0), max(len(lines)-rows, 0))
	for i := 0; i < rows && l.top+i < len(lines); i++ {
		c.Text(0, 1+i, lines[l.top+i], stBody)
	}
	keyHelp(c, "Up/Down/PgUp/PgDn", "Scroll", "End", "Follow", "Esc", "Close")
}

func (l *logView) key(w *Wizard, e console.Event) {
	page := 20
	switch e.Key {
	case console.KeyUp:
		l.top, l.moved = l.top-1, true
	case console.KeyDown:
		l.top, l.moved = l.top+1, true
	case console.KeyPgUp:
		l.top, l.moved = l.top-page, true
	case console.KeyPgDn:
		l.top, l.moved = l.top+page, true
	case console.KeyRune:
		l.moved = false // End is not a key of console.Decode; any letter follows the end
	case console.KeyEsc, console.KeyEnter:
		w.overlay = nil
	}
}

// progress is the last page: the steps of the install, the end of the
// log, and Reboot Now at the end.
type progress struct{ sel int }

func (p *progress) draw(w *Wizard, c *console.Canvas) {
	in := w.inst
	title := "Installing system"
	switch {
	case in.done && in.err != nil:
		title = "An error occurred during installation"
	case in.done:
		title = "Install complete!"
	}
	frame(w, c, title)
	y := 2
	if in.total > 0 {
		bar := (c.W - 12) * in.n / in.total
		if in.done && in.err == nil {
			bar = c.W - 12
		}
		c.Text(2, y, fmt.Sprintf("Step %d of %d: %s", in.n, in.total, in.name), stBodyB)
		c.Fill(2, y+1, c.W-12, 1, console.Style{FG: console.White, BG: console.Blue})
		c.Fill(2, y+1, bar, 1, stSel)
		y += 3
	}
	if !in.done {
		select {
		case <-in.ready:
		default:
			c.Text(2, y, "The install waits for the profile and the SSH setting.", stDim)
			y++
		}
	}
	rows := c.H - y - 5
	start := max(len(in.log)-rows, 0)
	for i, l := range in.log[start:] {
		st := stBody
		if strings.HasPrefix(l, "== ") {
			st = stBodyB
		}
		c.Text(2, y+i, l[:min(len(l), c.W-4)], st)
	}
	var buttons []string
	switch {
	case in.done && in.err != nil:
		for i, l := range wrap(in.err.Error(), c.W-4) {
			c.Text(2, c.H-5-len(wrap(in.err.Error(), c.W-4))+1+i, l, stErr)
		}
		buttons = []string{"[ View full log ]", "[ Reboot ]"}
		if w.Shell != nil {
			buttons = append(buttons, "[ Enter shell ]")
		}
	case in.done:
		buttons = []string{"[ View full log ]", "[ Reboot Now ]"}
		p.sel = max(p.sel, 1)
	default:
		buttons = []string{"[ View full log ]"}
	}
	p.sel = min(p.sel, len(buttons)-1)
	total := 0
	for _, b := range buttons {
		total += len(b) + 2
	}
	x := (c.W - total) / 2
	for i, b := range buttons {
		st := stBodyB
		if i == p.sel {
			st = stSel
		}
		x = c.Text(x, c.H-3, b, st) + 2
	}
	keyHelp(c, "Left/Right", "Select", "Enter", "OK", "F1", "Help")
}

func (p *progress) key(w *Wizard, e console.Event) {
	in := w.inst
	switch e.Key {
	case console.KeyLeft:
		p.sel = max(p.sel-1, 0)
	case console.KeyRight, console.KeyTab:
		p.sel++
	case console.KeyEnter:
		switch {
		case p.sel == 0:
			w.overlay = &logView{}
		case p.sel == 1 && in.done:
			if err := w.Env.Power(w.Plan.Shutdown != "poweroff"); err != nil {
				w.showError("Reboot", err)
			}
		case p.sel == 2 && w.Shell != nil:
			w.Shell()
		}
	}
}

// waitBox is the box of an action that takes time.
type waitBox struct{ text string }

func (b *waitBox) draw(w *Wizard, c *console.Canvas) {
	box(c, "Please wait", []string{b.text}, stBox)
	keyHelp(c)
}

func (b *waitBox) key(w *Wizard, e console.Event) {}

// async runs a slow action (network, disks) with no lock, so that the
// terminals show a wait box. Then it runs then with the lock, or shows
// the error on the page.
//
//   - text: what the action does.
//   - work: the action; it must not change the wizard.
//   - then: the change of the wizard after the action.
func (w *Wizard) async(text string, work func() error, then func()) {
	w.overlay = &waitBox{text: text}
	pg := w.page
	go func() {
		err := work()
		w.Sync(func() {
			w.overlay = nil
			if err != nil {
				if p, ok := pg.(*page); ok {
					p.err = err.Error()
				}
				return
			}
			then()
		})
	}()
}

// cleanLine makes a line of command output safe for the screen: a tab
// becomes spaces, and other control characters (a carriage return of a
// progress line, an escape sequence) are removed.
//
//   - l: the line.
func cleanLine(l string) string {
	l = strings.ReplaceAll(l, "\t", "    ")
	if i := strings.LastIndexByte(l, '\r'); i >= 0 && i < len(l)-1 {
		l = l[i+1:] // the text after the last return is what a terminal shows
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, l)
}
