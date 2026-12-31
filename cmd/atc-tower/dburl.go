package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/store"
)

// The forms of a db copy end that keep its URL off the command line (deployment.md, "The other commands").
const (
	dbFromSecrets = "secrets"
	dbFromEnv     = "env:"
	dbFromStdin   = "-"
)

// maxStdinURL bounds the first line of standard input that `-` reads.
const maxStdinURL = 64 << 10

// dbEnd is one end of db copy: its flag, what the command line gave it, and the URL it resolves to.
type dbEnd struct {
	flag  string
	value string
	url   string
}

// resolve sets the URL of an end that does not read the secrets file. Its errors name the flag and, for env:NAME,
// the variable, never a value. It refuses a URL on the command line that may hold a password, and any other value
// that is not a sqlite: or postgres(ql):// URL, such as a mistyped form.
func (e *dbEnd) resolve(getenv func(string) string, stdin io.Reader) error {
	switch {
	case e.value == dbFromSecrets:
		return nil
	case strings.HasPrefix(e.value, dbFromEnv):
		name := strings.TrimPrefix(e.value, dbFromEnv)
		if name == "" {
			return fmt.Errorf("%s env: needs the name of a variable", e.flag)
		}
		if e.url = getenv(name); e.url == "" {
			return fmt.Errorf("%s: %s is unset or empty", e.flag, name)
		}
		return nil
	case e.value == dbFromStdin:
		u, err := readURLLine(stdin)
		if err != nil {
			return fmt.Errorf("%s -: %w", e.flag, err)
		}
		e.url = u
		return nil
	}
	if mayHoldPassword(e.value) {
		return fmt.Errorf("%s takes secrets, env:NAME, - (the first line of standard input), or a sqlite: or postgres:// URL without a password, because every user of this machine can read the command line", e.flag)
	}
	e.url = e.value
	return nil
}

// resolveSecrets sets the URL of a `secrets` end from ATC_TOWER_DATABASE_URL in the console's secrets file, read
// with the rules of serve and without its environment fallback.
func (e *dbEnd) resolveSecrets(getenv func(string) string) error {
	if e.value != dbFromSecrets {
		return nil
	}
	path, _, err := console.SecretsFilePath(getenv)
	if err != nil {
		return fmt.Errorf("%s secrets: %w", e.flag, err)
	}
	if path == "" {
		return fmt.Errorf("%s secrets: neither %s nor HOME is set", e.flag, console.EnvSecretsFile)
	}
	values, err := console.ReadSecretsFile(path)
	if err != nil {
		return fmt.Errorf("%s secrets: %w", e.flag, err)
	}
	if e.url = values[console.EnvDatabaseURL]; e.url == "" {
		return fmt.Errorf("%s secrets: %s holds no %s", e.flag, path, console.EnvDatabaseURL)
	}
	return nil
}

// readURLLine reads the first line of r, without its line ending. Its errors never hold what it read.
func readURLLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(r, maxStdinURL)).ReadString('\n')
	switch {
	case err == nil:
	case !errors.Is(err, io.EOF):
		return "", errors.New("standard input cannot be read")
	case len(line) == maxStdinURL:
		return "", fmt.Errorf("the first line of standard input is longer than %d bytes", maxStdinURL)
	}
	line = strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(line) == "" {
		return "", errors.New("the first line of standard input is empty")
	}
	return line, nil
}

// mayHoldPassword reports whether a URL given on the command line can carry a password: a Postgres URL with one in
// its user information or in a password or sslpassword parameter, or anything that is not a SQLite or Postgres URL,
// such as a key=value connection string.
func mayHoldPassword(raw string) bool {
	if store.IsSQLiteURL(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return true
	}
	if _, set := u.User.Password(); set {
		return true
	}
	q := u.Query()
	return q.Has("password") || q.Has("sslpassword")
}
