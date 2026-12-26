package web

import (
	"bytes"
	"net/http"

	"github.com/D-Modem/pbx/service/brand"
)

// brandRoutes registers the logo, the icon and the colors of the look
// of each site. They need no log-in: the log-in pages show them.
func (s *Server) brandRoutes() {
	s.mux.HandleFunc("GET /brand/logo", s.brandImage(func(l brand.Look) string { return l.Logo }))
	s.mux.HandleFunc("GET /brand/favicon", s.brandImage(func(l brand.Look) string { return l.Favicon }))
	s.mux.HandleFunc("GET /brand/style.css", s.brandCSS)
}

// brandImage serves the logo or the icon of the site of the request.
// An SVG cannot run scripts: the response has a sandbox policy.
//
//   - file: selects the file of a look.
func (s *Server) brandImage(file func(brand.Look) string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		img, err := s.deps.Brand.Image(file(s.deps.Brand.For(r.Host)))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", img.Type)
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(img.Data)
	}
}

// brandCSS serves the colors of the site of the request as CSS
// variables over the theme.
func (s *Server) brandCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(brand.CSS(s.deps.Brand.For(r.Host))))
}

// writePage writes a rendered page with the footer "Powered by D-Modem
// / D-PBX". The footer is added here, after the template, so that no
// template or setting can remove it.
func writePage(w http.ResponseWriter, page *bytes.Buffer) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(brand.InjectFooter(page.Bytes()))
}
