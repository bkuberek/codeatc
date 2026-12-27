package agentenv_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
)

func TestTheEnvironmentIsTheBaseThePathAndTheEnvFile(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "env")
	if err := os.WriteFile(file, []byte("# roots\nCODEX_HOME=/srv/codex\nHOME=/home/user/other-home\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := agentenv.Policy{Home: home, File: file, GOOS: "linux", Environ: func() []string {
		return []string{"HOME=" + home, "USER=alpha", "ATC_TOWER_DATABASE_URL=sentinel-db", "DISPLAY=:1", "PATH=/sentinel/bin"}
	}}
	env, err := p.Environment(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"sentinel", "DISPLAY="} {
		if strings.Contains(strings.Join(env, "\n"), banned) {
			t.Errorf("the environment holds %s", strings.TrimSuffix(banned, "="))
		}
	}
	if got := agentenv.Lookup(env, "PATH"); got != agentenv.PathList(home, "linux") {
		t.Errorf("PATH = %q", got)
	}
	// The env file overrides the base, as it does for a launch.
	if agentenv.Lookup(env, "HOME") != "/home/user/other-home" || agentenv.Lookup(env, "CODEX_HOME") != "/srv/codex" || agentenv.Lookup(env, "USER") != "alpha" {
		t.Errorf("env = %v", env)
	}
	if agentenv.Lookup(env, "LANG") != agentenv.DefaultLang {
		t.Error("LANG has no default")
	}
	names := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	if want := []string{"HOME", "USER", "LANG", "PATH", "CODEX_HOME"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
}

func TestALooseEnvFileIsRefusedWithoutItsValues(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "env")
	if err := os.WriteFile(file, []byte("SECRET=sentinel-value\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := agentenv.Policy{Home: home, File: file}.Environment(t.Context())
	if !errors.Is(err, agentenv.ErrLooseFile) || strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("err = %v", err)
	}
	if err := os.WriteFile(file, []byte("not a pair sentinel-line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (agentenv.Policy{Home: home, File: file}).Environment(t.Context()); err == nil || strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("err = %v", err)
	}
}

func TestClaudesRootFollowsItsConfigDir(t *testing.T) {
	if got := agentenv.ClaudeRoot(nil, "/home/user"); got != "/home/user/.claude" {
		t.Errorf("root = %q", got)
	}
	if got := agentenv.ClaudeConfigFile(nil, "/home/user"); got != "/home/user/.claude.json" {
		t.Errorf("config = %q", got)
	}
	env := []string{"CLAUDE_CONFIG_DIR=/srv/claude"}
	if agentenv.ClaudeRoot(env, "/home/user") != "/srv/claude" || agentenv.ClaudeConfigFile(env, "/home/user") != "/srv/claude/.claude.json" {
		t.Error("CLAUDE_CONFIG_DIR is not the root")
	}
}
