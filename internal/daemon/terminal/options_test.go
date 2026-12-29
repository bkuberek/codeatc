package terminal_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// extraDirs makes directories below the rig's home for a launch's add_dirs, and returns their resolved paths.
func extraDirs(t *testing.T, r *rig, names ...string) []string {
	t.Helper()
	var out []string
	for _, name := range names {
		dir := filepath.Join(r.home, "development", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, resolved)
	}
	return out
}

// Claude Code gets one --add-dir with every path, first, so the list ends at --session-id and never takes the prompt.
func TestAClaudeLaunchGetsOneAddDirBeforeItsSessionID(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	dirs := extraDirs(t, r, "a", "b")
	item := r.launchItem(rp, func(l *protocol.LaunchItem) { l.AddDirs = dirs; l.Prompt = "fix it" })
	r.applyLaunch(item)
	bound := decode[protocol.ProviderSessionBound](t, r.waitEvent(protocol.EventSessionProviderSessionBound, 1))
	name := item.Handle
	want := []string{"--add-dir", dirs[0], dirs[1], "--session-id", bound.ProviderSessionID, "--name", name, "--remote-control", name, "--settings", `{"promptSuggestionEnabled":false}`, promptInstruction(r, item)}
	if rec := r.record(); !slices.Equal(rec.Args, want) {
		t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
	}
}

// Codex gets --add-dir per path and -c per allowlisted key, then its own trust of the working directory only, all
// before resume; an added directory gets no trust.
func TestACodexLaunchGetsItsOptionsBeforeResume(t *testing.T) {
	for _, tc := range []struct {
		name, resume, prompt string
	}{
		{"a new thread with a prompt", "", "start"},
		{"a resume with a prompt", "6f1c0000-0000-4000-8000-000000000003", "carry on"},
		{"a resume with no prompt", "6f1c0000-0000-4000-8000-000000000004", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, rp := codexRig(t, "none")
			dirs := extraDirs(t, r, "sibling", "other")
			item := codexItem(r, rp, func(l *protocol.LaunchItem) {
				l.AddDirs = dirs
				l.CodexConfig = protocol.CodexConfig{"project_root_markers": []any{".git", "go.mod"}}
				l.ResumeProviderSessionID, l.Prompt = tc.resume, tc.prompt
			})
			r.applyLaunch(item)
			r.waitEvent(protocol.EventSessionLaunchStarted, 1)
			want := []string{"--no-daemon", "--add-dir", dirs[0], "--add-dir", dirs[1], "-c", `project_root_markers=[".git","go.mod"]`,
				"-c", trustedTable(t, rp.checkout)}
			if tc.resume != "" {
				want = append(want, "resume", tc.resume)
			}
			if tc.prompt != "" {
				want = append(want, promptInstruction(r, item))
			}
			rec := r.record()
			if !slices.Equal(rec.Args, want) {
				t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
			}
			for _, arg := range rec.Args {
				if strings.Contains(arg, "trust_level") && !strings.Contains(arg, trustedTable(t, rp.checkout)) {
					t.Errorf("an added directory is trusted: %q", arg)
				}
			}
		})
	}
}

// A Claude Code resume gets its extra directories before --resume, and no prompt when it has none.
func TestAClaudeResumeWithOptionsAndNoPrompt(t *testing.T) {
	r := newRig(t, fastStart())
	rp := r.newRepo("demo")
	dirs := extraDirs(t, r, "a")
	item := r.launchItem(rp, func(l *protocol.LaunchItem) {
		l.Generation, l.AddDirs, l.ResumeProviderSessionID = 2, dirs, "6f1c0000-0000-4000-8000-000000000005"
	})
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchStarted, 1)
	want := []string{"--add-dir", dirs[0], "--resume", item.ResumeProviderSessionID, "--name", item.Handle, "--remote-control", item.Handle, "--settings", `{"promptSuggestionEnabled":false}`}
	if rec := r.record(); !slices.Equal(rec.Args, want) {
		t.Errorf("the CLI ran with %q, want %q", rec.Args, want)
	}
}

// holdingDiscovery is a discovery whose snapshot holds one live conversation.
type holdingDiscovery struct {
	mu                          sync.Mutex
	provider, providerSessionID string
	lane                        string
}

func (d *holdingDiscovery) NoteLaunch(terminal.Launch) {}

func (d *holdingDiscovery) ConversationHolder(provider, providerSessionID string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lane, provider == d.provider && providerSessionID == d.providerSessionID
}

// A missing directory, a symbolic link into ~/.ssh, a refused path and a conversation a live session holds each fail
// the launch before any tmux session exists.
func TestAddDirsAndConversationFailBeforeTmux(t *testing.T) {
	held := "6f1c0000-0000-4000-8000-0000000000aa"
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, r *rig, l *protocol.LaunchItem)
		code   string
		detail string
	}{
		{"a missing directory", func(_ *testing.T, r *rig, l *protocol.LaunchItem) {
			l.AddDirs = []string{filepath.Join(r.home, "development", "gone")}
		}, protocol.LaunchAddDirMissing, "does not exist"},
		{"a file", func(t *testing.T, r *rig, l *protocol.LaunchItem) {
			file := filepath.Join(r.home, "development", "file")
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			l.AddDirs = []string{file}
		}, protocol.LaunchAddDirMissing, "not a directory"},
		{"a link into ~/.ssh", func(t *testing.T, r *rig, l *protocol.LaunchItem) {
			ssh := filepath.Join(r.home, ".ssh")
			link := filepath.Join(r.home, "development", "keys")
			if err := os.MkdirAll(ssh, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			mustLink(t, ssh, link)
			l.AddDirs = []string{link}
		}, protocol.LaunchAddDirRefused, "~/.ssh"},
		{"the home itself", func(_ *testing.T, r *rig, l *protocol.LaunchItem) { l.AddDirs = []string{r.home} },
			protocol.LaunchAddDirRefused, "home directory"},
		{"a conversation a live session holds", func(_ *testing.T, _ *rig, l *protocol.LaunchItem) {
			l.Generation, l.ResumeProviderSessionID = 2, held
		}, protocol.LaunchConversationInUse, "lane:01JHOLDER000000000000000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, func(o *rigOptions) { o.noBind = true })
			r.cfg.Discovery = &holdingDiscovery{provider: protocol.ProviderClaude, providerSessionID: held, lane: "01JHOLDER000000000000000000"}
			r.handler = terminal.New(r.cfg)
			if err := r.handler.Bind(r.ctx, r.host); err != nil {
				t.Fatal(err)
			}
			rp := r.newRepo("demo")
			item := r.launchItem(rp)
			tc.mutate(t, r, &item)
			r.applyLaunch(item)
			failed := decode[protocol.LaunchFailed](t, r.waitEvent(protocol.EventSessionLaunchFailed, 1))
			if failed.Code != tc.code || !strings.Contains(failed.Detail, tc.detail) {
				t.Errorf("launch_failed = %+v, want %s naming %q", failed, tc.code, tc.detail)
			}
			if sessions, err := r.console.ListSessions(context.Background()); err == nil && len(sessions) != 0 {
				t.Errorf("a failed launch left tmux sessions: %+v", sessions)
			}
			if _, err := os.Stat(filepath.Join(r.state, "fake-record.json")); err == nil {
				t.Error("the CLI ran")
			}
		})
	}
}
