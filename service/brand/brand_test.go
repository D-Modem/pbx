package brand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	dir := t.TempDir()
	logo := filepath.Join(dir, "logo.png")
	if err := os.WriteFile(logo, []byte("\x89PNG"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := []Config{
		{Look: Look{Colors: Colors{Accent: "red; } body { display: none"}}},
		{Look: Look{Layout: "fancy"}},
		{Look: Look{Logo: filepath.Join(dir, "logo.exe")}},
		{Look: Look{Logo: filepath.Join(dir, "none.png")}},
		{Sites: map[string]Look{"a/b": {}}},
		{Email: map[string]EmailTemplate{"sms": {}}},
		{Email: map[string]EmailTemplate{"voicemail": {Subject: "{{.From"}}},
	}
	for i, c := range bad {
		if c.Validate() == nil {
			t.Errorf("%d: no error", i)
		}
	}
	ok := Config{Look: Look{Name: "Acme", Logo: logo, Colors: Colors{Accent: "#0a5", Background: "#101820"}, Layout: "centered"},
		Sites: map[string]Look{"pbx.beta.example": {Name: "Beta", Colors: Colors{Accent: "#ff8800"}}},
		Email: map[string]EmailTemplate{"voicemail": {Subject: "{{.Name}}: voicemail from {{.From}}"}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestFor(t *testing.T) {
	var none *Brand
	if l := none.For("x"); l.Name != DefaultName || l.Layout != "default" {
		t.Errorf("nil brand: %+v", l)
	}
	b := New(Config{Look: Look{Name: "Acme", Colors: Colors{Accent: "#0a5", Text: "#eee"}},
		Sites: map[string]Look{"pbx.beta.example": {Name: "Beta", Colors: Colors{Accent: "#ff8800"}, Layout: "wide"}}})
	l := b.For("PBX.beta.example:8443")
	if l.Name != "Beta" || l.Colors.Accent != "#ff8800" || l.Colors.Text != "#eee" || l.Layout != "wide" {
		t.Errorf("site: %+v", l)
	}
	if l := b.For("other.example"); l.Name != "Acme" || l.Colors.Accent != "#0a5" {
		t.Errorf("main: %+v", l)
	}
	css := CSS(l)
	if !strings.Contains(css, "--accent: #ff8800;") || !strings.Contains(css, "--text: #eee;") || strings.Contains(css, "--bg") {
		t.Errorf("css %q", css)
	}
}

func TestInjectFooter(t *testing.T) {
	page := InjectFooter([]byte("<html><body><p>hi</p></body></html>"))
	if !strings.Contains(string(page), `<p>hi</p><footer class="powered-by">`) || !strings.HasSuffix(string(page), "</footer></body></html>") {
		t.Errorf("%s", page)
	}
	if !strings.Contains(string(InjectFooter([]byte("<p>no body</p>"))), FooterText) {
		t.Error("no footer without </body>")
	}
}

func TestMail(t *testing.T) {
	b := New(Config{Look: Look{Name: "Acme"}, Email: map[string]EmailTemplate{
		"voicemail": {Subject: "{{.Name}}: voicemail from {{.From}}", Text: "{{.Text}}\nCall {{.Missing}}us."},
		"fax":       {Text: "{{.Broken"}}})
	s, txt := b.Mail("voicemail", map[string]string{"From": "Ann"}, "std", "body")
	if s != "Acme: voicemail from Ann" || txt != "body\nCall us." {
		t.Errorf("%q %q", s, txt)
	}
	if s, txt := b.Mail("fax", nil, "std", "body"); s != "std" || txt != "body" {
		t.Errorf("fax %q %q", s, txt)
	}
	var none *Brand
	if s, _ := none.Mail("voicemail", nil, "std", "body"); s != "std" {
		t.Error(s)
	}
}
