package main

import (
	"bytes"
	"errors"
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

func TestX151FailedPreflightDoesNotPrintUnsavedToken(t *testing.T) {
	box := setupSandbox(t)
	home := box.Home
	t.Setenv("HOME", home)
	t.Setenv("USER", "alpha")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	f, err := setup.ReadEnvFile(console.DefaultSecretsFile(home), deploy.Console.Marker(), deploy.Console.Writer)
	if err != nil {
		t.Fatal(err)
	}
	oldHash := protocol.Digest("placeholder-owner-token")
	if err := f.Set(console.EnvOwnerTokenHash, oldHash); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Save(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.Path())
	if err != nil {
		t.Fatal(err)
	}
	prev := selfPath
	selfPath = func() (string, error) { return "", errors.New("binary lookup failed") }
	t.Cleanup(func() { selfPath = prev })
	o, err := parseSetup([]string{"console", "--access", "local", "--machine", "alpha", "--new-token", "--listen", setupListen(t)}, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runSetup(t.Context(), o, &out, io.Discard); err == nil {
		t.Fatal("preflight should fail")
	}
	after, err := os.ReadFile(f.Path())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("fixture's stored digest unexpectedly changed")
	}
	if strings.Contains(out.String(), "The owner token") {
		t.Fatal("setup advertised a fresh owner token although it never saved that token's digest")
	}
}
