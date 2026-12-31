package usage

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// SessionLoginsFile is the file in atcd's state directory that keeps, by Claude session, the login the session
// started under, so that a restart of atcd keeps the sessions of an earlier login on that login (metrics.md,
// "Claude status line drop file"). It holds keyed digests and plans only, never a secret or an account name.
const SessionLoginsFile = "claude-session-logins.json"

// sessionLogins is the content of SessionLoginsFile.
type sessionLogins struct {
	// Secret is a keyed digest of the console secret the keys were derived with; never the secret itself.
	Secret string `json:"secret"`
	// Current is the key of the Claude login detected at the last pass, under that secret.
	Current string `json:"current"`
	// Sessions holds each session's login: its key ("" when no login was detected at its first file) and plan.
	Sessions map[string]sessionLogin `json:"sessions"`
}

// sessionLogin is the Claude login a session started under.
type sessionLogin struct {
	Key  string `json:"key"`
	Plan string `json:"plan,omitempty"`
}

// secretMark returns a keyed digest that tells whether the console secret has changed, without storing it.
func secretMark(secret string) string {
	return subscriptionDigest(secret, "codeatc-session-logins-v1")
}

// loadSessionLogins reads the stored session logins. A missing or unreadable file starts empty.
func loadSessionLogins(path string) (sessionLogins, error) {
	empty := sessionLogins{Sessions: map[string]sessionLogin{}}
	if path == "" {
		return empty, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	var stored sessionLogins
	if err := json.Unmarshal(raw, &stored); err != nil {
		return empty, err
	}
	if stored.Sessions == nil {
		stored.Sessions = map[string]sessionLogin{}
	}
	return stored, nil
}

// saveSessionLogins writes the session logins with mode 0600, through a temporary file and a rename, so a crash
// never leaves half a file.
func saveSessionLogins(path string, logins sessionLogins) error {
	raw, err := json.Marshal(logins)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+SessionLoginsFile+"-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
