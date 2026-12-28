package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// panel serves the admin panel. Its files carry their hash in the name, so a
// browser may keep them. The page itself is always asked for again.
func (s *Server) panel() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			s.failWith(w, http.StatusMethodNotAllowed, refuse("INVALID_REQUEST", "method"))
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		if s.Panel == nil {
			s.fail(w, refuse("NOT_FOUND", "panel"))
			return
		}
		b, kind, packed, err := pick(s.Panel, name, strings.Contains(r.Header.Get("Accept-Encoding"), "gzip"))
		if err != nil {
			s.fail(w, refuse("NOT_FOUND", "file"))
			return
		}
		h := w.Header()
		h.Set("Content-Type", kind)
		h.Set("Vary", "Accept-Encoding")
		if packed {
			h.Set("Content-Encoding", "gzip")
		}
		if strings.HasPrefix(name, "assets/") {
			h.Set("Cache-Control", "private, max-age=31536000, immutable")
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
		if r.Method == http.MethodGet {
			_, _ = w.Write(b)
		}
	})
}

// kinds is the closed list of files a panel consists of. The system's own
// table of types could name a script something a browser refuses.
var kinds = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
	".svg": "image/svg+xml", ".woff2": "font/woff2", ".png": "image/png", ".ico": "image/x-icon", ".webmanifest": "application/manifest+json",
	".txt": "text/plain; charset=utf-8",
}

func pick(files fs.FS, name string, gzip bool) (b []byte, kind string, packed bool, err error) {
	kind, ok := kinds[path.Ext(name)]
	if !ok || !fs.ValidPath(name) {
		return nil, "", false, fs.ErrNotExist
	}
	if gzip {
		if b, err := fs.ReadFile(files, name+".gz"); err == nil {
			return b, kind, true, nil
		}
	}
	b, err = fs.ReadFile(files, name)
	return b, kind, false, err
}
