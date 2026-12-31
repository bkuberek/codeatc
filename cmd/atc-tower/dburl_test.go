package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/store"
)

// migratedSQLite makes an empty, migrated SQLite database and returns its URL.
func migratedSQLite(t *testing.T) string {
	t.Helper()
	u := store.SQLiteURL(filepath.Join(t.TempDir(), "src", "atc-tower.db"))
	s, err := store.Open(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return u
}

// writeSecrets writes a console secrets file with the given content and mode, and returns its path.
func writeSecrets(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secrets")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// A secrets end reads ATC_TOWER_DATABASE_URL from the console's secrets file, and copies (deployment.md, "The other
// commands").
func TestDBCopyFromTheSecretsFile(t *testing.T) {
	src := migratedSQLite(t)
	secrets := writeSecrets(t, "# the console's secrets\n"+console.EnvDatabaseURL+"='"+src+"'\n", 0o600)
	dst := store.SQLiteURL(filepath.Join(t.TempDir(), "dst", "atc-tower.db"))
	code, stdout, stderr := invoke(t, environ(map[string]string{console.EnvSecretsFile: secrets}),
		"db", "copy", "--from", "secrets", "--to", dst)
	if code != 0 || !strings.Contains(stdout, "copied 0 rows from sqlite to sqlite") || stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// Standard input gives the URL of either end, from its first line.
func TestDBCopyToStandardInput(t *testing.T) {
	src := migratedSQLite(t)
	dst := store.SQLiteURL(filepath.Join(t.TempDir(), "dst", "atc-tower.db"))
	code, stdout, stderr := invokeWithStdin(t, environ(map[string]string{"ATC_TEST_SRC": src}), dst+"\r\nignored\n",
		"db", "copy", "--from", "env:ATC_TEST_SRC", "--to", "-")
	if code != 0 || !strings.Contains(stdout, "copied 0 rows") || stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// An end that gives no URL is a wrong command line: exit 2, a message that names the flag and never a value, and
// nothing opened.
func TestDBCopyRefusesAnEndWithoutAURL(t *testing.T) {
	home := t.TempDir()
	withURL := writeSecrets(t, console.EnvOwnerTokenHash+"='"+strings.Repeat("a", 64)+"'\n", 0o600)
	open := writeSecrets(t, console.EnvDatabaseURL+"='postgres://u:"+password+"@127.0.0.1:1/x'\n", 0o644)
	dstPath := filepath.Join(t.TempDir(), "dst.db")
	dst := store.SQLiteURL(dstPath)
	tests := []struct {
		name   string
		env    map[string]string
		stdin  string
		from   string
		stderr string
	}{
		{"an unset variable", nil, "", "env:ATC_TEST_UNSET", "--from: ATC_TEST_UNSET is unset or empty"},
		{"no variable name", nil, "", "env:", "--from env: needs the name of a variable"},
		{"an empty standard input", nil, "", "-", "--from -: the first line of standard input is empty"},
		{"a blank first line", nil, "  \nsqlite:///x.db\n", "-", "the first line of standard input is empty"},
		{"no secrets file and no HOME", nil, "", "secrets", "neither ATC_TOWER_SECRETS_FILE nor HOME is set"},
		{"a missing default secrets file", map[string]string{"HOME": home}, "", "secrets", "--from secrets: "},
		{"a relative secrets file", map[string]string{console.EnvSecretsFile: "secrets"}, "", "secrets", "must be an absolute path"},
		{"a secrets file without the URL", map[string]string{console.EnvSecretsFile: withURL}, "", "secrets", "holds no ATC_TOWER_DATABASE_URL"},
		{"a secrets file serve refuses", map[string]string{console.EnvSecretsFile: open}, "", "secrets", "must have mode 0600"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The environment holds a database URL with a password, which a secrets end never falls back on.
			code, stdout, stderr := invokeWithStdin(t, environ(tt.env), tt.stdin, "db", "copy", "--from", tt.from, "--to", dst)
			if code != 2 || !strings.Contains(stderr, tt.stderr) || stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q, want exit 2 and %q", code, stdout, stderr, tt.stderr)
			}
			if strings.Contains(stderr, password) {
				t.Errorf("the message holds the password: %q", stderr)
			}
			if _, err := os.Stat(dstPath); !os.IsNotExist(err) {
				t.Errorf("the destination was opened: %v", err)
			}
		})
	}
	if code, _, stderr := invoke(t, environ(nil), "db", "copy", "--from", "-", "--to", "-"); code != 2 ||
		!strings.Contains(stderr, "only one of --from and --to") {
		t.Errorf("- on both ends: exit %d, stderr %q", code, stderr)
	}
}

// A URL with a password on the command line still works in this release, after a warning that names the flag and
// never the URL; one without a password, or from a variable, draws no warning.
func TestDBCopyWarnsOfAPasswordOnTheCommandLine(t *testing.T) {
	dst := store.SQLiteURL(filepath.Join(t.TempDir(), "dst.db"))
	inURL := "postgres://atc_tower:" + password + "@127.0.0.1:1/atc_tower?sslmode=disable"
	tests := []struct {
		name string
		args []string
		warn string
	}{
		{"user information", []string{"--from", inURL, "--to", dst}, "the URL of --from may hold a password"},
		{"a password parameter", []string{"--from", "postgres://127.0.0.1:1/x?sslmode=disable&password=" + password, "--to", dst}, "the URL of --from"},
		{"the destination", []string{"--from", "env:ATC_TEST_SRC", "--to", inURL}, "the URL of --to may hold a password"},
		{"a key=value connection string", []string{"--from", "host=127.0.0.1 port=1 password=" + password, "--to", dst}, "the URL of --from"},
		{"no password", []string{"--from", "postgres://atc_tower@127.0.0.1:1/atc_tower?sslmode=disable", "--to", dst}, ""},
		{"a variable", []string{"--from", "env:ATC_TEST_SRC", "--to", dst}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Nothing listens on port 1, so every copy stops at opening a Postgres end, after the warning.
			code, stdout, stderr := invoke(t, environ(map[string]string{"ATC_TEST_SRC": inURL}), append([]string{"db", "copy"}, tt.args...)...)
			if code != 1 {
				t.Fatalf("exit %d, stdout %q, stderr %q, want 1", code, stdout, stderr)
			}
			if tt.warn == "" && strings.Contains(stderr, "warning") || tt.warn != "" && !strings.Contains(stderr, "warning: "+tt.warn) {
				t.Errorf("stderr %q, want the warning %q", stderr, tt.warn)
			}
			if strings.Contains(stdout+stderr, password) {
				t.Errorf("db copy printed the password: %q", stderr)
			}
		})
	}
}

func TestMayHoldPassword(t *testing.T) {
	for raw, want := range map[string]bool{
		"sqlite:///home/user/atc-tower.db":                          false,
		"postgres://atc_tower@db.example.internal/atc_tower":        false,
		"postgresql://db.example.internal/atc_tower?sslmode=prefer": false,
		"postgres://atc_tower:@db.example.internal/atc_tower":       true,
		"postgres://atc_tower:secret@db.example.internal/atc_tower": true,
		"postgres://db.example.internal/x?password=secret":          true,
		"postgres://db.example.internal/x?sslpassword=secret":       true,
		"host=db.example.internal user=atc_tower":                   true,
		"mysql://db.example.internal/x":                             true,
		"postgres://%zz":                                            true,
	} {
		if got := mayHoldPassword(raw); got != want {
			t.Errorf("mayHoldPassword(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestReadURLLine(t *testing.T) {
	if got, err := readURLLine(strings.NewReader("sqlite:///x.db")); err != nil || got != "sqlite:///x.db" {
		t.Errorf("a line without an ending = %q, %v", got, err)
	}
	if _, err := readURLLine(strings.NewReader(strings.Repeat("x", maxStdinURL+10))); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Errorf("a long line: %v", err)
	}
	if _, err := readURLLine(iotest.ErrReader(os.ErrClosed)); err == nil || err.Error() != "standard input cannot be read" {
		t.Errorf("a read error: %v", err)
	}
}
