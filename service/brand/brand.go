// Package brand is the look of the web pages and the emails of a site:
// the name, the logo, the icon, the colors, the log-in text, the
// layout and the email texts. Each site (a host name) can have its own
// look.
//
// The footer "Powered by D-Modem / D-PBX" is not part of the look. The
// servers add it after the page template runs (InjectFooter), and no
// setting changes or removes it.
package brand

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	ttemplate "text/template"
)

// DefaultName is the name of a site with no name.
const DefaultName = "D-PBX"

// The footer of each page. No setting changes it.
const (
	FooterText = "Powered by D-Modem / D-PBX"
	FooterURL  = "https://github.com/D-Modem"
)

// footerHTML is the footer that InjectFooter adds.
var footerHTML = []byte(`<footer class="powered-by"><a href="` + FooterURL + `" rel="noopener">Powered by D-Modem / D-PBX</a></footer>`)

// Layouts are the layouts of the user portal and of the call-me form.
var Layouts = []string{"default", "centered", "wide"}

// maxImage is the largest logo or icon file.
const maxImage = 512 << 10

// Colors are the colors of a look, as #rgb or #rrggbb. Empty keeps the
// color of the theme.
type Colors struct {
	Accent     string `json:"accent"`     // links, buttons and the line under the header
	Background string `json:"background"` // the page
	Panel      string `json:"panel"`      // the header, tables and forms
	Text       string `json:"text"`       // the text
}

// Look is the look of one site.
type Look struct {
	Name      string `json:"name"`       // the name in the header and the title; default "D-PBX"
	Logo      string `json:"logo"`       // a PNG, JPEG, GIF, WebP or SVG file of the logo; empty for none
	Favicon   string `json:"favicon"`    // a PNG, ICO or SVG file of the icon; empty for none
	Colors    Colors `json:"colors"`     // the colors
	LoginText string `json:"login_text"` // text on the log-in pages, for example a notice; empty for none
	Layout    string `json:"layout"`     // "default", "centered" or "wide"
}

// EmailTemplate replaces the subject and the text of one kind of email.
// Both are Go text templates with the fields of the email, and
// {{.Subject}} and {{.Text}} for the standard texts. Empty keeps the
// standard text.
type EmailTemplate struct {
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// EmailKinds are the kinds of email that a template can change.
var EmailKinds = []string{"voicemail", "fax", "report", "alarm"}

// Config is the "branding" object of the configuration.
type Config struct {
	Look
	// Sites change the look for each host name of the web GUI, for
	// example "pbx.acme.example". A field that a site leaves empty
	// comes from the main look.
	Sites map[string]Look `json:"sites"`
	// Email replaces the texts of the emails, by kind.
	Email map[string]EmailTemplate `json:"email"`
}

// colorRE is a color of a look.
var colorRE = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// imageTypes are the file types of the logo and the icon.
var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".svg": "image/svg+xml", ".ico": "image/x-icon"}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if err := c.Look.validate("branding"); err != nil {
		return err
	}
	for host, l := range c.Sites {
		if host == "" || strings.ContainsAny(host, "/ ") {
			return fmt.Errorf("branding: site %q is not a host name", host)
		}
		if err := l.validate("branding: site " + host); err != nil {
			return err
		}
	}
	for kind, t := range c.Email {
		if !contains(EmailKinds, kind) {
			return fmt.Errorf("branding: email %q is not one of %s", kind, strings.Join(EmailKinds, ", "))
		}
		for _, s := range []string{t.Subject, t.Text} {
			if _, err := ttemplate.New(kind).Parse(s); err != nil {
				return fmt.Errorf("branding: email %s: %w", kind, err)
			}
		}
	}
	return nil
}

// validate checks the colors, the layout and the files of a look.
func (l Look) validate(where string) error {
	for _, c := range []string{l.Colors.Accent, l.Colors.Background, l.Colors.Panel, l.Colors.Text} {
		if c != "" && !colorRE.MatchString(c) {
			return fmt.Errorf("%s: color %q is not #rgb or #rrggbb", where, c)
		}
	}
	if l.Layout != "" && !contains(Layouts, l.Layout) {
		return fmt.Errorf("%s: layout %q is not one of %s", where, l.Layout, strings.Join(Layouts, ", "))
	}
	for _, f := range []string{l.Logo, l.Favicon} {
		if f == "" {
			continue
		}
		if _, ok := imageTypes[strings.ToLower(filepath.Ext(f))]; !ok {
			return fmt.Errorf("%s: %s is not a PNG, JPEG, GIF, WebP, SVG or ICO file", where, f)
		}
		st, err := os.Stat(f)
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if st.Size() > maxImage {
			return fmt.Errorf("%s: %s is larger than 512 KiB", where, f)
		}
	}
	return nil
}

// contains tells if a list has a value.
func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// Image is a logo or an icon in memory.
type Image struct {
	Data []byte
	Type string // the MIME type
}

// Brand gives the look of each site. A nil *Brand gives the standard
// look.
type Brand struct {
	cfg    Config
	mu     sync.Mutex
	images map[string]Image // by file name
}

// New returns the brand of a configuration that passed Validate.
func New(cfg Config) *Brand { return &Brand{cfg: cfg, images: map[string]Image{}} }

// For returns the look of a host: the look of its site over the main
// look, with the defaults. The port of the host does not count.
func (b *Brand) For(host string) Look {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	var l Look
	if b != nil {
		l = b.cfg.Look
		if s, ok := b.cfg.Sites[strings.ToLower(host)]; ok {
			l = merge(l, s)
		}
	}
	if l.Name == "" {
		l.Name = DefaultName
	}
	if l.Layout == "" {
		l.Layout = "default"
	}
	return l
}

// merge returns base with the fields that over sets.
func merge(base, over Look) Look {
	pick := func(a, b string) string {
		if b != "" {
			return b
		}
		return a
	}
	base.Name, base.Logo, base.Favicon = pick(base.Name, over.Name), pick(base.Logo, over.Logo), pick(base.Favicon, over.Favicon)
	base.LoginText, base.Layout = pick(base.LoginText, over.LoginText), pick(base.Layout, over.Layout)
	c, o := &base.Colors, over.Colors
	c.Accent, c.Background, c.Panel, c.Text = pick(c.Accent, o.Accent), pick(c.Background, o.Background), pick(c.Panel, o.Panel), pick(c.Text, o.Text)
	return base
}

// Image reads a logo or an icon file once and keeps it in memory.
//
//   - file: the Logo or the Favicon of a look.
func (b *Brand) Image(file string) (Image, error) {
	if b == nil || file == "" {
		return Image{}, os.ErrNotExist
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if img, ok := b.images[file]; ok {
		return img, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return Image{}, err
	}
	if len(data) > maxImage {
		return Image{}, errors.New("brand: the image is too large")
	}
	img := Image{Data: data, Type: imageTypes[strings.ToLower(filepath.Ext(file))]}
	b.images[file] = img
	return img, nil
}

// CSS returns the style sheet of the colors of a look: CSS variables
// over the theme. The colors passed Validate, so they are safe in CSS.
func CSS(l Look) string {
	var sb strings.Builder
	sb.WriteString(":root {")
	for _, v := range []struct{ name, value string }{
		{"--accent", l.Colors.Accent}, {"--bg", l.Colors.Background}, {"--panel", l.Colors.Panel}, {"--text", l.Colors.Text},
	} {
		if colorRE.MatchString(v.value) {
			fmt.Fprintf(&sb, " %s: %s;", v.name, v.value)
		}
	}
	sb.WriteString(" }\n")
	return sb.String()
}

// InjectFooter adds the footer "Powered by D-Modem / D-PBX" to a page:
// before the last </body>, or at the end.
func InjectFooter(page []byte) []byte {
	i := bytes.LastIndex(page, []byte("</body>"))
	if i < 0 {
		return append(page, footerHTML...)
	}
	out := make([]byte, 0, len(page)+len(footerHTML))
	out = append(out, page[:i]...)
	out = append(out, footerHTML...)
	return append(out, page[i:]...)
}

// FooterHTML returns the footer, for a page that does not use
// InjectFooter.
func FooterHTML() template.HTML { return template.HTML(footerHTML) } //nolint:gosec // a constant

// Mail returns the subject and the text of an email of a kind, from the
// template of the kind. With no template, or an error, it returns the
// standard texts. It is safe on a nil *Brand.
//
//   - kind: one of EmailKinds.
//   - fields: the fields of the email for the template.
//   - subject, text: the standard texts.
func (b *Brand) Mail(kind string, fields map[string]string, subject, text string) (string, string) {
	if b == nil {
		return subject, text
	}
	t, ok := b.cfg.Email[kind]
	if !ok {
		return subject, text
	}
	data := map[string]string{"Subject": subject, "Text": text, "Name": b.For("").Name}
	for k, v := range fields {
		data[k] = v
	}
	run := func(src, std string) string {
		if src == "" {
			return std
		}
		tpl, err := ttemplate.New(kind).Option("missingkey=zero").Parse(src)
		if err != nil {
			return std
		}
		var sb strings.Builder
		if err := tpl.Execute(&sb, data); err != nil {
			return std
		}
		return sb.String()
	}
	return run(t.Subject, subject), run(t.Text, text)
}
