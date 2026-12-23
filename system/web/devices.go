package web

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/service/provision"
	"github.com/D-Modem/pbx/system/store"
)

// Provisioner is what the devices pages use from the provisioning
// server (package provision).
type Provisioner interface {
	// Profiles returns the profiles that devices can use.
	Profiles() []provision.Manifest
	// URLs returns the provisioning URLs of a device.
	URLs(dev store.Device) []string
	// CanResync tells if D-PBX can make the device fetch its files.
	CanResync(dev store.Device) bool
	// Preview renders the files of a device; reveal shows the secrets.
	Preview(dev store.Device, lines []store.DeviceLine, reveal bool) ([]provision.File, error)
	// Resync makes the device fetch its files, or pushes them.
	Resync(ctx context.Context, dev store.Device) error
}

// deviceNotices are the notices of the devices pages.
var deviceNotices = map[string]string{
	"saved":      "The device is saved.",
	"deleted":    "The device is deleted.",
	"forgotten":  "The unknown device is removed from the list.",
	"resync":     "The device got the command to fetch its files.",
	"token":      "The token is changed. Set the new URL in the device: the old URL does not work now.",
	"extensions": "The extensions are made and set on the empty lines.",
}

// deviceRoutes registers the devices pages, if D-PBX has a provisioning
// server.
func (s *Server) deviceRoutes() {
	if s.deps.Provision == nil {
		return
	}
	s.mux.HandleFunc("GET /devices", s.auth(s.deviceList))
	s.mux.HandleFunc("GET /devices/new", s.auth(s.deviceNew))
	s.mux.HandleFunc("POST /devices", s.auth(s.deviceAdd))
	s.mux.HandleFunc("POST /devices/pending/delete", s.auth(s.pendingDelete))
	s.mux.HandleFunc("GET /devices/{id}", s.auth(s.devicePage))
	s.mux.HandleFunc("POST /devices/{id}", s.auth(s.deviceSave))
	s.mux.HandleFunc("POST /devices/{id}/delete", s.auth(s.deviceDelete))
	s.mux.HandleFunc("GET /devices/{id}/files/{n}", s.auth(s.deviceFile))
	s.mux.HandleFunc("POST /devices/{id}/resync", s.auth(s.deviceResync))
	s.mux.HandleFunc("POST /devices/{id}/token", s.auth(s.deviceToken))
	s.mux.HandleFunc("POST /devices/{id}/extensions", s.auth(s.deviceExtensions))
}

// profile returns the profile with a name, or nil if there is none.
func (s *Server) profile(name string) *provision.Manifest {
	profiles := s.deps.Provision.Profiles()
	if i := slices.IndexFunc(profiles, func(m provision.Manifest) bool { return m.Name == name }); i >= 0 {
		return &profiles[i]
	}
	return nil
}

// deviceListView is the data of the devices page.
type deviceListView struct {
	Devices  []store.Device
	Pending  []store.PendingDevice
	Profiles []provision.Manifest
}

// deviceList shows the devices and the unknown devices that asked for a
// file.
func (s *Server) deviceList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := page{Title: "Devices", Notice: deviceNotices[r.URL.Query().Get("done")], Error: r.URL.Query().Get("error")}
	v := deviceListView{Profiles: s.deps.Provision.Profiles()}
	var err1, err2 error
	v.Devices, err1 = s.deps.Store.ListDevices(ctx, s.deps.Tenant)
	v.Pending, err2 = s.deps.Store.ListPending(ctx)
	if err := errors.Join(err1, err2); err != nil {
		p.Error = err.Error()
	}
	p.Items = v
	s.render(w, r, "devices", p)
}

// settingView is a setting of a device or a line, with its value.
type settingView struct {
	Key, Label, Default, Value string
}

// portView is one line of a device on its page.
type portView struct {
	Label     string // for example "Handset 1"
	Port      int
	Extension int64 // the extension id; 0 for none
	Settings  []settingView
}

// deviceView is the data of the page of one device.
type deviceView struct {
	Device     store.Device
	Profiles   []provision.Manifest
	Profile    *provision.Manifest // the profile of the device; nil if unknown or new
	Ports      []portView
	Settings   []settingView // the settings of the profile
	Extra      string        // the other settings, as KEY=VALUE lines
	Extensions []store.Extension
	URLs       []string
	Files      []string // the names of the files, for the preview links
	CanResync  bool
	Reveal     bool // show the admin password
}

// newDeviceView makes the data of a device page.
//
//   - dev: the device; a new device has ID 0.
//   - lines: its lines; nil for a new device.
func (s *Server) newDeviceView(ctx context.Context, dev store.Device, lines []store.DeviceLine) (deviceView, error) {
	prov := s.deps.Provision
	v := deviceView{Device: dev, Profiles: prov.Profiles(), Profile: s.profile(dev.Profile)}
	if dev.ID == 0 || v.Profile == nil {
		return v, nil
	}
	var err error
	if v.Extensions, err = s.deps.Store.ListExtensions(ctx, s.deps.Tenant); err != nil {
		return v, err
	}
	// The settings of the profile, then the others in the text box.
	known := map[string]bool{}
	for _, st := range v.Profile.Settings {
		known[st.Key] = true
		v.Settings = append(v.Settings, settingView{st.Key, st.Label, st.Default, dev.Settings[st.Key]})
	}
	var extra []string
	for k, val := range dev.Settings {
		if !known[k] {
			extra = append(extra, k+"="+val)
		}
	}
	slices.Sort(extra)
	v.Extra = strings.Join(extra, "\n")
	// One row for each line of the profile.
	for port := 1; port <= v.Profile.Lines.Count; port++ {
		pv := portView{Port: port, Label: fmt.Sprintf("%s %d", upperFirst(v.Profile.Lines.Kind), port)}
		var ls map[string]string
		if i := slices.IndexFunc(lines, func(l store.DeviceLine) bool { return l.Port == port }); i >= 0 {
			pv.Extension, ls = lines[i].Extension.ID, lines[i].Settings
		}
		for _, k := range v.Profile.Lines.Settings {
			pv.Settings = append(pv.Settings, settingView{Key: k, Label: pv.Label + " " + strings.ToUpper(k), Value: ls[k]})
		}
		v.Ports = append(v.Ports, pv)
	}
	v.URLs, v.CanResync = prov.URLs(dev), prov.CanResync(dev)
	files, err := prov.Preview(dev, lines, false)
	if err != nil {
		return v, fmt.Errorf("the files cannot be made: %w", err)
	}
	for _, f := range files {
		v.Files = append(v.Files, f.Name)
	}
	return v, nil
}

// showDevice renders the page of a device. An error of the view goes to
// the page; the page still shows.
func (s *Server) showDevice(w http.ResponseWriter, r *http.Request, p page, dev store.Device, lines []store.DeviceLine) {
	v, err := s.newDeviceView(r.Context(), dev, lines)
	if err != nil && p.Error == "" {
		p.Error = err.Error()
	}
	v.Reveal = r.URL.Query().Get("reveal") == "1"
	p.Title, p.Item, p.New = "Devices", v, dev.ID == 0
	s.render(w, r, "device", p)
}

// deviceNew shows the form of a new device. "mac" and "profile" fill
// the form, for example to adopt an unknown device.
func (s *Server) deviceNew(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.showDevice(w, r, page{}, store.Device{MAC: q.Get("mac"), Profile: q.Get("profile"), Enabled: true}, nil)
}

// deviceAdd adds a device, then shows its page for the lines and the
// settings.
func (s *Server) deviceAdd(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dev, err := parseDevice(r, nil)
	if err == nil {
		dev.ID, err = s.deps.Store.AddDevice(ctx, s.deps.Tenant, dev)
	}
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		s.showDevice(w, r, page{Error: err.Error()}, store.Device{MAC: dev.MAC, Profile: dev.Profile, Name: dev.Name, Enabled: dev.Enabled}, nil)
		return
	}
	// An adopted device is no longer unknown.
	if err := s.deps.Store.DeletePending(ctx, dev.MAC); err != nil {
		s.deps.Log.Warn("web: remove the unknown device", "mac", dev.MAC, "err", err)
	}
	http.Redirect(w, r, "/devices/"+strconv.FormatInt(dev.ID, 10)+"?done=saved", http.StatusSeeOther)
}

// loadDevice returns the device of the request path and its lines. If it
// is not found, it writes a 404 and returns false.
func (s *Server) loadDevice(w http.ResponseWriter, r *http.Request) (store.Device, []store.DeviceLine, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var dev store.Device
	if err == nil {
		dev, err = s.deps.Store.GetDevice(r.Context(), s.deps.Tenant, id)
	}
	var lines []store.DeviceLine
	if err == nil {
		lines, err = s.deps.Store.DeviceLines(r.Context(), id)
	}
	if err != nil {
		http.NotFound(w, r)
		return dev, nil, false
	}
	return dev, lines, true
}

// devicePage shows a device with its lines, settings, URLs and files.
func (s *Server) devicePage(w http.ResponseWriter, r *http.Request) {
	if dev, lines, ok := s.loadDevice(w, r); ok {
		s.showDevice(w, r, page{Notice: deviceNotices[r.URL.Query().Get("done")], Error: r.URL.Query().Get("error")}, dev, lines)
	}
}

// deviceSave changes a device, its settings and its lines.
func (s *Server) deviceSave(w http.ResponseWriter, r *http.Request) {
	old, oldLines, ok := s.loadDevice(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	dev, err := parseDevice(r, &old)
	var lines []store.DeviceLine
	if err == nil {
		lines, err = s.parseLines(r, dev)
	}
	if err == nil {
		err = s.deps.Store.UpdateDevice(ctx, s.deps.Tenant, dev)
	}
	if err == nil {
		err = s.deps.Store.SetDeviceLines(ctx, s.deps.Tenant, dev.ID, lines)
	}
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		s.showDevice(w, r, page{Error: err.Error()}, dev, oldLines)
		return
	}
	s.redirectDevice(w, r, dev.ID, "done", "saved")
}

// redirectDevice goes back to the page of a device with a notice
// ("done") or an error ("error").
func (s *Server) redirectDevice(w http.ResponseWriter, r *http.Request, id int64, key, value string) {
	http.Redirect(w, r, "/devices/"+strconv.FormatInt(id, 10)+"?"+key+"="+url.QueryEscape(value), http.StatusSeeOther)
}

// deviceDelete removes a device. Its extensions stay.
func (s *Server) deviceDelete(w http.ResponseWriter, r *http.Request) {
	dev, _, ok := s.loadDevice(w, r)
	if !ok {
		return
	}
	if err := s.deps.Store.DeleteDevice(r.Context(), s.deps.Tenant, dev.ID); err != nil {
		http.Redirect(w, r, "/devices?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/devices?done=deleted", http.StatusSeeOther)
}

// pendingDelete removes an unknown device from the list. If it asks
// again, it comes back.
func (s *Server) pendingDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Store.DeletePending(r.Context(), r.PostFormValue("mac")); err != nil {
		http.Redirect(w, r, "/devices?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/devices?done=forgotten", http.StatusSeeOther)
}

// deviceFile shows file n of a device as text. "reveal=1" shows the
// secrets; "download=1" saves the file.
func (s *Server) deviceFile(w http.ResponseWriter, r *http.Request) {
	dev, lines, ok := s.loadDevice(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	files, err := s.deps.Provision.Preview(dev, lines, q.Get("reveal") == "1")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 || n >= len(files) {
		http.NotFound(w, r)
		return
	}
	// Always plain text: the browser must not run a file as a page.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if q.Get("download") == "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", files[n].Name))
	}
	_, _ = w.Write(files[n].Body)
}

// deviceResync makes a device fetch its files, or pushes them, and waits
// for the result.
func (s *Server) deviceResync(w http.ResponseWriter, r *http.Request) {
	dev, _, ok := s.loadDevice(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if err := s.deps.Provision.Resync(ctx, dev); err != nil {
		s.redirectDevice(w, r, dev.ID, "error", "The resync failed: "+err.Error())
		return
	}
	s.redirectDevice(w, r, dev.ID, "done", "resync")
}

// deviceToken gives a device a new random token.
func (s *Server) deviceToken(w http.ResponseWriter, r *http.Request) {
	dev, _, ok := s.loadDevice(w, r)
	if !ok {
		return
	}
	dev.Token = rand.Text()
	if err := s.deps.Store.UpdateDevice(r.Context(), s.deps.Tenant, dev); err != nil {
		s.redirectDevice(w, r, dev.ID, "error", err.Error())
		return
	}
	s.redirectDevice(w, r, dev.ID, "done", "token")
}

// deviceExtensions makes an extension for each line of a device that has
// none. The numbers start at "first" and go up with the port number. Each
// extension gets a random SIP password.
func (s *Server) deviceExtensions(w http.ResponseWriter, r *http.Request) {
	dev, lines, ok := s.loadDevice(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	fail := func(err error) { s.redirectDevice(w, r, dev.ID, "error", err.Error()) }
	prof := s.profile(dev.Profile)
	if prof == nil {
		fail(fmt.Errorf("there is no profile %q", dev.Profile))
		return
	}
	first, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("first")))
	if err != nil || first < 0 {
		fail(errors.New("the first number must be a whole number"))
		return
	}
	for port := 1; port <= prof.Lines.Count; port++ {
		if slices.ContainsFunc(lines, func(l store.DeviceLine) bool { return l.Port == port }) {
			continue
		}
		num := strconv.Itoa(first + port - 1)
		e := store.Extension{Number: num, Name: strings.TrimSpace(fmt.Sprintf("%s %s %d", dev.Name, prof.Lines.Kind, port)),
			SIPUser: num, SIPSecret: rand.Text(), Profile: dev.Profile, ModemSafe: r.PostFormValue("modem_safe") != "", Enabled: true}
		if e.ID, err = s.deps.Store.AddExtension(ctx, s.deps.Tenant, e); err != nil {
			fail(fmt.Errorf("extension %s: %w", num, err))
			return
		}
		lines = append(lines, store.DeviceLine{Port: port, Extension: e})
	}
	if err := s.deps.Store.SetDeviceLines(ctx, s.deps.Tenant, dev.ID, lines); err != nil {
		fail(err)
		return
	}
	if err := s.reload(ctx); err != nil {
		fail(err)
		return
	}
	s.redirectDevice(w, r, dev.ID, "done", "extensions")
}

// parseDevice reads the device form.
//
//   - old: the stored device; nil for a new device. An empty admin
//     password keeps the old one, and the fields that the form does not
//     have come from old.
func parseDevice(r *http.Request, old *store.Device) (store.Device, error) {
	f := form{r: r}
	d := store.Device{}
	if old != nil {
		d = *old
	}
	d.MAC, d.Profile = normalMAC(f.str("mac", true)), f.str("profile", true)
	d.Model, d.Name, d.IP = f.str("model", false), f.str("name", false), f.str("ip", false)
	d.AdminUser, d.AdminSecret = f.str("admin_user", false), f.str("admin_secret", false)
	d.Enabled, d.TFTPSecrets = f.check("enabled"), f.check("tftp_secrets")
	if old != nil {
		keepSecret(old.AdminSecret, &d.AdminSecret)
		d.Settings = parseSettings(r)
	}
	if len(d.MAC) != 12 || strings.Trim(d.MAC, "0123456789abcdef") != "" {
		if f.err == nil {
			f.err = errors.New("the MAC address must have 12 hex digits")
		}
	}
	return d, f.err
}

// upperFirst returns s with its first letter in upper case.
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// normalMAC returns a MAC address with no separators, in lower case.
func normalMAC(s string) string {
	return strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "", " ", "").Replace(s))
}

// parseSettings reads the settings of the device form: the fields
// "set.KEY" of the profile, and the "extra" text box with one KEY=VALUE
// on each line. An empty value is not kept: the profile default
// applies.
func parseSettings(r *http.Request) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(r.PostFormValue("extra"), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && strings.TrimSpace(k) != "" {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	for k, vs := range r.PostForm {
		if key, ok := strings.CutPrefix(k, "set."); ok && len(vs) > 0 {
			m[key] = strings.TrimSpace(vs[0])
		}
	}
	for k, v := range m {
		if v == "" {
			delete(m, k)
		}
	}
	return m
}

// parseLines reads the lines of the device form: "port.N" is the
// extension id of port N, and "port.N.KEY" is a line setting. A port
// with no extension is not kept.
//
//   - dev: the device; its profile gives the line count.
func (s *Server) parseLines(r *http.Request, dev store.Device) ([]store.DeviceLine, error) {
	prof := s.profile(dev.Profile)
	if prof == nil {
		return nil, fmt.Errorf("there is no profile %q", dev.Profile)
	}
	var lines []store.DeviceLine
	used := map[int64]int{}
	for port := 1; port <= prof.Lines.Count; port++ {
		p := strconv.Itoa(port)
		id, _ := strconv.ParseInt(r.PostFormValue("port."+p), 10, 64)
		if id <= 0 {
			continue
		}
		if other, ok := used[id]; ok {
			return nil, fmt.Errorf("lines %d and %d have the same extension", other, port)
		}
		used[id] = port
		l := store.DeviceLine{Port: port, Extension: store.Extension{ID: id}, Settings: map[string]string{}}
		for _, k := range prof.Lines.Settings {
			if v := strings.TrimSpace(r.PostFormValue("port." + p + "." + k)); v != "" {
				l.Settings[k] = v
			}
		}
		lines = append(lines, l)
	}
	return lines, nil
}
