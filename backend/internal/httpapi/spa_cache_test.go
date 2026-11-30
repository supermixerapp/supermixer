package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestStaticFileCaching(t *testing.T) {
	h := newTestServer(t, fakeDB{}, fstest.MapFS{
		"index.html":        {Data: []byte("app")},
		"theme-init.js":     {Data: []byte("theme()")},
		"assets/app-abc.js": {Data: []byte("app()")},
	})

	// A file whose name stays the same: kept, and checked each time.
	rec := get(t, h, "/theme-init.js")
	etag := rec.Header().Get("ETag")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" || etag == "" {
		t.Fatalf("theme-init.js: %d %q %q", rec.Code, rec.Header().Get("Cache-Control"), etag)
	}
	req := httptest.NewRequest(http.MethodGet, "/theme-init.js", nil)
	req.Header.Set("If-None-Match", etag)
	again := httptest.NewRecorder()
	h.ServeHTTP(again, req)
	if again.Code != http.StatusNotModified {
		t.Errorf("revalidation: %d, want 304", again.Code)
	}

	// Fingerprinted build files: cached for good.
	if got := get(t, h, "/assets/app-abc.js").Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("assets: Cache-Control %q", got)
	}
}
