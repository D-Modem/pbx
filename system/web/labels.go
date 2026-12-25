package web

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/D-Modem/pbx/service/keylabels"
	"github.com/D-Modem/pbx/system/store"
)

// KeyLabelsConfig is the "key_labels" object of the GUI configuration:
// the templates and the default brand of the key labels page.
type KeyLabelsConfig struct {
	// Templates is a folder of more templates (*.json). A file there
	// replaces a built-in template with the same name. Empty: only the
	// built-in templates.
	Templates string `json:"templates"`
	Brand     string `json:"brand"` // the default company name
	Color     string `json:"color"` // the default brand colour, "#rrggbb"
	Logo      string `json:"logo"`  // a PNG, JPEG or GIF file: the default logo
}

// keyLabels is the loaded catalog and the default brand.
type keyLabels struct {
	catalog *keylabels.Catalog
	brand   keylabels.Brand
}

// loadKeyLabels loads the templates and the default logo.
func loadKeyLabels(cfg KeyLabelsConfig) (*keyLabels, error) {
	c, err := keylabels.Load(cfg.Templates)
	if err != nil {
		return nil, fmt.Errorf("web: key_labels: %w", err)
	}
	kl := &keyLabels{catalog: c, brand: keylabels.Brand{Name: cfg.Brand}}
	if kl.brand.Color, err = keylabels.ParseColor(cfg.Color); err != nil {
		return nil, fmt.Errorf("web: key_labels: %w", err)
	}
	if cfg.Logo != "" {
		b, err := os.ReadFile(cfg.Logo)
		if err == nil {
			kl.brand.Logo, err = keylabels.DecodeLogo(b)
		}
		if err != nil {
			return nil, fmt.Errorf("web: key_labels: logo: %w", err)
		}
	}
	return kl, nil
}

// labelRoutes registers the key labels page.
func (s *Server) labelRoutes() {
	s.mux.HandleFunc("GET /labels", s.auth(s.labelsPage))
	s.mux.HandleFunc("POST /labels", s.auth(s.labelsPDF))
}

// vendorGroup is the templates of one vendor, for the select list.
type vendorGroup struct {
	Vendor    string
	Templates []*keylabels.Template
}

// labelsView is the data of the key labels page.
type labelsView struct {
	Vendors   []vendorGroup
	Template  *keylabels.Template // the selected template
	Papers    []keylabels.Paper
	Paper     string // the selected paper name, or a custom size
	Landscape bool
	Copies    int
	Keys      string // the labels: one key on each line, "|" between lines
	Brand     string
	Color     string // "#rrggbb"
	HasLogo   bool   // the configuration has a default logo
	Device    string // the device that the keys came from, for the hint
}

// labelsPage shows the form of the key labels. "template" selects a
// template; "device" fills the labels from the lines of a device and
// selects the template of its profile.
func (s *Server) labelsPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	v := s.newLabelsView(q.Get("template"))
	p := page{Title: "Key labels"}
	if id, err := strconv.ParseInt(q.Get("device"), 10, 64); err == nil {
		if err := s.fillFromDevice(r, &v, id); err != nil {
			p.Error = err.Error()
		}
	}
	p.Item = v
	s.render(w, r, "labels", p)
}

// newLabelsView returns the form with the default values.
//
//   - name: the selected template; "" or unknown for the first one.
func (s *Server) newLabelsView(name string) labelsView {
	kl := s.labels
	v := labelsView{Papers: keylabels.Papers, Paper: "letter", Copies: 1, Brand: kl.brand.Name,
		Color: colorHex(kl.brand.Color), HasLogo: kl.brand.Logo != nil}
	for _, t := range kl.catalog.Templates() {
		if n := len(v.Vendors); n == 0 || v.Vendors[n-1].Vendor != t.Vendor {
			v.Vendors = append(v.Vendors, vendorGroup{Vendor: t.Vendor})
		}
		g := &v.Vendors[len(v.Vendors)-1]
		g.Templates = append(g.Templates, t)
	}
	if v.Template = kl.catalog.Template(name); v.Template == nil && len(kl.catalog.Names()) > 0 {
		v.Template = kl.catalog.Template(kl.catalog.Names()[0])
	}
	return v
}

// fillFromDevice puts the labels of a provisioned device in the form
// and selects the template of its profile, if there is one.
//
// Key N gets the name and the number of the extension on line N. The
// device setting "label.N" replaces the label of key N, for example
// "label.13=Reception|200" for a speed dial key.
func (s *Server) fillFromDevice(r *http.Request, v *labelsView, id int64) error {
	ctx := r.Context()
	dev, err := s.deps.Store.GetDevice(ctx, s.deps.Tenant, id)
	if err != nil {
		return fmt.Errorf("the device was not found: %w", err)
	}
	lines, err := s.deps.Store.DeviceLines(ctx, id)
	if err != nil {
		return err
	}
	v.Device = dev.Name
	if v.Device == "" {
		v.Device = dev.MAC
	}
	if r.URL.Query().Get("template") == "" {
		if name := s.labels.catalog.ForDevice(dev.Profile, dev.Model); name != "" {
			v.Template = s.labels.catalog.Template(name)
		}
	}
	v.Keys = deviceKeys(dev, lines)
	return nil
}

// deviceKeys returns the labels of a device in the text format of
// keylabels.ParseKeys.
func deviceKeys(dev store.Device, lines []store.DeviceLine) string {
	labels := map[int]string{}
	for _, l := range lines {
		e := l.Extension
		switch {
		case e.Name != "" && e.Name != e.Number:
			labels[l.Port] = e.Name + "|" + e.Number
		default:
			labels[l.Port] = e.Number
		}
	}
	for k, val := range dev.Settings {
		if n, err := strconv.Atoi(strings.TrimPrefix(k, "label.")); err == nil && strings.HasPrefix(k, "label.") && n >= 1 && n <= 1000 {
			labels[n] = val
		}
	}
	keys := make([]int, 0, len(labels))
	for n := range labels {
		keys = append(keys, n)
	}
	sort.Ints(keys)
	var b strings.Builder
	for i := 1; len(keys) > 0 && i <= keys[len(keys)-1]; i++ {
		b.WriteString(strings.ReplaceAll(labels[i], "\n", " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// The limits of the labels form.
const (
	maxLabelsForm = 4 << 20 // the largest form, with the logo
	maxLabelsText = 64 << 10
)

// labelsPDF reads the form and sends the PDF. A form error shows the
// form again with the error.
func (s *Server) labelsPDF(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLabelsForm)
	f := r.PostFormValue // also parses the multipart form
	v := s.newLabelsView(f("template"))
	v.Paper, v.Landscape, v.Keys, v.Brand, v.Color = f("paper"), f("landscape") != "", f("keys"), f("brand"), f("color")
	if f("paper") == "custom" {
		v.Paper = f("custom")
	}
	v.Copies, _ = strconv.Atoi(f("copies"))
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	pdf, err := s.makeLabels(r, v)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, r, "labels", page{Title: "Key labels", Error: err.Error(), Item: v})
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="key-labels-`+v.Template.Name+`.pdf"`)
	_, _ = w.Write(pdf)
}

// makeLabels renders the PDF of the form.
func (s *Server) makeLabels(r *http.Request, v labelsView) ([]byte, error) {
	if v.Template == nil || v.Template.Name != r.PostFormValue("template") {
		return nil, fmt.Errorf("select a phone")
	}
	if len(v.Keys) > maxLabelsText {
		return nil, fmt.Errorf("the labels are longer than %d KiB", maxLabelsText>>10)
	}
	paper, err := keylabels.ParsePaper(v.Paper, v.Landscape)
	if err != nil {
		return nil, err
	}
	brand := keylabels.Brand{Name: strings.TrimSpace(v.Brand), Logo: s.labels.brand.Logo}
	if brand.Color, err = keylabels.ParseColor(v.Color); err != nil {
		return nil, err
	}
	if r.PostFormValue("no_logo") != "" {
		brand.Logo = nil
	}
	if r.MultipartForm != nil {
		if fh := r.MultipartForm.File["logo"]; len(fh) > 0 && fh[0].Size > 0 {
			file, err := fh[0].Open()
			if err != nil {
				return nil, err
			}
			b, err := io.ReadAll(file)
			file.Close()
			if err != nil {
				return nil, err
			}
			if brand.Logo, err = keylabels.DecodeLogo(b); err != nil {
				return nil, err
			}
		}
	}
	var buf bytes.Buffer
	opt := keylabels.Options{Paper: paper, Copies: max(v.Copies, 1), Brand: &brand}
	if err := keylabels.Render(&buf, v.Template, keylabels.ParseKeys(v.Keys), opt); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// colorHex returns a colour as "#rrggbb".
func colorHex(c keylabels.RGB) string {
	return fmt.Sprintf("#%02x%02x%02x", int(c.R*255+0.5), int(c.G*255+0.5), int(c.B*255+0.5))
}

// CustomPaper returns the paper of the form if it is not a named size,
// or "".
func (v labelsView) CustomPaper() string {
	for _, p := range v.Papers {
		if p.Name == v.Paper {
			return ""
		}
	}
	return v.Paper
}
