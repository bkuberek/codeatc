package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestParseVersion(t *testing.T) {
	for output, want := range map[string]string{
		"2.1.300 (Claude Code)\n":    "2.1.300",
		"codex-cli 0.80.0\n":         "0.80.0",
		"codex-cli 0.177.3-beta.1\n": "0.177.3-beta.1",
		"version v1.2 build 7":       "1.2",
		"no number here":             "",
		"":                           "",
		"warning: 3 things\n1.4.2\n": "1.4.2",
	} {
		if got := parseVersion([]byte(output)); got != want {
			t.Errorf("parseVersion(%q) = %q, want %q", output, got, want)
		}
	}
}

func script(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestProberFindsToolsAndAsksThemWhatTheyAre(t *testing.T) {
	dir := t.TempDir()
	script(t, dir, "tmux", `echo "tmux 3.3a"`)
	script(t, dir, "claude", `case "$1" in --version) echo "2.1.300 (Claude Code)";; auth) echo "someone@example.com"; exit 0;; esac`)
	script(t, dir, "codex", `case "$1" in --version) echo "codex-cli 0.80.0";; login) echo "Not logged in"; exit 1;; esac`)
	p := &Prober{Dirs: []string{dir}, Timeout: 5 * time.Second}
	ctx := context.Background()

	tmux := p.Tmux(ctx)
	if !tmux.Present || tmux.Version != "3.3a" || tmux.Path != filepath.Join(dir, "tmux") {
		t.Fatalf("tmux = %+v", tmux)
	}
	claude := p.Provider(ctx, protocol.ProviderClaude)
	if !claude.Present || claude.Version != "2.1.300" || claude.SignIn != protocol.SignedIn || claude.Path != filepath.Join(dir, "claude") {
		t.Fatalf("claude = %+v", claude)
	}
	codex := p.Provider(ctx, protocol.ProviderCodex)
	if !codex.Present || codex.Version != "0.80.0" || codex.SignIn != protocol.SignedOut {
		t.Fatalf("codex = %+v", codex)
	}
	for _, info := range []protocol.ProviderInfo{claude, codex} {
		if err := info.Validate(); err != nil {
			t.Fatalf("%s does not validate: %v", info.Provider, err)
		}
	}
}

func TestProberNeverKeepsWhatASignInCheckPrints(t *testing.T) {
	dir := t.TempDir()
	script(t, dir, "claude", `echo "someone@example.com sk-secret-token"; exit 0`)
	info := (&Prober{Dirs: []string{dir}}).Provider(context.Background(), protocol.ProviderClaude)
	for _, text := range []string{info.Path, info.Version, info.SignIn} {
		if strings.Contains(text, "example.com") || strings.Contains(text, "secret") {
			t.Fatalf("provider info %+v holds what the CLI printed", info)
		}
	}
}

func TestProberReportsAMissingToolAsAbsent(t *testing.T) {
	p := &Prober{Dirs: []string{t.TempDir()}}
	if tmux := p.Tmux(context.Background()); tmux.Present {
		t.Fatalf("tmux = %+v", tmux)
	}
	info := p.Provider(context.Background(), protocol.ProviderCodex)
	if info.Present || info.SignIn != protocol.SignedUnknown {
		t.Fatalf("codex = %+v", info)
	}
	if err := info.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestProberDoesNotRunWhatIsNotExecutable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := &Prober{Dirs: []string{dir}}
	if _, ok := p.Lookup("tmux"); ok {
		t.Fatal("a file with no execute bit was taken for a tool")
	}
	if _, ok := p.Lookup("claude"); ok {
		t.Fatal("a directory was taken for a tool")
	}
}

func TestProberLimitsATimeToACommand(t *testing.T) {
	dir := t.TempDir()
	script(t, dir, "claude", `sleep 30`)
	p := &Prober{Dirs: []string{dir, "/usr/bin", "/bin"}, Timeout: 150 * time.Millisecond}
	start := time.Now()
	info := p.Provider(context.Background(), protocol.ProviderClaude)
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("a command that never ends took %v", took)
	}
	if !info.Present || info.Version != "" || info.SignIn != protocol.SignedUnknown {
		t.Fatalf("claude = %+v: a timeout is unknown, not signed out", info)
	}
}

func TestSignInOfAMissingSubcommandIsUnknown(t *testing.T) {
	for name, tt := range map[string]struct {
		result RunResult
		err    error
		want   string
	}{
		"exit 0":                {RunResult{ExitCode: 0}, nil, protocol.SignedIn},
		"exit 1":                {RunResult{ExitCode: 1, Output: []byte("Not logged in")}, nil, protocol.SignedOut},
		"unknown command":       {RunResult{ExitCode: 2, Output: []byte("error: unknown command 'auth'")}, nil, protocol.SignedUnknown},
		"unrecognized":          {RunResult{ExitCode: 2, Output: []byte("Unrecognized subcommand: login")}, nil, protocol.SignedUnknown},
		"python invalid choice": {RunResult{ExitCode: 2, Output: []byte("invalid choice: 'login'")}, nil, protocol.SignedUnknown},
		"could not run":         {RunResult{}, context.DeadlineExceeded, protocol.SignedUnknown},
	} {
		if got := signIn(tt.result, tt.err); got != tt.want {
			t.Errorf("%s: signIn = %s, want %s", name, got, tt.want)
		}
	}
}

func TestToolDirsPutsThePathFirstAndAddsTheRest(t *testing.T) {
	t.Setenv("PATH", "/odd/bin:/usr/bin:/odd/bin:")
	dirs := ToolDirs("/home/user")
	if dirs[0] != "/odd/bin" || dirs[1] != "/usr/bin" || dirs[2] != "/home/user/.local/share/mise/shims" {
		t.Fatalf("dirs = %v: the daemon's own PATH comes first, then the mise shims", dirs)
	}
	if !slices.Contains(dirs, "/opt/homebrew/bin") || !slices.Contains(dirs, "/usr/local/bin") {
		t.Fatalf("dirs = %v", dirs)
	}
	seen := map[string]bool{}
	for _, dir := range dirs {
		if dir == "" || seen[dir] {
			t.Fatalf("dirs = %v holds an empty or repeated entry", dirs)
		}
		seen[dir] = true
	}
}

func TestExecRunPassesToolDirsAsPath(t *testing.T) {
	dir := t.TempDir()
	script(t, dir, "tool", `echo "$PATH"`)
	p := &Prober{Dirs: []string{dir, "/usr/bin"}}
	result, err := p.run(context.Background(), filepath.Join(dir, "tool"))
	if err != nil || strings.TrimSpace(string(result.Output)) != dir+":/usr/bin" {
		t.Fatalf("result = %q (%v)", result.Output, err)
	}
}

func TestProberFindsAToolUnderTheNameItStandsFor(t *testing.T) {
	dir := t.TempDir()
	script(t, dir, "atc-demo-claude", `case "$1" in --version) echo "2.1.300 (Claude Code)";; auth) exit 0;; esac`)
	p := &Prober{Dirs: []string{dir}, Timeout: 5 * time.Second, Names: map[string]string{protocol.ProviderClaude: "atc-demo-claude"}}
	claude := p.Provider(context.Background(), protocol.ProviderClaude)
	if !claude.Present || claude.Version != "2.1.300" || claude.Path != filepath.Join(dir, "atc-demo-claude") {
		t.Fatalf("claude = %+v", claude)
	}
	if _, ok := p.Lookup(protocol.ProviderCodex); ok {
		t.Fatal("a tool with no name of its own and no executable was found")
	}
}
