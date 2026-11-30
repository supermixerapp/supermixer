package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// defaultThemePlaceholder in web/index.html is replaced with
// appearance.default_theme so the first paint uses the right theme.
const defaultThemePlaceholder = "%SM_DEFAULT_THEME%"

// themeColorPlaceholder is replaced with appearance.brand_color, for the
// theme-color meta tag (browsers tint their bars with it).
const themeColorPlaceholder = "%SM_THEME_COLOR%"

const notBuiltPage = `<!doctype html><html><head><meta charset="utf-8"><title>Supermixer</title></head>
<body style="font-family:system-ui;background:#121212;color:#fafafa;padding:3rem">
<h1 style="font-weight:500">Supermixer API is running</h1>
<p>The web UI has not been built into this binary. For development, run <code>make dev</code>
and open the Vite server (http://localhost:5173). For a release build, run <code>make build</code>.</p>
</body></html>`

// devProxied are the path prefixes web/vite.config.ts proxies to this
// server; keep them in step.
var devProxied = []string{
	"/api", "/v1", "/theme.css", "/favicon.svg", "/robots.txt", "/llms.txt", "/.well-known/",
	"/manifest.webmanifest", "/apple-touch-icon.png", "/icon-192.png", "/icon-512.png",
}

// spaHandler serves the built React app: real files directly, any other
// non-API path as index.html so client-side routes work on reload.
type spaHandler struct {
	files fs.FS
	index []byte // nil when the UI is not built
	// devWeb, when set (server.dev_web_url), is the Vite dev server: pages
	// are sent there instead.
	devWeb string
	// etags of the files outside assets/ (theme-init.js and the like), whose
	// names don't change when their contents do.
	etags map[string]string
}

func newSPAHandler(files fs.FS, defaultTheme, themeColor, devWeb string) *spaHandler {
	h := &spaHandler{files: files, devWeb: strings.TrimRight(devWeb, "/")}
	if files == nil {
		return h
	}
	if raw, err := fs.ReadFile(files, "index.html"); err == nil {
		raw = bytes.ReplaceAll(raw, []byte(defaultThemePlaceholder), []byte(defaultTheme))
		h.index = bytes.ReplaceAll(raw, []byte(themeColorPlaceholder), []byte(themeColor))
	}
	h.etags = map[string]string{}
	_ = fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(name, "assets/") {
			return nil
		}
		if body, err := fs.ReadFile(files, name); err == nil {
			sum := sha256.Sum256(body)
			h.etags[name] = `"` + hex.EncodeToString(sum[:8]) + `"`
		}
		return nil
	})
	return h
}

func (h *spaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// In development, the page is the dev server's. Vite sends anything
	// starting with these back here (its proxy keys match by prefix), so
	// those get a 404 rather than a redirect that would bounce between the
	// two forever.
	if h.devWeb != "" {
		for _, p := range devProxied {
			if strings.HasPrefix(r.URL.Path, p) {
				writeError(w, http.StatusNotFound, "not found")
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, h.devWeb+r.URL.RequestURI(), http.StatusTemporaryRedirect)
		return
	}
	if h.index == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(notBuiltPage))
		return
	}

	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name != "" && name != "index.html" {
		if f, err := h.files.Open(name); err == nil {
			stat, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !stat.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					// Vite fingerprints everything under assets/.
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					// Same names across releases: browsers keep a copy and
					// check it each time (ServeFileFS answers 304 on a match).
					w.Header().Set("Cache-Control", "no-cache")
					if tag, ok := h.etags[name]; ok {
						w.Header().Set("ETag", tag)
					}
				}
				http.ServeFileFS(w, r, h.files, name)
				return
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		// A missing build asset is a real 404. Anything else is a client-side
		// route, even if it contains a dot (e.g. /org/acme.io).
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(h.index)
}
