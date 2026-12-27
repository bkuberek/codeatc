package console_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestStartupSecretsFileAndEnvironmentMigration(t *testing.T) {
	home := t.TempDir()
	path := console.DefaultSecretsFile(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	hash := protocol.Digest("file-token")
	content := "# bootstrap\nATC_TOWER_OWNER_TOKEN_HASH='" + hash + "'\nATC_TOWER_DATABASE_URL='postgres://alpha:sentinel-password@db.example/console'\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"HOME": home, "USER": "alpha", console.EnvMode: "local"}
	cfg, err := console.LoadStartupConfig(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OwnerTokenHash != hash || !strings.Contains(cfg.DatabaseURL, "sentinel-password") || len(cfg.Warnings) != 0 {
		t.Fatal("file secrets not loaded")
	}
	env[console.EnvOwnerTokenHash] = protocol.Digest("env-token")
	env[console.EnvDatabaseURL] = "postgres://env@db.example/console"
	cfg, err = console.LoadStartupConfig(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OwnerTokenHash != hash || len(cfg.Warnings) != 2 {
		t.Fatal("file must win and both environment secrets must warn")
	}
	for _, warning := range cfg.Warnings {
		if strings.Contains(warning, hash) || strings.Contains(warning, "sentinel-password") {
			t.Fatal("warning leaked a secret")
		}
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := console.LoadStartupConfig(lookup(env)); err == nil {
		t.Fatal("unsafe default file fell back to environment secrets")
	} else if strings.Count(err.Error(), "configuration error:") != 1 {
		t.Fatal("configuration error prefix must appear exactly once")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	cfg, err = console.LoadStartupConfig(lookup(env))
	if err != nil || cfg.OwnerTokenHash != env[console.EnvOwnerTokenHash] || len(cfg.Warnings) != 2 {
		t.Fatal("environment fallback failed")
	}
	env[console.EnvSecretsFile] = path
	if _, err := console.LoadStartupConfig(lookup(env)); err == nil {
		t.Fatal("explicit missing file accepted")
	}
	env[console.EnvSecretsFile] = "relative"
	if _, err := console.LoadStartupConfig(lookup(env)); err == nil {
		t.Fatal("relative secrets file accepted")
	}
}

func TestSecretsFileRefusesUnsafeFilesAndMalformedContent(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		mode          os.FileMode
	}{
		{"group-readable", "ATC_TOWER_OWNER_TOKEN_HASH='sentinel'\n", 0o640},
		{"world-readable", "ATC_TOWER_OWNER_TOKEN_HASH='sentinel'\n", 0o604},
		{"owner-executable", "ATC_TOWER_OWNER_TOKEN_HASH='sentinel'\n", 0o700},
		{"bare", "ATC_TOWER_OWNER_TOKEN_HASH=sentinel\n", 0o600},
		{"unknown", "UNSUPPORTED='sentinel'\n", 0o600},
		{"lost-key", "sentinel\n", 0o600},
		{"embedded-quote", "ATC_TOWER_DATABASE_URL='sentinel'bad'\n", 0o600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "secrets")
			if err := os.WriteFile(path, []byte(tc.content), tc.mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatal(err)
			}
			_, err := console.ReadSecretsFile(path)
			if err == nil || strings.Contains(err.Error(), "sentinel") {
				t.Fatal("unsafe content accepted or echoed")
			}
		})
	}
	dir := t.TempDir()
	if _, err := console.ReadSecretsFile(dir); err == nil {
		t.Fatal("directory accepted")
	}
	path := filepath.Join(dir, "secrets")
	if err := os.WriteFile(path, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := console.ReadSecretsFile(link); err == nil {
		t.Fatal("symlink accepted")
	}
}
