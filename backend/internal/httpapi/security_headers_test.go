package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"supermixer/internal/config"
)

func TestSecurityHeaders(t *testing.T) {
	h := serverWith(t, func(*config.Config) {})
	want := map[string]string{
		"X-Frame-Options":         "DENY",
		"Content-Security-Policy": "", // the reverse proxy's job
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "strict-origin-when-cross-origin",
	}
	// The web app, a public API route, and one that needs signing in.
	for _, path := range []string{"/", "/sign-in", "/api/v1/health", "/api/v1/projects"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Origin", "https://evil.example")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		for k, v := range want {
			if got := rec.Header().Get(k); got != v {
				t.Errorf("%s: %s = %q, want %q", path, k, got, v)
			}
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%s: Access-Control-Allow-Origin = %q, want none", path, got)
		}
	}
}
