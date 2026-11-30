package httpapi

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"supermixer/internal/api"
)

// TestOutsiderCannotReachAnotherOrganization signs in someone with an
// organization of their own (so a normal, active account, not one waiting to
// change its password) and tries every operation on another organization and
// its project: each answers 403 or 404, never data and never a server error.
// It walks the OpenAPI spec, so new endpoints are covered as they're added.
func TestOutsiderCannotReachAnotherOrganization(t *testing.T) {
	env := newTestEnv(t)
	admin := env.client(t)
	admin.signIn("admin", adminPassword)

	// The organization under attack: a project, a member and an invitation.
	admin.must(201, "POST", "/organizations", map[string]string{"name": "Victim"}, nil)
	gw, gwURL := newRecordingGateway(t)
	var p struct{ Ref string }
	admin.must(201, "POST", "/organizations/victim/projects", map[string]any{"name": "Secret", "connection": connectionFor(t, gwURL, env.dbURL)}, &p)
	joinAs(t, env, admin, "victim", "insider", "developer")

	// The outsider: a full account with their own organization and project.
	admin.must(201, "POST", "/admin/users", map[string]any{"username": "mallory", "password": "mallory-long-password", "require_password_change": false}, nil)
	out := env.client(t)
	out.signIn("mallory", "mallory-long-password")
	out.must(201, "POST", "/organizations", map[string]string{"name": "Mallory Labs"}, nil)
	var own struct{ Ref string }
	out.must(201, "POST", "/organizations/mallory-labs/projects", map[string]any{"name": "Mine", "connection": connectionFor(t, gwURL, env.dbURL)}, &own)
	out.must(200, "GET", "/projects/"+own.Ref, nil, nil) // the account works

	// Lists show only the outsider's own.
	var orgs []struct{ Slug string }
	out.must(200, "GET", "/organizations", nil, &orgs)
	for _, o := range orgs {
		if o.Slug == "victim" {
			t.Error("GET /organizations lists another organization")
		}
	}
	var projects []struct{ Ref string }
	out.must(200, "GET", "/projects", nil, &projects)
	for _, pr := range projects {
		if pr.Ref == p.Ref {
			t.Error("GET /projects lists another organization's project")
		}
	}

	spec, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	param := regexp.MustCompile(`\{([^}]+)\}`)
	upstream := len(gw.requests())
	tried := 0
	var paths []string
	for path := range spec.Paths.Map() {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if !strings.Contains(path, "{slug}") && !strings.Contains(path, "{ref}") {
			continue
		}
		item := spec.Paths.Value(path)
		for method, op := range item.Operations() {
			params := slices.Concat(item.Parameters, op.Parameters)
			// A well-formed request, so it gets past parsing to the access
			// check: the path filled in, required query parameters, and an
			// empty body of the right kind.
			build := func(slug, ref string) string {
				concrete := param.ReplaceAllStringFunc(path, func(m string) string {
					name := strings.Trim(m, "{}")
					switch name {
					case "slug":
						return slug
					case "ref":
						return ref
					}
					for _, ps := range params {
						if ps.Value != nil && ps.Value.Name == name {
							return sampleValue(ps.Value.Schema)
						}
					}
					return "x"
				})
				var query []string
				for _, ps := range params {
					if ps.Value != nil && ps.Value.In == "query" && ps.Value.Required {
						query = append(query, ps.Value.Name+"="+sampleValue(ps.Value.Schema))
					}
				}
				if len(query) > 0 {
					concrete += "?" + strings.Join(query, "&")
				}
				return concrete
			}
			var body any
			if op.RequestBody != nil && op.RequestBody.Value != nil {
				body = map[string]any{}
				if mt := op.RequestBody.Value.Content.Get("application/json"); mt != nil && mt.Schema != nil &&
					mt.Schema.Value != nil && mt.Schema.Value.Type.Is("array") {
					body = []any{}
				}
			}
			concrete := build("victim", p.Ref)
			got := out.do(method, concrete, body, nil)
			tried++
			if got != http.StatusForbidden && got != http.StatusNotFound {
				t.Errorf("%s %s (%s) = %d, want 403 or 404", method, concrete, op.OperationID, got)
			}
			// And the same as for an organization or project that doesn't
			// exist, so names and refs can't be probed.
			if made := out.do(method, build("no-such-org", "zzzzzzzzzzzzzzzzzzzz"), body, nil); made != got {
				t.Errorf("%s %s (%s) = %d, but %d for one that doesn't exist", method, concrete, op.OperationID, got, made)
			}
		}
	}
	t.Logf("tried %d operations on another organization", tried)
	if tried < 50 {
		t.Fatalf("only %d operations tried; is the spec walk working?", tried)
	}

	// Outside the spec: the project's API gateway, with a session and with a
	// token, and the Supabase-style Management API.
	if got := out.do("GET", "/projects/"+p.Ref+"/gateway/rest/v1/", nil, nil); got != 403 && got != 404 {
		t.Errorf("gateway = %d, want 403 or 404", got)
	}
	var tok struct{ Token string }
	out.must(201, "POST", "/profile/access-tokens", map[string]any{"name": "probe", "expires_in_days": 1}, &tok)
	byToken := env.client(t)
	byToken.bearer = tok.Token
	if got := byToken.do("GET", "/projects/"+p.Ref+"/gateway/rest/v1/", nil, nil); got != 403 && got != 404 {
		t.Errorf("gateway with a token = %d, want 403 or 404", got)
	}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/organizations/victim", nil},
		{"GET", "/organizations/victim/members", nil},
		{"GET", "/projects/" + p.Ref, nil},
		{"GET", "/projects/" + p.Ref + "/health", nil},
		{"GET", "/projects/" + p.Ref + "/api-keys", nil},
		{"POST", "/projects/" + p.Ref + "/database/query", map[string]string{"query": "select 1"}},
		{"GET", "/projects/" + p.Ref + "/database/backups", nil},
		{"GET", "/projects/" + p.Ref + "/functions", nil},
		{"GET", "/projects/" + p.Ref + "/functions/hello", nil},
		{"DELETE", "/projects/" + p.Ref + "/functions/hello", nil},
		{"GET", "/projects/" + p.Ref + "/secrets", nil},
		{"POST", "/projects/" + p.Ref + "/secrets", []map[string]string{{"name": "X", "value": "y"}}},
		{"DELETE", "/projects/" + p.Ref + "/secrets", []string{"X"}},
		{"POST", "/projects/" + p.Ref + "/pause", nil},
		{"POST", "/projects/" + p.Ref + "/restore", nil},
	} {
		if got := v1(t, env, tok.Token, c.method, c.path, c.body, nil); got != 403 && got != 404 {
			t.Errorf("/v1 %s %s = %d, want 403 or 404", c.method, c.path, got)
		}
	}
	var v1Projects []struct{ Ref string }
	v1(t, env, tok.Token, "GET", "/projects", nil, &v1Projects)
	for _, pr := range v1Projects {
		if pr.Ref == p.Ref {
			t.Error("/v1/projects lists another organization's project")
		}
	}

	// Nothing the outsider sent reached the other project's stack.
	for _, r := range gw.requests()[upstream:] {
		t.Errorf("the outsider's request reached the stack: %s %s", r.Method, r.URL.Path)
	}
}

// sampleValue is a value of the schema's type, for a parameter.
func sampleValue(ref *openapi3.SchemaRef) string {
	if ref == nil || ref.Value == nil {
		return "x"
	}
	s := ref.Value
	switch {
	case len(s.Enum) > 0:
		return fmt.Sprint(s.Enum[0])
	case s.Type.Is("integer"), s.Type.Is("number"):
		return "1"
	case s.Type.Is("boolean"):
		return "true"
	case s.Format == "uuid":
		return "00000000-0000-0000-0000-000000000001"
	case s.Format == "date-time":
		return "2026-01-01T00:00:00Z"
	}
	return "x"
}

// requests is a copy of the requests the gateway has seen so far.
func (g *recordingGateway) requests() []*http.Request {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.reqs)
}
