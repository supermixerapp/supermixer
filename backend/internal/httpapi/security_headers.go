package httpapi

import "net/http"

// frameAncestors keeps Supermixer's pages out of other sites' frames, so
// nobody can overlay them and trick a signed-in member into clicking.
const frameAncestors = "frame-ancestors 'none'"

// securityHeaders are sent on every response. No CORS headers: other sites
// mustn't read the API.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY") // for browsers without frame-ancestors
		h.Set("Content-Security-Policy", frameAncestors)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}
