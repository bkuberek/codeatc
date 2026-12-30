package tmux_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

// After an attempt that was not confirmed, the console presses Enter only on exactly the command, unsent, in a
// recognized composer above an idle footer: never on other text, a cut-short command, a placeholder or a screen it
// cannot read.
func TestCommandAwaitsEnterOnlyOnExactlyTheCommand(t *testing.T) {
	typed := commandPromptFixture(t, "claude-2.1.353-default-typed-command.ansi")
	wrapped := commandPromptFixture(t, "claude-2.1.353-real-wrapped-command.ansi")
	codex := commandPromptFixture(t, "codex-0.172.0-real-compact-popup-under-output.ansi")
	for _, tc := range []struct {
		name, view, text string
		want             bool
	}{
		{"the whole command", typed, "/compact test", true},
		{"a wrapped command", wrapped, realWrappedCommand, true},
		{"Codex's complete popup", codex, "/compact", true},
		{"more text than the command", typed, "/compact", false},
		{"a command cut short", typed, "/compact test and more", false},
		{"another command", typed, "/rename test", false},
		{"Codex with other instructions", codex, "/compact keep the plan", false},
		{"Codex's popup for another command", commandPromptFixture(t, "codex-0.172.0-real-slash-popup.ansi"), "/compact", false},
		{"an empty prompt", commandPromptFixture(t, "claude-2.1.353-default-idle-empty.ansi"), "/compact", false},
		{"a dim suggestion", commandPromptFixture(t, "claude-2.1.353-real-prompt-suggestion.ansi"), "a to-do list in plain HTML and JavaScript", false},
		{"a running turn", commandPromptFixture(t, "claude-2.1.353-default-busy-empty.ansi"), "/compact", false},
		{"a scrolled composer", commandPromptFixture(t, "claude-2.1.353-real-scrolled-command.ansi"), realWrappedCommand, false},
		{"history search", commandPromptFixture(t, "claude-2.1.353-vim-normal-history-search.ansi"), "/compact", false},
		{"no footer", "────\n❯ /compact\n────\n", "/compact", false},
		{"no screen", "", "/compact", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tmux.CommandAwaitsEnter(tc.view, tc.text); got != tc.want {
				t.Fatalf("CommandAwaitsEnter = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCommandScreenSubmittedAndPromptState(t *testing.T) {
	for _, tc := range []struct {
		fixture, state string
		submitted      bool
	}{
		{"claude-2.1.353-default-idle-empty.ansi", "the prompt is empty", true},
		{"claude-2.1.353-real-prompt-suggestion.ansi", "the prompt is empty", true},
		{"claude-2.1.353-default-busy-empty.ansi", "a turn is running", true},
		{"codex-0.172.0-real-busy-empty.ansi", "a turn is running", true},
		{"claude-2.1.353-default-typed-command.ansi", "the input holds text", false},
		{"claude-2.1.353-real-suggestion-typed-draft.ansi", "the input holds text", false},
		{"claude-2.1.353-vim-normal-history-search.ansi", "history search is open", false},
		{"claude-2.1.353-real-dialog-bash.ansi", "the prompt is not recognized", false},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			view := commandPromptFixture(t, tc.fixture)
			if got := tmux.CommandPromptState(view); got != tc.state {
				t.Fatalf("CommandPromptState = %q, want %q", got, tc.state)
			}
			if got := tmux.CommandScreenSubmitted(view); got != tc.submitted {
				t.Fatalf("CommandScreenSubmitted = %v, want %v", got, tc.submitted)
			}
		})
	}
	if state := tmux.CommandPromptState("────\n❯ secret draft\n────\n? for shortcuts"); strings.Contains(state, "secret") {
		t.Fatalf("the state quotes the input: %q", state)
	}
}
