package provision

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A verifier Postgres 17 made (create role ... password '...'), for its salt.
const pgVerifier = "SCRAM-SHA-256$4096:cifcpDBOeC0PkJTFOKkikQ==$mpfAKLpv0iXU7rrsnmGHmQ7XZmyRcRhvWzWBUEoxPe8=:78o/6vaoXU2QI46YbKmfprupkkVHNoKeqISC8ov4eF4="

func TestScramVerifierMatchesPostgres(t *testing.T) {
	salt, _ := base64.StdEncoding.DecodeString("cifcpDBOeC0PkJTFOKkikQ==")
	got, err := scramVerifier("correct horse $ battery#1", salt)
	if err != nil || got != pgVerifier {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestPostgresVerifierIsStablePerStack(t *testing.T) {
	a, _ := postgresVerifier("a database password", "internal-1")
	b, _ := postgresVerifier("a database password", "internal-1")
	c, _ := postgresVerifier("a database password", "internal-2")
	d, _ := postgresVerifier("another password!", "internal-1")
	if a != b || a == c || a == d || !strings.HasPrefix(a, "SCRAM-SHA-256$4096:") {
		t.Errorf("%s %s %s %s", a, b, c, d)
	}
	if _, err := postgresVerifier("x", ""); err == nil {
		t.Error("no POSTGRES_PASSWORD")
	}
}

func TestValidDatabasePassword(t *testing.T) {
	for pw, ok := range map[string]bool{
		"short":                          false,
		"twelve chars":                   true,
		`it's "q" \ $HOME #x`:            true,
		strings.Repeat("a", 128):         true,
		strings.Repeat("a", 129):         false,
		"tab\there-and-more":             false,
		"newline\nhere-and-more":         false,
		"café-au-lait-please":            false,
		"~!@#$%^&*()_+`-={}[]|:;<>,.?/x": true,
	} {
		if err := ValidDatabasePassword(pw); (err == nil) != ok {
			t.Errorf("%q: %v", pw, err)
		}
	}
	g, err := GenerateDatabasePassword()
	if err != nil || ValidDatabasePassword(g) != nil || !hexPassword.MatchString(g) {
		t.Errorf("generated %q, %v", g, err)
	}
}

func TestDatabasePasswordSettings(t *testing.T) {
	got := DatabasePasswordSettings(map[string]string{"FUNCTIONS_DB_LOGIN": "functions_user:abc"}, "0123abcd0123abcd")
	if len(got) != 2 || got[DatabasePasswordEnv] != "0123abcd0123abcd" || got[DatabasePasswordURLEnv] != "0123abcd0123abcd" {
		t.Errorf("%v", got)
	}
	got = DatabasePasswordSettings(map[string]string{"FUNCTIONS_DB_LOGIN": "postgres:old"}, "new pass $1")
	if got[DatabasePasswordEnv] != `"new pass $$1"` || got["FUNCTIONS_DB_LOGIN"] != "postgres:new%20pass%20%241" || got[DatabasePasswordURLEnv] != "new%20pass%20%241" {
		t.Errorf("%v", got)
	}
}

func TestURLPassword(t *testing.T) {
	if got := urlPassword("ab12-._~"); got != "ab12-._~" {
		t.Error(got)
	}
	if got := urlPassword("p@ss w:rd/$%"); got != "p%40ss%20w%3Ard%2F%24%25" {
		t.Error(got)
	}
	if got := FunctionsDBLogin(DBAccessPostgres, map[string]string{"POSTGRES_PASSWORD": "internal", DatabasePasswordEnv: "a b@c"}); got != "postgres:a%20b%40c" {
		t.Error(got)
	}
}

// Any database password survives .env as Compose and ReadEnv read it.
func TestEnvKeepsAnyDatabasePassword(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("POSTGRES_PASSWORD=abc\nJWT_KEYS=[{\"k\":\"v\"}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, pw := range []string{`it's "q" \ $HOME #x`, `'leading quote`, `"leading dquote`, " spaces around ", "plain-hex-0123abcd", "a$$b"} {
		if err := UpdateEnv(dir, DatabasePasswordSettings(nil, pw)); err != nil {
			t.Fatal(err)
		}
		env, _ := ReadEnv(dir)
		if env[DatabasePasswordEnv] != pw || env["JWT_KEYS"] != `[{"k":"v"}]` {
			t.Errorf("%q came back as %q", pw, env[DatabasePasswordEnv])
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".env"))
	if !strings.Contains(string(b), "JWT_KEYS=[{\"k\":\"v\"}]\n") {
		t.Errorf("JSON was quoted: %s", b)
	}
}

func TestDatabaseSetupSQL(t *testing.T) {
	env := map[string]string{"FUNCTIONS_DB_PASSWORD": "0123456789abcdef0123", "POSTGRES_PASSWORD": "internal", DatabasePasswordEnv: "it's a $ecret pass"}
	sql, err := databaseSetupSQL(env)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := postgresVerifier("it's a $ecret pass", "internal")
	if strings.Contains(sql, "ecret") || !strings.Contains(sql, "alter role postgres with password '"+v+"'") {
		t.Errorf("postgres password: %s", sql)
	}
	if !strings.Contains(sql, "rolcanlogin and not rolsuper") || !strings.HasPrefix(sql, "set log_statement = 'none';") {
		t.Errorf("sql: %s", sql)
	}
	// An older stack: postgres keeps POSTGRES_PASSWORD.
	delete(env, DatabasePasswordEnv)
	sql, _ = databaseSetupSQL(env)
	if v, _ := postgresVerifier("internal", "internal"); !strings.Contains(sql, v) {
		t.Error("older stack")
	}
	env["POSTGRES_PASSWORD"] = "bad\npassword"
	if _, err := databaseSetupSQL(env); err == nil {
		t.Error("a password with a newline")
	}
}

// An older stack: postgres keeps POSTGRES_PASSWORD, which PrepareEnv copies
// exactly, even one set by hand that needs quoting in .env.
func TestPrepareEnvCopiesTheOldPassword(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("POSTGRES_PASSWORD=\"ab$$cd ef#1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PrepareEnv(dir); err != nil {
		t.Fatal(err)
	}
	env, _ := ReadEnv(dir)
	if env[DatabasePasswordEnv] != "ab$cd ef#1" || env[DatabasePasswordURLEnv] != "ab%24cd%20ef%231" {
		t.Errorf("DATABASE_PASSWORD %q, DATABASE_PASSWORD_URL %q", env[DatabasePasswordEnv], env[DatabasePasswordURLEnv])
	}
}
