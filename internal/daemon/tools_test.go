package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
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

func TestParseVersionRefusesAVersionTooLongToShow(t *testing.T) {
	if got := parseVersion([]byte("claude 2.1.353-" + strings.Repeat("a", 200) + "\n")); got != "" {
		t.Fatalf("parseVersion = %q: a version longer than protocol.MaxCLIVersionLen is unknown", got)
	}
}

// versionScript writes a fake claude that prints version (nothing when it is "") and appends a line to the returned
// log on each `--version` run.
func versionScript(t *testing.T, dir, version string) string {
	t.Helper()
	log := filepath.Join(dir, "runs")
	script(t, dir, "claude", `case "$1" in --version) echo run >> "`+log+`"; [ -n "`+version+`" ] && echo "`+version+` (Claude Code)";; auth) exit 0;; esac`)
	return log
}

func versionRuns(t *testing.T, log string) int {
	t.Helper()
	data, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "run\n")
}

func TestProberKeepsAVersionUntilTheBinaryChangesOrItIsOld(t *testing.T) {
	dir := t.TempDir()
	log := versionScript(t, dir, "2.1.353")
	now := time.Unix(1_800_000_000, 0)
	p := &Prober{Dirs: []string{dir}, Timeout: 5 * time.Second, VersionMaxAge: time.Hour, Now: func() time.Time { return now }}
	ctx := context.Background()

	for range 3 {
		if info := p.Provider(ctx, protocol.ProviderClaude); info.Version != "2.1.353" || info.SignIn != protocol.SignedIn {
			t.Fatalf("claude = %+v", info)
		}
	}
	if runs := versionRuns(t, log); runs != 1 {
		t.Fatalf("--version ran %d times for one binary within the hour, want 1", runs)
	}

	versionScript(t, dir, "2.1.400") // an upgrade replaces the binary: another size
	if info := p.Provider(ctx, protocol.ProviderClaude); info.Version != "2.1.400" {
		t.Fatalf("claude = %+v: a new binary is asked again", info)
	}
	if runs := versionRuns(t, log); runs != 2 {
		t.Fatalf("--version ran %d times, want 2", runs)
	}

	now = now.Add(time.Hour)
	if info := p.Provider(ctx, protocol.ProviderClaude); info.Version != "2.1.400" {
		t.Fatalf("claude = %+v", info)
	}
	if runs := versionRuns(t, log); runs != 3 {
		t.Fatalf("--version ran %d times, want 3: a reading an hour old is read again", runs)
	}
}

func TestProberReportsAnUnreadableVersionAsUnknownAndAsksAgain(t *testing.T) {
	dir := t.TempDir()
	log := versionScript(t, dir, "")
	p := &Prober{Dirs: []string{dir}, Timeout: 5 * time.Second}
	ctx := context.Background()
	for range 2 {
		info := p.Provider(ctx, protocol.ProviderClaude)
		if !info.Present || info.Version != "" || info.SignIn != protocol.SignedIn {
			t.Fatalf("claude = %+v: an unreadable version is unknown, and the CLI is still there and signed in", info)
		}
		if err := info.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if runs := versionRuns(t, log); runs != 2 {
		t.Fatalf("--version ran %d times, want 2: an unknown version is not kept", runs)
	}
}

func TestProberReadsAVersionWithNoSecretInItsEnvironment(t *testing.T) {
	t.Setenv("ATC_TEST_OWN_TOKEN", "placeholder")
	dir := t.TempDir()
	names := filepath.Join(dir, "names")
	script(t, dir, "claude", `case "$1" in --version) env | cut -d= -f1 > "`+names+`"; echo "2.1.353 (Claude Code)";; auth) exit 0;; esac`)
	p := &Prober{Dirs: []string{dir, "/usr/bin", "/bin"}, Timeout: 5 * time.Second,
		Env: func(context.Context) ([]string, error) {
			return []string{"HOME=/home/user", "ATC_TEST_ENV_FILE_TOKEN=placeholder"}, nil
		}}
	if info := p.Provider(context.Background(), protocol.ProviderClaude); info.Version != "2.1.353" {
		t.Fatalf("claude = %+v", info)
	}
	data, err := os.ReadFile(names)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"PATH": true, "LANG": true, "PWD": true, "SHLVL": true, "_": true}
	for _, name := range agentenv.BaseVariables {
		allowed[name] = true
	}
	for _, name := range strings.Fields(string(data)) {
		if !allowed[name] {
			t.Errorf("the version check ran with %s: only the base variables, LANG and PATH may reach it", name)
		}
	}
}
