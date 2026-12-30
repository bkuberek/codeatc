package tmux_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

func commandPromptFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "command-prompts", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCapturedCommandPromptLayouts(t *testing.T) {
	for _, name := range []string{"claude-2.1.353-default-idle-empty.ansi", "claude-2.1.353-hint.ansi", "codex-0.172.0-empty.ansi"} {
		t.Run(name, func(t *testing.T) {
			screen := commandPromptFixture(t, name)
			if !tmux.EmptyCommandPrompt(screen) {
				t.Fatal("refused the captured empty input")
			}
			marker := "❯"
			if strings.HasPrefix(name, "codex") {
				marker = "›"
			}
			for _, draft := range []string{"unsent draft", "\x1b[38;2;2;20;30mcolored draft\x1b[0m", "\x1b[38;5;2mcolored draft\x1b[0m", "\n\nmultiline draft"} {
				dirty := strings.Replace(screen, marker, marker+draft, 1)
				if tmux.EmptyCommandPrompt(dirty) {
					t.Errorf("accepted a draft: %q", draft)
				}
			}
		})
	}
}

// These are synthetic structural variants, not captures of the named provider modes.
// In particular, no background-shell, monitor, vim-mode or queued-message screen
// was available; their text is accepted only outside the known input boundaries.
func TestSyntheticCommandPromptStatusLayouts(t *testing.T) {
	claude := commandPromptFixture(t, "claude-2.1.353-default-idle-empty.ansi")
	codex := commandPromptFixture(t, "codex-0.172.0-empty.ansi")
	for _, tc := range []struct {
		name, screen string
		empty        bool
	}{
		{"claude-background-shell-and-monitor-above-input", "Background shell running\nMonitor running\n" + claude, true},
		{"claude-background-shell-and-monitor-below-border", claude + "2 background tasks · monitor running\n", true},
		{"claude-vim-mode-below-border", claude + "-- INSERT --\n", true},
		{"claude-queued-message-below-border", claude + "1 queued message\n", true},
		{"claude-vim-mode-in-input", strings.Replace(claude, "❯", "❯ [NORMAL]", 1), false},
		{"claude-queued-message-in-input", strings.Replace(claude, "❯", "❯ queued message", 1), false},
		{"codex-background-shell-and-monitor-above-input", "Background shell running\nMonitor running\n" + codex, true},
		{"codex-vim-mode-in-input", strings.Replace(codex, "›", "› [NORMAL]", 1), false},
		{"codex-queued-message-in-input", strings.Replace(codex, "›", "› queued message", 1), false},
		{"codex-unknown-footer-layout", codex + "unknown mode line\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tmux.EmptyCommandPrompt(tc.screen); got != tc.empty {
				t.Fatalf("empty=%v, want %v", got, tc.empty)
			}
		})
	}
}

// Real X59 captures: a working status row above an empty input is a running turn whatever the footer
// shows, and the idle input after a finished turn stays recognized with Codex's right-aligned notice.
func TestRealStatusRowsAboveTheInput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		empty bool
	}{
		{"codex-0.172.0-real-busy-empty.ansi", false},
		{"codex-0.172.0-real-busy-draft.ansi", false},
		{"codex-0.172.0-real-busy-command.ansi", false},
		{"codex-0.172.0-real-busy-narrow.ansi", false},
		{"claude-2.1.353-real-busy-tip.ansi", false},
		{"claude-2.1.353-real-busy-tip-narrow.ansi", false},
		{"claude-2.1.353-real-background-agent.ansi", false},
		{"codex-0.172.0-real-idle-after-turn.ansi", true},
		{"claude-2.1.353-real-idle-after-turn.ansi", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tmux.EmptyCommandPrompt(commandPromptFixture(t, tc.name)); got != tc.empty {
				t.Fatalf("empty input=%v, want %v", got, tc.empty)
			}
		})
	}
}
