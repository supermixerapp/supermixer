package provision

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// A stack's postgres login has a password of its own: the database password
// a project's users connect with (chosen when the project is created, or
// generated), as on supabase.com. Supabase's compose file gives every
// internal role (supabase_admin, the superuser, among them) POSTGRES_PASSWORD;
// that one stays generated and is never shown, and the pooler doesn't let
// superusers in at all (see poolerAuthSQL).

// DatabasePasswordEnv is the stack .env setting with the postgres role's
// password. Stacks from before it have the same password as POSTGRES_PASSWORD
// until it's changed (PrepareEnv copies it).
const DatabasePasswordEnv = "DATABASE_PASSWORD"

// DatabasePasswordURLEnv is the same password percent-encoded, for Studio:
// it puts the password into a connection string as it is (postgresql://
// postgres:<password>@…, for pg-meta), so @ / : # ? or a space would break
// it. pg-meta's driver decodes it. Hex passwords read the same either way.
const DatabasePasswordURLEnv = "DATABASE_PASSWORD_URL"

// Database passwords are 12 to 128 characters of printable ASCII (spaces
// too). ASCII keeps them the same wherever they're typed: SCRAM's SASLprep
// leaves it unchanged, so the verifier Supermixer computes is the one psql
// and other clients check.
const (
	MinDatabasePassword = 12
	MaxDatabasePassword = 128
)

// ValidDatabasePassword says what's wrong with a database password, if anything.
func ValidDatabasePassword(pw string) error {
	if len(pw) < MinDatabasePassword {
		return fmt.Errorf("the database password must be at least %d characters", MinDatabasePassword)
	}
	return databasePasswordChars(pw)
}

// databasePasswordChars is ValidDatabasePassword without the minimum, for a
// stack's existing password (an older stack's may be shorter).
func databasePasswordChars(pw string) error {
	if pw == "" {
		return fmt.Errorf("the stack's .env has no database password")
	}
	if len(pw) > MaxDatabasePassword {
		return fmt.Errorf("the database password can't be longer than %d characters", MaxDatabasePassword)
	}
	for i := 0; i < len(pw); i++ {
		if pw[i] < 0x20 || pw[i] > 0x7e {
			return fmt.Errorf("the database password can only have letters, digits, spaces and the symbols on a standard keyboard")
		}
	}
	return nil
}

// GenerateDatabasePassword makes a database password: 32 hex characters,
// which need no escaping anywhere.
func GenerateDatabasePassword() (string, error) {
	b, err := random(16)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// DatabasePasswordOf is the postgres role's password, from a stack's .env.
func DatabasePasswordOf(env map[string]string) string {
	if pw := env[DatabasePasswordEnv]; pw != "" {
		return pw
	}
	return env["POSTGRES_PASSWORD"]
}

// DatabasePasswordSettings are the .env settings for a stack whose database
// password becomes pw, given its .env now: the password (quoted, as UpdateEnv
// and WriteStack take values), Studio's encoded copy, and the functions'
// login if it's postgres.
func DatabasePasswordSettings(env map[string]string, pw string) map[string]string {
	// The encoded copy has only unreserved characters and %: no quotes needed.
	out := map[string]string{DatabasePasswordEnv: envValue(pw), DatabasePasswordURLEnv: urlPassword(pw)}
	if FunctionsDBAccessOf(env) == DBAccessPostgres {
		next := map[string]string{DatabasePasswordEnv: pw}
		out["FUNCTIONS_DB_LOGIN"] = FunctionsDBLogin(DBAccessPostgres, next) // percent-encoded: no quotes needed
	}
	return out
}

// postgresVerifier is password as Postgres stores it (SCRAM-SHA-256), so the
// password itself never goes into SQL or the stack's logs. The salt comes
// from the stack's internal password and the password, so the same password
// always gives the same verifier: setting it on every start changes nothing
// unless it differs, and the pooler's cached copy stays good.
func postgresVerifier(password, key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("the stack's .env has no POSTGRES_PASSWORD")
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("supermixer database password salt\x00" + password))
	return scramVerifier(password, mac.Sum(nil)[:16])
}

const scramIterations = 4096 // Postgres's default (scram_iterations)

// scramVerifier is RFC 5802's StoredKey and ServerKey, in Postgres's format.
func scramVerifier(password string, salt []byte) (string, error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, scramIterations, sha256.Size)
	if err != nil {
		return "", err
	}
	h := func(msg string) []byte {
		m := hmac.New(sha256.New, salted)
		m.Write([]byte(msg))
		return m.Sum(nil)
	}
	stored := sha256.Sum256(h("Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", scramIterations, b64(salt), b64(stored[:]), b64(h("Server Key"))), nil
}

// urlPassword percent-encodes a password for a URL's user info: everything
// but RFC 3986's unreserved characters, so every client parses it alike.
// Hex passwords come out unchanged.
func urlPassword(pw string) string {
	var b strings.Builder
	for i := 0; i < len(pw); i++ {
		c := pw[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// postgresPasswordSQL sets the postgres role's password unless it already
// is the one in .env.
func postgresPasswordSQL(env map[string]string) (string, error) {
	pw := DatabasePasswordOf(env)
	if err := databasePasswordChars(pw); err != nil {
		return "", err
	}
	v, err := postgresVerifier(pw, env["POSTGRES_PASSWORD"])
	if err != nil {
		return "", err
	}
	// A verifier is base64 and $:, so it needs no quoting.
	return `do $do$
begin
  if (select rolpassword from pg_authid where rolname = 'postgres') is distinct from '` + v + `' then
    alter role postgres with password '` + v + `';
  end if;
end
$do$;
`, nil
}

// poolerAuthSQL makes the pooler (Supavisor) refuse superusers. It looks
// logins up with pgbouncer.get_auth, which Supabase's image defines for any
// role that can log in, supabase_admin included; with the internal password,
// that would be a superuser login on the stack's public ports. Now
// supabase_admin only connects from inside the stack. The rest is the
// image's function as it was.
const poolerAuthSQL = `do $do$
begin
  if to_regnamespace('pgbouncer') is not null then
    execute $f$
create or replace function pgbouncer.get_auth(p_usename text)
 returns table(username text, password text)
 language plpgsql
 security definer
 set search_path to ''
as $function$
begin
    raise debug 'PgBouncer auth request: %', p_usename;

    -- Supermixer: not superusers; they connect from inside the stack only.
    return query
    select
        rolname::text,
        case when rolvaliduntil < now()
            then null
            else rolpassword::text
        end
    from pg_authid
    where rolname=$1 and rolcanlogin and not rolsuper;
end;
$function$
$f$;
  end if;
end
$do$;
`
