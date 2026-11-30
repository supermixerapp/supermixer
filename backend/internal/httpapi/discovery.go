package httpapi

import (
	"encoding/json"
	"net/url"
	"strings"

	"supermixer/internal/theme"
)

// Files that tell search engines, browsers and AI agents what this instance
// is: robots.txt, llms.txt (llmstxt.org), the Agentic Resource Discovery
// manifest (/.well-known/ard.json) and the web app manifest. They name this
// instance's own address, so they're built from server.public_url.

// appDescription is the meta description's text too (web/index.html).
const appDescription = "Run unlimited Supabase on your own servers. Add your projects, invite your team, " +
	"and look after everything from one screen. Free and open source."

const repoRaw = "https://raw.githubusercontent.com/supermixerapp/supermixer/main/"

// discoveryFiles maps each path to its content type and body.
func discoveryFiles(publicURL string, p *theme.Palette) map[string]struct {
	contentType string
	body        []byte
} {
	base := strings.TrimRight(publicURL, "/")
	host := "localhost"
	if u, err := url.Parse(base); err == nil && u.Hostname() != "" {
		host = strings.ToLower(u.Hostname())
	}
	specURL := base + "/api/v1/openapi.json"

	// Search engines get the homepage (everything else needs signing in) and
	// the files meant for machines.
	robots := "User-agent: *\n" +
		"Allow: /$\n" +
		"Allow: /llms.txt\n" +
		"Allow: /.well-known/\n" +
		"Allow: /api/v1/openapi.json\n" +
		"Disallow: /\n\n" +
		"Agentmap: " + base + "/.well-known/ard.json\n"

	llms := "# Supermixer\n\n" +
		"> Supermixer is a free, open-source dashboard for self-hosted Supabase: run unlimited Supabase projects " +
		"on your own servers, invite your team, and look after everything from one screen.\n\n" +
		"This instance is at " + base + ". Its API is described in OpenAPI at " + specURL + "; requests need a " +
		"personal access token (Authorization: Bearer sbp_…), made under Account › Access Tokens, and act with " +
		"that account's roles. The source is on GitHub and runs anywhere with Docker.\n\n" +
		"## Docs\n\n" +
		"- [README](" + repoRaw + "README.md): what Supermixer does, its features and how it's built\n" +
		"- [Deploying](" + repoRaw + "DEPLOY.md): installing with Docker behind nginx, upgrading and backups\n" +
		"- [API description](" + specURL + "): OpenAPI for this instance's API\n\n" +
		"## Optional\n\n" +
		"- [Source code](https://github.com/supermixerapp/supermixer): the repository, under the Apache License 2.0\n" +
		"- [Docker image](https://hub.docker.com/r/supermixer/supermixer): supermixer/supermixer for amd64 and arm64\n"

	ard, _ := json.MarshalIndent(map[string]any{
		"entries": []map[string]any{{
			"identifier":  "urn:air:" + host + ":supermixer:api",
			"displayName": "Supermixer API",
			"type":        "application/openapi+json",
			"url":         specURL,
			"description": "Manage self-hosted Supabase projects on this Supermixer instance: organizations, " +
				"projects and their health, SQL, Edge Functions, Auth users, backups and advisors. Authenticate with a personal access " +
				"token (Authorization: Bearer sbp_…).",
			"representativeQueries": []string{
				"list my Supabase projects",
				"check the health of a project's services",
				"run a SQL query on a project's database",
			},
			"tags": []string{"supabase", "self-hosted", "postgres"},
		}},
	}, "", "  ")

	brand := p.Brand.Hex()
	manifest, _ := json.MarshalIndent(map[string]any{
		"name":             "Supermixer",
		"short_name":       "Supermixer",
		"description":      appDescription,
		"start_url":        "/",
		"display":          "standalone",
		"theme_color":      brand,
		"background_color": brand,
		"icons": []map[string]string{
			{"src": "/icon-192.png", "sizes": "192x192", "type": "image/png", "purpose": "any"},
			{"src": "/icon-512.png", "sizes": "512x512", "type": "image/png", "purpose": "any"},
			// The mark sits in the middle 60%, inside the maskable safe zone.
			{"src": "/icon-512.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable"},
		},
	}, "", "  ")

	type file = struct {
		contentType string
		body        []byte
	}
	return map[string]file{
		"/robots.txt":           {"text/plain; charset=utf-8", []byte(robots)},
		"/llms.txt":             {"text/markdown; charset=utf-8", []byte(llms)},
		"/.well-known/ard.json": {"application/json", append(ard, '\n')},
		"/manifest.webmanifest": {"application/manifest+json", append(manifest, '\n')},
		"/apple-touch-icon.png": {"image/png", p.AppIconPNG(180)},
		"/icon-192.png":         {"image/png", p.AppIconPNG(192)},
		"/icon-512.png":         {"image/png", p.AppIconPNG(512)},
	}
}
