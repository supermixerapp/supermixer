package httpapi

import "net/http"

// frameAncestors keeps a response out of other sites' frames, so nobody can
// overlay it and trick a signed-in member into clicking.
const frameAncestors = "frame-ancestors 'none'"

// securityHeaders are sent on every response. No CORS headers: other sites
// mustn't read the API. No Content-Security-Policy either: the reverse proxy
// sends the web app's (deploy/nginx/supermixer.conf); only the gateway sets
// its own, to sandbox users' files.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}
