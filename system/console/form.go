package console

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/service/ldapdir"
)

// The kinds of the fields of a form.
const (
	fieldText   = iota
	fieldSecret // shown as stars
	fieldToggle // on or off; Space changes it
)

// field is one line of a form.
type field struct {
	label string
	kind  int
	text  string
	on    bool
}

// form is a screen of fields: the labels on the left, the values on the
// right. Enter calls submit; other keys in actions call their action.
type form struct {
	title   string
	fields  []field
	sel     int
	bad     string // the error of the last submit, under the fields
	back    view
	submit  func(a *App, f *form)
	actions map[Key]func(a *App, f *form)
	help    []string // pairs of a key and its meaning, before the default keys
}

// draw shows the fields, with the selected field in the field style.
func (f *form) draw(a *App, c *Canvas) {
	left := 30
	frame(c, f.title, left)
	for i, fl := range f.fields {
		y := 3 + i
		if y >= c.H-4 {
			break
		}
		st := stBody
		if i == f.sel {
			st = stSel
			c.Fill(1, y, left-2, 1, st)
		}
		c.Text(2, y, fl.label, st)
		val := fl.text
		switch fl.kind {
		case fieldSecret:
			val = strings.Repeat("*", len(fl.text))
		case fieldToggle:
			val = "[ ] off"
			if fl.on {
				val = "[x] on"
			}
		}
		w := c.W - left - 4
		if len(val) > w { // show the end, where the cursor is
			val = val[len(val)-w:]
		}
		vs := stBody
		if i == f.sel {
			vs = stField
			c.Fill(left+2, y, w, 1, vs)
		}
		c.Text(left+2, y, val, vs)
	}
	if f.bad != "" {
		c.Text(left+2, c.H-3, f.bad[:min(len(f.bad), c.W-left-4)], Style{FG: Red, BG: Black, Bold: true})
	}
	keys(c, append(f.help, "Up/Down", "Field", "Space", "On/Off", "Enter", "Save", "Esc", "Back")...)
}

// key moves between the fields, edits them, and runs the actions.
func (f *form) key(a *App, e Event) {
	fl := &f.fields[f.sel]
	if act, ok := f.actions[e.Key]; ok {
		act(a, f)
		return
	}
	switch e.Key {
	case KeyUp:
		f.sel = (f.sel + len(f.fields) - 1) % len(f.fields)
	case KeyDown, KeyTab:
		f.sel = (f.sel + 1) % len(f.fields)
	case KeyLeft, KeyRight:
		if fl.kind == fieldToggle {
			fl.on = !fl.on
		}
	case KeyRune:
		switch {
		case fl.kind == fieldToggle && e.Rune == ' ':
			fl.on = !fl.on
		case fl.kind != fieldToggle && len(fl.text) < 512:
			fl.text += string(e.Rune)
		}
	case KeyBackspace:
		if fl.kind != fieldToggle && fl.text != "" {
			_, n := lastRune(fl.text)
			fl.text = fl.text[:len(fl.text)-n]
		}
	case KeyEsc:
		a.view = f.back
	case KeyEnter:
		f.submit(a, f)
	}
}

// lastRune returns the last rune of a string and its length in bytes.
//
//   - s: the string; not empty.
func lastRune(s string) (rune, int) {
	r := []rune(s)
	last := r[len(r)-1]
	return last, len(string(last))
}

// DirectorySetting reads, tests and saves the "ldap" object of the
// configuration file. cmd/dpbx implements it.
type DirectorySetting interface {
	// Load returns the setting, and false if the file has none.
	Load() (ldapdir.Config, bool, error)
	// Test reads the users with a setting and returns a short result.
	Test(ctx context.Context, c ldapdir.Config) (string, error)
	// Save writes the setting, or removes it when on is false.
	Save(c ldapdir.Config, on bool) error
}

// The fields of the directory form, in order.
const (
	dirOn = iota
	dirURL
	dirStartTLS
	dirCA
	dirBindDN
	dirBindPW
	dirBaseDN
	dirFilter
	dirLogin
	dirNumber
	dirDigits
	dirAdmin
	dirVoicemail
)

// newDirForm returns the Configure Directory (LDAP) form with the
// current setting. A setting it cannot read shows as an error box.
//
//   - a: the console.
//   - back: the view on Esc.
func newDirForm(a *App, back view) view {
	c, on, err := a.cfg.Directory.Load()
	if err != nil {
		return message{title: "Error", text: err.Error(), back: back, err: true}
	}
	digits := ""
	if c.ExtensionDigits > 0 {
		digits = strconv.Itoa(c.ExtensionDigits)
	}
	f := &form{
		title: "Configure Directory (LDAP)",
		back:  back,
		fields: []field{
			{label: "Use a directory", kind: fieldToggle, on: on},
			{label: "Server URL", text: c.URL},
			{label: "StartTLS", kind: fieldToggle, on: c.StartTLS},
			{label: "CA file (PEM)", text: c.CA},
			{label: "Bind DN", text: c.BindDN},
			{label: "Bind password", kind: fieldSecret, text: c.BindPassword},
			{label: "Base DN", text: c.BaseDN},
			{label: "Filter", text: c.Filter},
			{label: "Login attribute", text: c.LoginAttribute},
			{label: "Number attribute", text: c.NumberAttribute},
			{label: "Extension digits", text: digits},
			{label: "Admin group DN", text: c.AdminGroup},
			{label: "Voicemail boxes", kind: fieldToggle, on: c.Voicemail},
		},
		help: []string{"F4", "Test"},
	}
	// The settings that the form does not show stay as they are.
	keep := c
	read := func(f *form) (ldapdir.Config, error) {
		v := keep
		t := func(i int) string { return strings.TrimSpace(f.fields[i].text) }
		v.URL, v.StartTLS, v.CA = t(dirURL), f.fields[dirStartTLS].on, t(dirCA)
		v.BindDN, v.BindPassword, v.BaseDN = t(dirBindDN), f.fields[dirBindPW].text, t(dirBaseDN)
		v.Filter, v.LoginAttribute, v.NumberAttribute = t(dirFilter), t(dirLogin), t(dirNumber)
		v.AdminGroup, v.Voicemail = t(dirAdmin), f.fields[dirVoicemail].on
		v.ExtensionDigits = 0
		if d := t(dirDigits); d != "" {
			n, err := strconv.Atoi(d)
			if err != nil || n < 0 {
				return v, fmt.Errorf("extension digits must be a number, 0 or more")
			}
			v.ExtensionDigits = n
		}
		if _, err := ldapdir.New(v); err != nil {
			return v, err
		}
		return v, nil
	}
	f.actions = map[Key]func(*App, *form){
		KeyF4: func(a *App, f *form) {
			v, err := read(f)
			if err != nil {
				f.bad = err.Error()
				return
			}
			f.bad = ""
			a.wait("Reading the users of the directory...")
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			res, err := a.cfg.Directory.Test(ctx, v)
			if err != nil {
				a.view = message{title: "Test failed", text: err.Error(), back: f, err: true}
				return
			}
			a.view = message{title: "Test", text: res, back: f}
		},
	}
	f.submit = func(a *App, f *form) {
		on := f.fields[dirOn].on
		v, err := read(f)
		if err != nil && on {
			f.bad = err.Error()
			return
		}
		f.bad = ""
		text := "Save the directory setting and restart D-PBX?"
		if !on {
			text = "Turn the directory off and restart D-PBX?"
		}
		a.view = confirm{title: "Configure Directory (LDAP)", text: text, back: f, yes: func() {
			a.do("Saving and restarting D-PBX", "The directory setting is saved.", back, func() error {
				if err := a.cfg.Directory.Save(v, on); err != nil {
					return err
				}
				return a.sys.Restart()
			})
		}}
	}
	return f
}

// newTagForm makes the form of the asset tag. Enter saves the tag; D-PBX
// does not restart, because only the console shows it.
//
//   - a: the console.
//   - back: the view after Esc or after the save.
func newTagForm(a *App, back view) view {
	f := &form{
		title:  "Configure Asset Tag",
		back:   back,
		fields: []field{{label: "Asset tag", text: a.cfg.AssetTag}},
	}
	f.submit = func(a *App, f *form) {
		tag := strings.TrimSpace(f.fields[0].text)
		if len(tag) > 64 {
			f.bad = "the asset tag must be 64 characters or less"
			return
		}
		a.do("Saving the asset tag", "The asset tag is saved.", back, func() error {
			if err := a.cfg.SaveAssetTag(tag); err != nil {
				return err
			}
			a.cfg.AssetTag = tag
			return nil
		})
	}
	return f
}
