package tmux_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// compactScreen is the bottom of a Claude Code 2.1.353 pane, laid out as a /compact typed at the prompt showed it
// (session-discovery.md, "Visible prompt fallback"), with the status row given.
func compactScreen(status string) string {
	rule := strings.Repeat("─", 60)
	return strings.Join([]string{
		"❯ Write a paragraph about radar.",
		"● Radar sends out pulses and listens for their echoes.",
		"❯ /compact",
		status,
		rule,
		"❯ ",
		rule,
		"  ⏵⏵ bypass permissions on (shift+tab to cycle)",
	}, "\n")
}

func TestCompactingReadsClaudeCodesCompactionSpinner(t *testing.T) {
	tests := []struct {
		name   string
		screen string
		want   bool
	}{
		{"the compaction spinner", compactScreen("✻ Compacting conversation… (4s · ↓ 641 tokens)"), true},
		{"another spinner glyph, at its start", compactScreen("· Compacting conversation… (0s)"), true},
		{"styled", compactScreen("\x1b[38;5;174m✶\x1b[39m \x1b[1mCompacting conversation…\x1b[22m (1s · ↓ 69 tokens)"), true},
		{"a turn's spinner", compactScreen("✻ Crunching… (4s · ↓ 641 tokens)"), false},
		{"the finished compaction", compactScreen("  ⎿  Compacted (ctrl+o to see full summary)"), false},
		{"a finished turn", compactScreen("✻ Worked for 13s · done 1:14 PM"), false},
		{"conversation quoting the words", compactScreen("● Compacting conversation… is what the spinner says."), false},
		{"an empty screen", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tmux.Compacting(tc.screen); got != tc.want {
				t.Errorf("Compacting() = %v, want %v", got, tc.want)
			}
		})
	}
}
