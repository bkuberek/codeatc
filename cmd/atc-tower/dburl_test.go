package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/bkuberek/codeatc/internal/compat"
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
		{"a blank first line", nil, "  \nsqlite:///x.db\n", "-", "--from -: the first line of standard input is empty"},
		{"a first line over 64 KiB", nil, strings.Repeat("x", maxStdinURL), "-", "--from -: the first line of standard input is longer than 65536 bytes"},
		{"no secrets file and no HOME", nil, "", "secrets", "--from secrets: neither ATC_TOWER_SECRETS_FILE nor HOME is set"},
		{"a missing default secrets file", map[string]string{"HOME": home}, "", "secrets",
			"--from secrets: lstat " + console.DefaultSecretsFile(home) + ": no such file or directory"},
		{"a relative secrets file", map[string]string{console.EnvSecretsFile: "secrets"}, "", "secrets",
			"--from secrets: configuration error: ATC_TOWER_SECRETS_FILE must be an absolute path"},
		{"a secrets file without the URL", map[string]string{console.EnvSecretsFile: withURL}, "", "secrets",
			"--from secrets: " + withURL + " holds no ATC_TOWER_DATABASE_URL"},
		{"a secrets file serve refuses", map[string]string{console.EnvSecretsFile: open}, "", "secrets",
			"--from secrets: configuration error: ATC_TOWER_SECRETS_FILE must have mode 0600"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The environment holds a database URL with a password, which a secrets end never falls back on.
			code, stdout, stderr := invokeWithStdin(t, environ(tt.env), tt.stdin, "db", "copy", "--from", tt.from, "--to", dst)
			if code != 2 || stderr != "atc-tower: db copy: "+tt.stderr+"\n" || stdout != "" {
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

// A URL with a password on the command line, or any value that is neither a form nor a sqlite: or postgres(ql)://
// URL, is refused at once: exit 2, a message that names the flag and the four forms and never the value, nothing
// moved and nothing opened. A URL without a password, or one from a variable, is not refused.
func TestDBCopyRefusesAPasswordOnTheCommandLine(t *testing.T) {
	home := t.TempDir()
	config, data := compat.ConsoleConfigDir(home), compat.ConsoleDataDir(home)
	for _, d := range []compat.Dir{config, data} {
		if err := os.MkdirAll(d.Old, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	srcPath, dstPath := filepath.Join(t.TempDir(), "src.db"), filepath.Join(t.TempDir(), "dst.db")
	src, dst := store.SQLiteURL(srcPath), store.SQLiteURL(dstPath)
	inURL := "postgres://atc_tower:" + password + "@127.0.0.1:1/atc_tower?sslmode=disable"
	refused := func(flag string) string {
		return "atc-tower: db copy: " + flag + " takes secrets, env:NAME, - (the first line of standard input), or a sqlite: or " +
			"postgres:// URL without a password, because every user of this machine can read the command line\n"
	}
	tests := []struct {
		name string
		args []string
		flag string
	}{
		{"user information", []string{"--from", inURL, "--to", dst}, "--from"},
		{"an empty password", []string{"--from", "postgres://atc_tower:@127.0.0.1:1/atc_tower", "--to", dst}, "--from"},
		{"a password parameter", []string{"--from", "postgres://127.0.0.1:1/x?sslmode=disable&password=" + password, "--to", dst}, "--from"},
		{"an sslpassword parameter", []string{"--from", "postgresql://127.0.0.1:1/x?sslpassword=" + password, "--to", dst}, "--from"},
		{"the destination", []string{"--from", src, "--to", inURL}, "--to"},
		{"the destination after standard input", []string{"--from", "-", "--to", inURL}, "--to"},
		{"a key=value connection string", []string{"--from", "host=127.0.0.1 port=1 password=" + password, "--to", dst}, "--from"},
		{"a mistyped secrets", []string{"--from", "secret", "--to", dst}, "--from"},
		{"an uppercase env:", []string{"--from", "ENV:ATC_TEST_SRC", "--to", dst}, "--from"},
		{"env without a colon", []string{"--from", src, "--to", "env"}, "--to"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := environ(map[string]string{"HOME": home, "ATC_TEST_SRC": inURL})
			code, stdout, stderr := invokeWithStdin(t, getenv, src+"\n", append([]string{"db", "copy"}, tt.args...)...)
			if code != 2 || stdout != "" || stderr != refused(tt.flag) {
				t.Fatalf("exit %d, stdout %q, stderr %q, want exit 2 and %q", code, stdout, stderr, refused(tt.flag))
			}
			if strings.Contains(stdout+stderr, password) {
				t.Errorf("db copy printed the password: %q", stderr)
			}
			for _, d := range []compat.Dir{config, data} {
				if _, err := os.Lstat(d.New); !os.IsNotExist(err) {
					t.Fatalf("%s moved (%v)", d.Old, err)
				}
			}
			for _, path := range []string{srcPath, dstPath} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("%s was opened: %v", path, err)
				}
			}
		})
	}
	for name, from := range map[string]string{
		"no password": "postgres://atc_tower@127.0.0.1:1/atc_tower?sslmode=disable",
		"a variable":  "env:ATC_TEST_SRC",
	} {
		t.Run(name, func(t *testing.T) {
			// Nothing listens on port 1, so the copy stops at opening the source, after the command line is accepted.
			code, stdout, stderr := invoke(t, environ(map[string]string{"ATC_TEST_SRC": inURL}), "db", "copy", "--from", from, "--to", dst)
			if code != 1 || strings.Contains(stderr, "takes secrets") || strings.Contains(stdout+stderr, password) {
				t.Fatalf("exit %d, stdout %q, stderr %q, want exit 1 at opening the source", code, stdout, stderr)
			}
		})
	}
}

// --from and --to with the same value are refused before anything opens: exit 2.
func TestDBCopyRefusesTheSameEndTwice(t *testing.T) {
	dstPath := filepath.Join(t.TempDir(), "dst.db")
	for _, end := range []string{"secrets", "env:ATC_TEST_SRC", store.SQLiteURL(dstPath)} {
		code, stdout, stderr := invoke(t, environ(nil), "db", "copy", "--from", end, "--to", end)
		if code != 2 || stdout != "" || stderr != "atc-tower: db copy: --from and --to name the same database\n" {
			t.Errorf("%s twice: exit %d, stdout %q, stderr %q", end, code, stdout, stderr)
		}
	}
	if _, err := os.Stat(dstPath); !os.IsNotExist(err) {
		t.Errorf("the database was opened: %v", err)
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
