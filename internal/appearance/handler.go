package appearance

import (
	"net/http"
	"os"
	"strings"
)

// NewMediaHandler melayani berkas latar aktif di prefix /__havenamp_bg/ dengan dukungan HTTP Range
// dan proteksi path traversal, sambil meneruskan rute lain ke next handler.
func NewMediaHandler(mgr *Manager, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, MediaURLPrefix) {
			if next != nil {
				next.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		if hasSuspiciousRawPath(r) {
			http.Error(w, "Invalid background media path", http.StatusBadRequest)
			return
		}

		name := strings.TrimPrefix(r.URL.Path, MediaURLPrefix)
		if !IsSafeFileName(name) {
			http.Error(w, "Invalid background media file name", http.StatusBadRequest)
			return
		}

		if mgr == nil {
			http.NotFound(w, r)
			return
		}

		fullPath, contentType, ok := mgr.ResolveActiveFile(name)
		if !ok {
			http.NotFound(w, r)
			return
		}

		f, err := os.Open(fullPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()

		info, err := f.Stat()
		if err != nil || info.IsDir() || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}

		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		http.ServeContent(w, r, name, info.ModTime(), f)
	})
}

func hasSuspiciousRawPath(r *http.Request) bool {
	if containsSuspiciousPathToken(r.URL.RawPath) {
		return true
	}
	if rawURI := r.RequestURI; rawURI != "" {
		if q := strings.IndexByte(rawURI, '?'); q >= 0 {
			rawURI = rawURI[:q]
		}
		if containsSuspiciousPathToken(rawURI) {
			return true
		}
	}
	return false
}

func containsSuspiciousPathToken(raw string) bool {
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '\\' {
			return true
		}
		if c == '.' && i+1 < len(raw) && raw[i+1] == '.' {
			return true
		}
		if c == '%' && i+2 < len(raw) {
			h1 := raw[i+1]
			h2 := raw[i+2] | 0x20
			if (h1 == '2' && (h2 == 'e' || h2 == 'f')) ||
				(h1 == '5' && h2 == 'c') ||
				(h1 == '0' && raw[i+2] == '0') {
				return true
			}
		}
	}
	return false
}
