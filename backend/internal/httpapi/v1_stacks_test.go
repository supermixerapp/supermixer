package httpapi

import (
	"path/filepath"
	"testing"

	"supermixer/internal/config"
	"supermixer/internal/provision"
)

// The Management API's single-item, health, backup, Edge Function, secret
// and pause/restore routes, on a stack Supermixer created, in Supabase's
// shapes.
func TestManagementAPIForCreatedStacks(t *testing.T) {
	stacks := t.TempDir()
	t.Setenv("FAKE_DOCKER_LOG", filepath.Join(t.TempDir(), "docker.log"))
	fake, _ := filepath.Abs("testdata/fake-docker.sh")
	env := newTestEnvWith(t, func(c *config.Config) {
		c.Provisioning.Enabled = true
		c.Provisioning.StacksDir = stacks
		c.Provisioning.Docker = fake
		c.Provisioning.APIPorts, c.Provisioning.DBPorts, c.Provisioning.PoolerPorts = "8297-8298", "54497-54498", "64497-64498"
	})
	admin := env.client(t)
	admin.signIn("admin", adminPassword)
	admin.must(201, "POST", "/organizations", map[string]string{"name": "Api Stacks"}, nil)
	var p struct{ Ref string }
	admin.must(202, "POST", "/organizations/api-stacks/projects/new-stack", map[string]string{"name": "Svc"}, &p)
	waitStack(t, admin, p.Ref)
	var tok struct{ Token string }
	admin.must(201, "POST", "/profile/access-tokens", map[string]any{"name": "cli", "expires_in_days": 7}, &tok)
	call := func(want int, method, path string, body, out any) {
		t.Helper()
		if got := v1(t, env, tok.Token, method, path, body, out); got != want {
			t.Fatalf("%s %s = %d, want %d", method, path, got, want)
		}
	}
	base := "/projects/" + p.Ref

	// One organization, one project.
	var org struct{ ID, Name string }
	call(200, "GET", "/organizations/api-stacks", nil, &org)
	if org.ID != "api-stacks" || org.Name != "Api Stacks" {
		t.Errorf("organization = %+v", org)
	}
	var proj struct {
		ID, Ref, Name  string
		OrganizationID string `json:"organization_id"`
	}
	call(200, "GET", base, nil, &proj)
	if proj.Ref != p.Ref || proj.ID != p.Ref || proj.Name != "Svc" || proj.OrganizationID != "api-stacks" {
		t.Errorf("project = %+v", proj)
	}
	call(404, "GET", "/projects/zzzzzzzzzzzzzzzzzzzz", nil, nil)

	// Health: Supabase's service names, and ?services= picks some.
	var health []struct {
		Name    string
		Healthy bool
		Status  string
	}
	call(200, "GET", base+"/health", nil, &health)
	if len(health) == 0 {
		t.Fatal("health lists no services")
	}
	for _, s := range health {
		if s.Status != "ACTIVE_HEALTHY" && s.Status != "UNHEALTHY" {
			t.Errorf("service %+v", s)
		}
	}
	call(200, "GET", base+"/health?services=db,auth", nil, &health)
	for _, s := range health {
		if s.Name != "db" && s.Name != "auth" {
			t.Errorf("?services=db,auth gave %q", s.Name)
		}
	}

	// Backups: none yet, in Supabase's envelope.
	var backups struct {
		Region  string
		Backups []any
	}
	call(200, "GET", base+"/database/backups", nil, &backups)
	if backups.Region != "self-hosted" || backups.Backups == nil || len(backups.Backups) != 0 {
		t.Errorf("backups = %+v", backups)
	}

	// Edge Functions: one deployed in the app shows up here, then is deleted.
	admin.must(200, "PUT", base+"/functions/greet", map[string]any{"files": []map[string]string{
		{"path": "index.ts", "content": "Deno.serve(() => new Response('hi'))\n"},
	}}, nil)
	var fns []struct {
		ID, Slug, Name, Status string
		EntrypointPath         *string `json:"entrypoint_path"`
	}
	call(200, "GET", base+"/functions", nil, &fns)
	found := false
	for _, f := range fns {
		if f.Slug == "greet" {
			found = f.ID == "greet" && f.Status == "ACTIVE"
		}
	}
	if !found {
		t.Fatalf("functions = %+v", fns)
	}
	var fn struct{ Slug, Status string }
	call(200, "GET", base+"/functions/greet", nil, &fn)
	if fn.Slug != "greet" || fn.Status != "ACTIVE" {
		t.Errorf("function = %+v", fn)
	}
	call(404, "GET", base+"/functions/nope", nil, nil)
	call(200, "DELETE", base+"/functions/greet", nil, nil)
	call(404, "GET", base+"/functions/greet", nil, nil)

	// Secrets: set, listed as SHA-256 digests (as Supabase does), deleted.
	call(201, "POST", base+"/secrets", []map[string]string{{"name": "STRIPE_KEY", "value": "sk_test_1"}}, nil)
	var secrets []struct{ Name, Value string }
	call(200, "GET", base+"/secrets", nil, &secrets)
	digest := ""
	for _, s := range secrets {
		if s.Name == "STRIPE_KEY" {
			digest = s.Value
		}
	}
	if digest != provision.SecretDigest("sk_test_1") {
		t.Errorf("STRIPE_KEY digest = %q", digest)
	}
	call(400, "POST", base+"/secrets", map[string]string{"not": "a list"}, nil)
	call(200, "DELETE", base+"/secrets", []string{"STRIPE_KEY"}, nil)
	secrets = nil
	call(200, "GET", base+"/secrets", nil, &secrets)
	for _, s := range secrets {
		if s.Name == "STRIPE_KEY" {
			t.Error("STRIPE_KEY still listed after deleting it")
		}
	}

	// Pause and restore the stack.
	call(200, "POST", base+"/pause", nil, nil)
	if s := waitStack(t, admin, p.Ref); s.Status != "paused" {
		t.Errorf("after pause: %+v", s)
	}
	call(200, "POST", base+"/restore", nil, nil)
	if s := waitStack(t, admin, p.Ref); s.Status != "running" {
		t.Errorf("after restore: %+v", s)
	}
}
