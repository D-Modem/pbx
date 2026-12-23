package web

import (
	"bytes"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/D-Modem/pbx/system/addon"
)

// maxFolderUpload is the largest upload form of a folder: several
// files of at most addon.MaxFileSize.
const maxFolderUpload = 8 * addon.MaxFileSize

// folderRoutes registers the pages of the folders of the add-ons: the
// files that the settings use (banners, screens, menus, scripts).
func (s *Server) folderRoutes() {
	const base = "/addons/{name}/folders/{folder}"
	s.mux.HandleFunc("GET "+base, s.auth(s.folderPage))
	s.mux.HandleFunc("GET "+base+"/edit", s.auth(s.folderEdit))
	s.mux.HandleFunc("GET "+base+"/files/{file}", s.auth(s.folderDownload))
	s.mux.HandleFunc("POST "+base+"/upload", limitBody(maxFolderUpload, s.auth(s.folderUpload)))
	s.mux.HandleFunc("POST "+base+"/save", limitBody(2*addon.MaxFileSize, s.auth(s.folderSave)))
	s.mux.HandleFunc("POST "+base+"/delete", s.auth(s.folderDelete))
	s.mux.HandleFunc("POST "+base+"/use", s.auth(s.folderUse))
	s.mux.HandleFunc("POST "+base+"/enable", s.auth(s.folderEnable))
}

// folderView is the data of a folder page.
type folderView struct {
	Addon   *addon.Addon
	Folder  addon.Folder
	InUse   bool // the setting of the folder names it
	Entries []addon.Entry
	// File and Text are the file of the edit page and its contents.
	File, Text string
	CRLF       bool // the file has CRLF line ends
}

// folderFor returns the add-on and the folder of the request, or
// writes 404.
func (s *Server) folderFor(w http.ResponseWriter, r *http.Request) (*addon.Addon, addon.Folder, bool) {
	a, ok := s.addonFor(w, r)
	if !ok {
		return nil, addon.Folder{}, false
	}
	f, ok := a.Folder(r.PathValue("folder"))
	if !ok {
		http.NotFound(w, r)
	}
	return a, f, ok
}

// folderURL returns the address of a folder page with a notice.
func folderURL(a *addon.Addon, f addon.Folder, done string) string {
	return "/addons/" + a.Name + "/folders/" + f.Name + "?done=" + url.QueryEscape(done)
}

// folderPage shows the files of a folder, the upload form and the
// form of a new text file.
func (s *Server) folderPage(w http.ResponseWriter, r *http.Request) {
	a, f, ok := s.folderFor(w, r)
	if !ok {
		return
	}
	s.renderFolder(w, r, a, f, page{Notice: folderNotices[r.URL.Query().Get("done")]})
}

// renderFolder shows a folder page with a notice or an error.
func (s *Server) renderFolder(w http.ResponseWriter, r *http.Request, a *addon.Addon, f addon.Folder, p page) {
	v := folderView{Addon: a, Folder: f, InUse: s.deps.Addons.FolderInUse(a, f)}
	var err error
	if v.Entries, err = s.deps.Addons.List(a, f); err != nil && p.Error == "" {
		p.Error = err.Error()
	}
	p.Title, p.Item = a.Title, v
	s.render(w, r, "addon-folder", p)
}

// folderEdit shows a text file of a folder in a text box. With no file,
// it is the form of a new file.
func (s *Server) folderEdit(w http.ResponseWriter, r *http.Request) {
	a, f, ok := s.folderFor(w, r)
	if !ok {
		return
	}
	v := folderView{Addon: a, Folder: f, File: r.URL.Query().Get("file")}
	p := page{Title: a.Title}
	if v.File != "" {
		b, err := s.deps.Addons.ReadEntry(a, f, v.File)
		switch {
		case err != nil:
			p.Error = err.Error()
		case !bytes.Equal(bytes.ToValidUTF8(b, nil), b) || bytes.IndexByte(b, 0) >= 0:
			p.Error = v.File + " is not a text file: download it, change it, and upload it again."
		default:
			v.Text, v.CRLF = string(b), bytes.Contains(b, []byte("\r\n"))
		}
	}
	p.Item = v
	s.render(w, r, "addon-edit", p)
}

// folderDownload sends a file of a folder as an attachment.
func (s *Server) folderDownload(w http.ResponseWriter, r *http.Request) {
	a, f, ok := s.folderFor(w, r)
	if !ok {
		return
	}
	name := r.PathValue("file")
	b, err := s.deps.Addons.ReadEntry(a, f, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Write(b)
}

// folderUpload writes the uploaded files to a folder. A file with the
// name of a file of the folder replaces it.
func (s *Server) folderUpload(w http.ResponseWriter, r *http.Request) {
	a, f, ok := s.folderFor(w, r)
	if !ok {
		return
	}
	if r.MultipartForm == nil || len(r.MultipartForm.File["files"]) == 0 {
		s.renderFolder(w, r, a, f, page{Error: "Choose one or more files."})
		return
	}
	for _, fh := range r.MultipartForm.File["files"] {
		src, err := fh.Open()
		if err == nil {
			err = s.deps.Addons.PutEntry(a, f, fh.Filename, src)
			src.Close()
		}
		if err != nil {
			s.renderFolder(w, r, a, f, page{Error: "Not uploaded: " + err.Error()})
			return
		}
		s.deps.Log.Info("web: add-on file uploaded", "addon", a.Name, "folder", f.Path, "file", fh.Filename)
	}
	http.Redirect(w, r, folderURL(a, f, "uploaded"), http.StatusSeeOther)
}

// folderSave writes a text file from the edit page.
func (s *Server) folderSave(w http.ResponseWriter, r *http.Request) {
	a, f, ok := s.folderFor(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("file"))
	text := r.PostFormValue("text")
	// A text box sends CRLF line ends. Keep them only when the file has
	// them: an ANSI screen for a modem caller needs CRLF.
	if r.PostFormValue("crlf") == "" {
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	if err := s.deps.Addons.PutEntry(a, f, name, strings.NewReader(text)); err != nil {
		p := page{Title: a.Title, Error: "Not saved: " + err.Error()}
		p.Item = folderView{Addon: a, Folder: f, File: name, Text: text, CRLF: r.PostFormValue("crlf") != ""}
		s.render(w, r, "addon-edit", p)
		return
	}
	s.deps.Log.Info("web: add-on file saved", "addon", a.Name, "folder", f.Path, "file", name)
	http.Redirect(w, r, folderURL(a, f, "saved"), http.StatusSeeOther)
}

// folderDelete removes a file of a folder.
func (s *Server) folderDelete(w http.ResponseWriter, r *http.Request) {
	a, f, ok := s.folderFor(w, r)
	if !ok {
		return
	}
	name := r.PostFormValue("file")
	if err := s.deps.Addons.DeleteEntry(a, f, name); err != nil {
		s.renderFolder(w, r, a, f, page{Error: "Not deleted: " + err.Error()})
		return
	}
	s.deps.Log.Info("web: add-on file deleted", "addon", a.Name, "folder", f.Path, "file", name)
	http.Redirect(w, r, folderURL(a, f, "deleted"), http.StatusSeeOther)
}

// folderUse sets a file setting (for example banner_file) to a file of
// the folder. The program checks the settings first.
func (s *Server) folderUse(w http.ResponseWriter, r *http.Request) {
	a, f, ok := s.folderFor(w, r)
	if !ok {
		return
	}
	if _, err := s.deps.Addons.UseFile(r.Context(), a, r.PostFormValue("setting"), f, r.PostFormValue("file")); err != nil {
		s.renderFolder(w, r, a, f, page{Error: "Not changed: " + err.Error()})
		return
	}
	http.Redirect(w, r, folderURL(a, f, "used"), http.StatusSeeOther)
}

// folderEnable sets the setting of the folder (for example screens_dir)
// to the folder.
func (s *Server) folderEnable(w http.ResponseWriter, r *http.Request) {
	a, f, ok := s.folderFor(w, r)
	if !ok {
		return
	}
	if _, err := s.deps.Addons.UseFolder(r.Context(), a, f); err != nil {
		s.renderFolder(w, r, a, f, page{Error: "Not changed: " + err.Error()})
		return
	}
	http.Redirect(w, r, folderURL(a, f, "enabled"), http.StatusSeeOther)
}

// folderNotices are the notices after an action on a folder page.
var folderNotices = map[string]string{
	"uploaded": "Uploaded.",
	"saved":    "Saved.",
	"deleted":  "Deleted.",
	"used":     "The setting is changed. The program checked the new settings.",
	"enabled":  "The program now uses the files of this folder.",
}
