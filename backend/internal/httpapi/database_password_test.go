package httpapi

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"supermixer/internal/config"
	"supermixer/internal/provision"
)

func TestDatabasePassword(t *testing.T) {
	stacks := t.TempDir()
	calls := filepath.Join(t.TempDir(), "docker.log")
	sql := filepath.Join(t.TempDir(), "setup.sql")
	t.Setenv("FAKE_DOCKER_LOG", calls)
	t.Setenv("FAKE_DOCKER_STDIN", sql)
	fake, _ := filepath.Abs("testdata/fake-docker.sh")
	env := newTestEnvWith(t, func(c *config.Config) {
		c.Provisioning.Enabled = true
		c.Provisioning.StacksDir = stacks
		c.Provisioning.BackupsDir = t.TempDir()
		c.Provisioning.Docker = fake
		c.Provisioning.APIPorts, c.Provisioning.DBPorts, c.Provisioning.PoolerPorts = "8280-8282", "54480-54482", "64480-64482"
	})
	admin := env.client(t)
	admin.signIn("admin", adminPassword)
	admin.must(201, "POST", "/organizations", map[string]string{"name": "Pw"}, nil)
	dev := joinAs(t, env, admin, "pw", "pwdev", "developer")
	reader := joinAs(t, env, admin, "pw", "pwreader", "read_only")

	// Chosen on New project.
	admin.must(400, "POST", "/organizations/pw/projects/new-stack", map[string]string{"name": "x", "database_password": "too short"}, nil)
	admin.must(400, "POST", "/organizations/pw/projects/new-stack", map[string]string{"name": "x", "database_password": "no newlines\nin here"}, nil)
	chosen := `my "chosen" pa$$word #1`
	var p struct{ Ref string }
	admin.must(202, "POST", "/organizations/pw/projects/new-stack", map[string]string{"name": "x", "database_password": chosen}, &p)
	if s := waitStack(t, admin, p.Ref); s.Status != "running" {
		t.Fatalf("stack: %+v", s)
	}
	dir := filepath.Join(stacks, p.Ref)
	e := mustEnv(t, dir)
	if e[provision.DatabasePasswordEnv] != chosen || e["POSTGRES_PASSWORD"] == chosen {
		t.Fatalf("DATABASE_PASSWORD = %q", e[provision.DatabasePasswordEnv])
	}
	// The start set it, by its verifier: the password itself isn't in the SQL.
	if b, _ := os.ReadFile(sql); !strings.Contains(string(b), "alter role postgres with password 'SCRAM-SHA-256$") ||
		strings.Contains(string(b), "chosen") || !strings.Contains(string(b), "and not rolsuper") {
		t.Errorf("setup SQL:\n%s", b)
	}

	// Revealed to those who can see secrets, and audited.
	type login struct{ User, Password string }
	var got login
	reader.must(403, "POST", "/projects/"+p.Ref+"/database-password", nil, nil)
	dev.must(200, "POST", "/projects/"+p.Ref+"/database-password", nil, &got)
	if got.User != "postgres."+p.Ref || got.Password != chosen {
		t.Fatalf("revealed %+v", got)
	}

	// Changed: .env, the database (the stack is brought up), Supermixer's copy.
	base := "/projects/" + p.Ref + "/database-password"
	dev.must(403, "PUT", base, map[string]string{"password": "a new password!"}, nil)
	admin.must(400, "PUT", base, map[string]string{"password": "short"}, nil)
	_ = os.Truncate(calls, 0)
	admin.must(202, "PUT", base, map[string]string{"password": "a new password!"}, nil)
	if s := waitStack(t, admin, p.Ref); s.Status != "running" || s.Error != "" {
		t.Fatalf("after changing: %+v", s)
	}
	if mustEnv(t, dir)[provision.DatabasePasswordEnv] != "a new password!" {
		t.Error(".env wasn't changed")
	}
	admin.must(200, "POST", base, nil, &got)
	if got.Password != "a new password!" {
		t.Errorf("Supermixer's copy: %q", got.Password)
	}
	if log, _ := os.ReadFile(calls); !strings.Contains(string(log), "up --detach --wait --remove-orphans") {
		t.Errorf("the stack wasn't brought up:\n%s", log)
	}

	// Setting it in the database fails: nothing changes.
	once := filepath.Join(t.TempDir(), "fail-once")
	t.Setenv("FAKE_DOCKER_FAIL_ONCE", once)
	if err := os.WriteFile(once, []byte("exec"), 0o600); err != nil {
		t.Fatal(err)
	}
	admin.must(202, "PUT", base, map[string]string{"password": "never gets set"}, nil)
	if s := waitStack(t, admin, p.Ref); s.Status != "running" || !strings.Contains(s.Error, "didn't change the database password") {
		t.Fatalf("after a failed change: %+v", s)
	}
	admin.must(200, "POST", base, nil, &got)
	if got.Password != "a new password!" || mustEnv(t, dir)[provision.DatabasePasswordEnv] != "a new password!" {
		t.Errorf("after a failed change: %q, .env %q", got.Password, mustEnv(t, dir)[provision.DatabasePasswordEnv])
	}

	// Left out, one is generated. A paused stack isn't started.
	admin.must(202, "POST", "/projects/"+p.Ref+"/stack/stop", nil, nil)
	waitStack(t, admin, p.Ref)
	_ = os.Truncate(calls, 0)
	admin.must(202, "PUT", base, map[string]any{}, nil)
	if s := waitStack(t, admin, p.Ref); s.Status != "paused" || s.Error != "" {
		t.Fatalf("after changing a paused stack: %+v", s)
	}
	admin.must(200, "POST", base, nil, &got)
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(got.Password) || mustEnv(t, dir)[provision.DatabasePasswordEnv] != got.Password {
		t.Errorf("generated %q", got.Password)
	}
	if log, _ := os.ReadFile(calls); strings.Contains(string(log), " up ") {
		t.Errorf("a paused stack was started:\n%s", log)
	}

	// Without one chosen, a new stack gets its own, not POSTGRES_PASSWORD.
	var q struct{ Ref string }
	admin.must(202, "POST", "/organizations/pw/projects/new-stack", map[string]string{"name": "y"}, &q)
	waitStack(t, admin, q.Ref)
	admin.must(200, "POST", "/projects/"+q.Ref+"/database-password", nil, &got)
	if e := mustEnv(t, filepath.Join(stacks, q.Ref)); got.Password == "" || got.Password != e[provision.DatabasePasswordEnv] || got.Password == e["POSTGRES_PASSWORD"] {
		t.Errorf("generated %q", got.Password)
	}

	var audit struct {
		Entries []struct {
			Action   string
			Metadata map[string]any
		}
	}
	admin.must(200, "GET", "/organizations/pw/audit-logs", nil, &audit)
	revealed, reset := 0, 0
	for _, e := range audit.Entries {
		switch e.Action {
		case "project.secrets_revealed":
			if e.Metadata["secret"] == "database_password" {
				revealed++
			}
		case "project.database_password_reset":
			reset++
		}
		for _, v := range e.Metadata {
			if s, ok := v.(string); ok && (strings.Contains(s, "chosen") || strings.Contains(s, "new password")) {
				t.Errorf("the audit log holds a password: %s %v", e.Action, e.Metadata)
			}
		}
	}
	if revealed != 5 || reset != 3 {
		t.Errorf("audited %d reveals, %d changes", revealed, reset)
	}
}
