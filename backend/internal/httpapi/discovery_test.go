package httpapi

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"supermixer/internal/config"
)

func TestDiscoveryFiles(t *testing.T) {
	h := serverWith(t, func(c *config.Config) { c.Server.PublicURL = "https://Sm.Example.com/" })
	want := map[string]string{
		"/robots.txt":           "text/plain; charset=utf-8",
		"/llms.txt":             "text/markdown; charset=utf-8",
		"/.well-known/ard.json": "application/json",
		"/manifest.webmanifest": "application/manifest+json",
		"/apple-touch-icon.png": "image/png",
		"/icon-192.png":         "image/png",
		"/icon-512.png":         "image/png",
	}
	body := map[string][]byte{}
	for path, ct := range want {
		rec := get(t, h, path)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != ct {
			t.Fatalf("%s: %d %q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		body[path] = rec.Body.Bytes()
	}

	robots := string(body["/robots.txt"])
	for _, line := range []string{"User-agent: *", "Allow: /", "Agentmap: https://Sm.Example.com/.well-known/ard.json"} {
		if !strings.Contains(robots, line+"\n") {
			t.Errorf("robots.txt lacks %q:\n%s", line, robots)
		}
	}
	// Permissive: nothing is fenced off from search engines or AI crawlers.
	if strings.Contains(robots, "Disallow") {
		t.Errorf("robots.txt disallows something:\n%s", robots)
	}

	// llms.txt: an H1, then a blockquote summary, then sections of links.
	llms := string(body["/llms.txt"])
	if !strings.HasPrefix(llms, "# Supermixer\n\n> ") || !strings.Contains(llms, "\n## Docs\n\n- [") ||
		!strings.Contains(llms, "(https://Sm.Example.com/api/v1/openapi.json)") {
		t.Errorf("llms.txt:\n%s", llms)
	}

	// ARD: every entry has an identifier (urn:air:<publisher>:<namespace>:<name>,
	// lowercase), a displayName, a type, and exactly one of url and data.
	var ard struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(body["/.well-known/ard.json"], &ard); err != nil || len(ard.Entries) == 0 {
		t.Fatalf("ard.json: %v %s", err, body["/.well-known/ard.json"])
	}
	for _, e := range ard.Entries {
		id, _ := e["identifier"].(string)
		_, hasURL := e["url"]
		_, hasData := e["data"]
		if id != "urn:air:sm.example.com:supermixer:api" || e["displayName"] == "" || e["type"] != "application/openapi+json" ||
			hasURL == hasData || e["url"] != "https://Sm.Example.com/api/v1/openapi.json" {
			t.Errorf("ard entry: %v", e)
		}
		if q, _ := e["representativeQueries"].([]any); len(q) < 2 || len(q) > 5 {
			t.Errorf("representativeQueries: %v", e["representativeQueries"])
		}
	}

	var manifest struct {
		ThemeColor string              `json:"theme_color"`
		Icons      []map[string]string `json:"icons"`
	}
	if err := json.Unmarshal(body["/manifest.webmanifest"], &manifest); err != nil || manifest.ThemeColor != "#0019a8" || len(manifest.Icons) == 0 {
		t.Errorf("manifest: %v %s", err, body["/manifest.webmanifest"])
	}
	for path, size := range map[string]int{"/apple-touch-icon.png": 180, "/icon-192.png": 192, "/icon-512.png": 512} {
		img, err := png.Decode(bytes.NewReader(body[path]))
		if err != nil || img.Bounds().Dx() != size {
			t.Errorf("%s: %v", path, err)
		}
	}

	// The API description the ARD entry points to needs no sign-in.
	if rec := get(t, h, "/api/v1/openapi.json"); rec.Code != http.StatusOK || !json.Valid(rec.Body.Bytes()) {
		t.Errorf("openapi.json: %d", rec.Code)
	}
}

func TestThemeColorInPage(t *testing.T) {
	web := fstest.MapFS{"index.html": {Data: []byte(`<meta name="theme-color" content="%SM_THEME_COLOR%">`)}}
	if got := get(t, newTestServer(t, fakeDB{}, web), "/").Body.String(); got != `<meta name="theme-color" content="#0019a8">` {
		t.Errorf("page: %s", got)
	}
}
