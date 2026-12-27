package agentenv_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
)

func TestSSHAgentRequiresDaemonOptIn(t *testing.T) {
	for _, opt := range []string{"", "0", "true", "1"} {
		for _, goos := range []string{"linux", "darwin"} {
			called := false
			sock := agentenv.SSHAuthSock(t.Context(), map[string]string{agentenv.PassSSHAgent: opt, "SSH_AUTH_SOCK": "/tmp/alpha.sock"}, goos, func(_ context.Context, name string, args ...string) ([]byte, error) {
				called = true
				if name != "launchctl" || len(args) != 2 || args[0] != "getenv" || args[1] != "SSH_AUTH_SOCK" {
					t.Fatal("wrong socket lookup")
				}
				return []byte("/tmp/beta.sock\n"), nil
			})
			if opt != "1" && (sock != "" || called) {
				t.Fatal("socket forwarded without opt-in")
			}
			if opt == "1" && ((goos == "darwin" && (sock != "/tmp/beta.sock" || !called)) || (goos == "linux" && sock != "/tmp/alpha.sock")) {
				t.Fatal("opted-in socket not resolved")
			}
		}
	}
	if sock := agentenv.SSHAuthSock(t.Context(), map[string]string{agentenv.PassSSHAgent: "1"}, "darwin", func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("unavailable") }); sock != "" {
		t.Fatal("failed lookup forwarded socket")
	}
}

func TestProviderEnvironmentCannotEnableSSHAgentFromFile(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "env")
	if err := os.WriteFile(file, []byte("ATCD_PASS_SSH_AGENT=1\nSSH_AUTH_SOCK=/tmp/beta.sock\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		p := agentenv.Policy{Home: home, File: file, GOOS: "linux", Environ: func() []string {
			env := []string{"SSH_AUTH_SOCK=/tmp/alpha.sock", "GPG_AGENT_INFO=/tmp/alpha-gpg.sock"}
			if enabled {
				env = append(env, "ATCD_PASS_SSH_AGENT=1")
			}
			return env
		}}
		env, err := p.Environment(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := agentenv.Lookup(env, "SSH_AUTH_SOCK"); (got != "") != enabled {
			t.Fatal("provider socket opt-in violated")
		}
		if agentenv.Lookup(env, "GPG_AGENT_INFO") != "" {
			t.Fatal("other agent inherited")
		}
	}
}

func TestProviderEnvironmentCancelsSSHAgentLookup(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte("#!/bin/sh\nprintf /tmp/alpha.sock\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := agentenv.Policy{Home: t.TempDir(), GOOS: "darwin", Environ: func() []string { return []string{"ATCD_PASS_SSH_AGENT=1"} }}
	env, err := p.Environment(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if agentenv.Lookup(env, "SSH_AUTH_SOCK") != "" {
		t.Fatal("canceled lookup ran launchctl")
	}
}
