package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/deploy"
	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/setup"
)

func TestSetupMigratesSecretsAndPreservesToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("USER", "alpha")
	host, err := setup.NewHost()
	if err != nil {
		t.Fatal(err)
	}
	env, err := setup.ReadEnvFile(host.ConsoleEnvFile(), deploy.Console.Marker(), deploy.Console.Writer)
	if err != nil {
		t.Fatal(err)
	}
	hash := protocol.Digest("existing-owner-token")
	for name, value := range map[string]string{console.EnvOwnerTokenHash: hash, console.EnvDatabaseURL: "postgres://alpha:sentinel@db.example/console"} {
		if err := env.Set(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.Save(); err != nil {
		t.Fatal(err)
	}
	o, err := parseSetup([]string{"console", "--access", "local", "--machine", "alpha"}, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 2; round++ {
		in := &installer{o: o, host: host, stdout: io.Discard, stderr: io.Discard}
		if err := in.composeEnv(); err != nil {
			t.Fatal(err)
		}
		if in.token != "" || in.cfg.OwnerTokenHash != hash {
			t.Fatal("existing token was replaced")
		}
		if changed, err := in.secrets.Save(); err != nil {
			t.Fatal(err)
		} else if changed != (round == 0) {
			t.Fatal("secrets save is not idempotent")
		}
		if changed, err := in.env.Save(); err != nil {
			t.Fatal(err)
		} else if changed != (round == 0) {
			t.Fatal("environment save is not idempotent")
		}
		raw, err := os.ReadFile(host.ConsoleEnvFile())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), hash) || strings.Contains(string(raw), "sentinel") || strings.Contains(string(raw), console.EnvDatabaseURL+"=") {
			t.Fatal("secret retained in service env")
		}
		if !strings.Contains(string(raw), console.EnvSecretsFile+"=") {
			t.Fatal("secrets path missing from service env")
		}
		secretValues, err := console.ReadSecretsFile(console.DefaultSecretsFile(home))
		if err != nil {
			t.Fatal(err)
		}
		if secretValues[console.EnvOwnerTokenHash] != hash || secretValues[console.EnvDatabaseURL] != in.cfg.DatabaseURL {
			t.Fatal("migration lost secrets")
		}
		cfg, err := console.LoadStartupConfig(func(name string) string {
			if name == "HOME" {
				return home
			}
			if name == "USER" {
				return "alpha"
			}
			return in.env.Values()[name]
		})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.OwnerTokenHash != hash || len(cfg.Warnings) != 0 {
			t.Fatal("migrated service still requires environment secrets")
		}
	}
}
