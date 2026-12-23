package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/D-Modem/pbx/system/addon"
)

// addonRoutes registers the pages of the add-ons: dmodem-login and the
// BBS (system/addon). A page shows only when its program is installed.
func (s *Server) addonRoutes() {
	if s.deps.Addons == nil {
		return
	}
	s.mux.HandleFunc("GET /addons/{name}", s.auth(s.addonPage))
	s.mux.HandleFunc("POST /addons/{name}/settings", s.auth(s.addonSettings))
	s.mux.HandleFunc("POST /addons/{name}/files/{file}", s.auth(s.addonFile))
	s.mux.HandleFunc("POST /addons/{name}/service/{action}", s.auth(s.addonService))
	s.folderRoutes()
}

// addonView is the data of an add-on page.
type addonView struct {
	*addon.Addon
	Values map[string]string // the main settings by Field.ID
	Files  []addonFileView
	Status addon.Status
	Output string // the output of the last action, on this page only
}

// addonFileView is a file of an add-on page, with its contents.
type addonFileView struct {
	addon.File
	Text string
}

// addonFor returns the add-on of the request, or writes 404.
func (s *Server) addonFor(w http.ResponseWriter, r *http.Request) (*addon.Addon, bool) {
	a, ok := s.deps.Addons.Get(r.PathValue("name"))
	if !ok {
		http.NotFound(w, r)
	}
	return a, ok
}

// addonPage shows the main settings, the files and the service of an
// add-on.
func (s *Server) addonPage(w http.ResponseWriter, r *http.Request) {
	a, ok := s.addonFor(w, r)
	if !ok {
		return
	}
	s.renderAddon(w, r, a, page{Notice: addonNotices[r.URL.Query().Get("done")]}, "", nil, nil)
}

// renderAddon shows an add-on page.
//
//   - p: the notice or the error of the page.
//   - output: the output of an action.
//   - values: the values of a refused settings form, to show again;
//     nil: the values of the file.
//   - texts: the text of a refused file by name, to show again.
func (s *Server) renderAddon(w http.ResponseWriter, r *http.Request, a *addon.Addon, p page, output string, values, texts map[string]string) {
	m := s.deps.Addons
	v := addonView{Addon: a, Values: values, Output: output}
	var err error
	if v.Values == nil {
		if v.Values, err = m.Values(a); err != nil && p.Error == "" {
			p.Error = err.Error()
		}
	}
	for _, f := range a.Files {
		text, ok := texts[f.Name]
		if !ok {
			if text, err = m.Read(f); err != nil && p.Error == "" {
				p.Error = err.Error()
			}
		}
		v.Files = append(v.Files, addonFileView{File: f, Text: text})
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	v.Status = m.Status(ctx, a)
	cancel()
	p.Title, p.Item = a.Title, v
	s.render(w, r, "addon", p)
}

// addonSettings saves the main settings form. A value that the program
// refuses shows the page again with the values of the form.
func (s *Server) addonSettings(w http.ResponseWriter, r *http.Request) {
	a, ok := s.addonFor(w, r)
	if !ok {
		return
	}
	values := make(map[string]string, len(a.Fields))
	for _, f := range a.Fields {
		values[f.ID()] = strings.TrimSpace(r.PostFormValue(f.ID()))
	}
	out, err := s.deps.Addons.SetValues(r.Context(), a, values)
	if err != nil {
		s.renderAddon(w, r, a, page{Error: "Not saved: " + err.Error()}, out, values, nil)
		return
	}
	s.deps.Log.Info("web: add-on settings saved", "addon", a.Name)
	http.Redirect(w, r, "/addons/"+a.Name+"?done=saved", http.StatusSeeOther)
}

// addonFile saves the full text of a file. A file that the program
// refuses shows the page again with the new text.
func (s *Server) addonFile(w http.ResponseWriter, r *http.Request) {
	a, ok := s.addonFor(w, r)
	if !ok {
		return
	}
	f, ok := a.File(r.PathValue("file"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	// A browser sends CRLF line ends from a textarea.
	text := strings.ReplaceAll(r.PostFormValue("text"), "\r\n", "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	out, err := s.deps.Addons.Write(r.Context(), a, f, text)
	if err != nil {
		s.renderAddon(w, r, a, page{Error: "Not saved: " + err.Error()}, out, nil, map[string]string{f.Name: text})
		return
	}
	s.deps.Log.Info("web: add-on file saved", "addon", a.Name, "file", f.Path)
	http.Redirect(w, r, "/addons/"+a.Name+"?done=saved", http.StatusSeeOther)
}

// addonService does a service action: start, stop, restart, reload,
// enable or disable.
func (s *Server) addonService(w http.ResponseWriter, r *http.Request) {
	a, ok := s.addonFor(w, r)
	if !ok {
		return
	}
	action := r.PathValue("action")
	out, err := s.deps.Addons.Service(r.Context(), a, action)
	if err != nil {
		s.renderAddon(w, r, a, page{Error: "The " + action + " failed: " + err.Error()}, out, nil, nil)
		return
	}
	s.deps.Log.Info("web: add-on service", "addon", a.Name, "action", action)
	http.Redirect(w, r, "/addons/"+a.Name+"?done="+action, http.StatusSeeOther)
}

// addonNotices are the notices after an action on an add-on page.
var addonNotices = map[string]string{
	"saved":   "Saved. The program checked the new settings.",
	"start":   "The service is started.",
	"stop":    "The service is stopped.",
	"restart": "The service is restarted.",
	"reload":  "The service reads its settings again.",
	"enable":  "The service starts at boot.",
	"disable": "The service does not start at boot.",
}
