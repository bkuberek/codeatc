package tmux_test

import (
	"context"
	"errors"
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

// A running turn counts as a submitted command only when its composer reads empty: a command, or any text, still in
// the input while another turn runs was not submitted (X72).
func TestCommandRunningEmptyOnlyWithAnEmptyComposer(t *testing.T) {
	for _, tc := range []struct {
		fixture string
		want    bool
	}{
		{"claude-2.1.353-default-busy-empty.ansi", true},
		{"codex-0.172.0-real-busy-empty.ansi", true},
		{"claude-2.1.353-real-busy-tip.ansi", true},
		{"review-claude-busy-draft.ansi", false},
		{"review-codex-busy-draft.ansi", false},
		{"codex-0.172.0-real-busy-draft.ansi", false},
		{"review-claude-busy-search.ansi", false},
		{"claude-2.1.353-default-idle-empty.ansi", false},
		{"claude-2.1.353-default-typed-command.ansi", false},
		{"claude-2.1.353-real-dialog-bash.ansi", false},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			if got := tmux.CommandRunningEmpty(commandPromptFixture(t, tc.fixture)); got != tc.want {
				t.Fatalf("CommandRunningEmpty = %v, want %v", got, tc.want)
			}
		})
	}
	compacting := "✻ Compacting conversation…\n\n────\n❯ /compact\n────\n  esc to interrupt"
	if tmux.CommandRunningEmpty(compacting) || tmux.CommandAwaitsEnter(compacting, "/compact") {
		t.Fatal("a running turn with the command still in its input reads as submitted, or as awaiting Enter")
	}
}

// A permission dialog never reads as a command awaiting Enter, whatever it offers.
func TestCommandAwaitsEnterRefusesPermissionDialogs(t *testing.T) {
	for _, fixture := range []string{
		"claude-2.1.353-real-dialog-bash.ansi", "claude-2.1.353-real-dialog-bash-narrow.ansi",
		"claude-2.1.353-real-dialog-create.ansi", "claude-2.1.353-real-dialog-edit.ansi",
		"codex-0.172.0-real-dialog-command.ansi", "codex-0.172.0-real-dialog-edits.ansi",
	} {
		t.Run(fixture, func(t *testing.T) {
			view := commandPromptFixture(t, fixture)
			for _, text := range []string{"/compact", "/compact test", "/1. Yes"} {
				if tmux.CommandAwaitsEnter(view, text) {
					t.Fatalf("CommandAwaitsEnter(%q) = true on a dialog", text)
				}
			}
		})
	}
	if tmux.CommandAwaitsEnter("────\n❯ 1. Yes\n────\n  ? for shortcuts", "/compact") {
		t.Fatal("an option row reads as the command")
	}
}

// The guarded Enter: one Enter only when two captures in a row show exactly the command above an idle prompt,
// and none at all otherwise, even when the screen changes between the captures.
func TestEnterCommandSendsOneEnterOnlyOnASettledExactCommand(t *testing.T) {
	typed := commandPromptFixture(t, "claude-2.1.353-default-typed-command.ansi")
	idle := commandPromptFixture(t, "claude-2.1.353-default-idle-empty.ansi")
	busy := commandPromptFixture(t, "claude-2.1.353-default-busy-empty.ansi")
	other := "────\n❯ /compact test and the owner's words\n────\n  ? for shortcuts"
	for _, tc := range []struct {
		name    string
		screens []string // captures in order; the last repeats
		text    string
		enters  int
		want    error
	}{
		{"exact and settled, then running", []string{typed, typed, busy}, "/compact test", 1, nil},
		{"exact and settled, then empty", []string{typed, typed, idle}, "/compact test", 1, nil},
		{"exact, Enter changes nothing", []string{typed}, "/compact test", 1, tmux.ErrCommandSubmit},
		{"the owner types between the captures", []string{typed, other}, "/compact test", 0, tmux.ErrCommandNoEnter},
		{"other text", []string{other}, "/compact test", 0, tmux.ErrCommandNoEnter},
		{"an empty prompt", []string{idle}, "/compact test", 0, tmux.ErrCommandNoEnter},
		{"a running turn", []string{busy}, "/compact test", 0, tmux.ErrCommandNoEnter},
		{"a dialog", []string{commandPromptFixture(t, "claude-2.1.353-real-dialog-bash.ansi")}, "/compact test", 0, tmux.ErrCommandNoEnter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captures, enters := 0, 0
			screen := func(context.Context) (string, error) {
				view := tc.screens[min(captures, len(tc.screens)-1)]
				captures++
				return view, nil
			}
			keys := func(_ context.Context, keys ...string) error {
				if len(keys) != 1 || keys[0] != "Enter" {
					t.Fatalf("keys %q", keys)
				}
				enters++
				return nil
			}
			err := tmux.EnterCommand(t.Context(), screen, keys, tc.text)
			if enters != tc.enters || (tc.want == nil) != (err == nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("enters=%d err=%v, want %d and %v", enters, err, tc.enters, tc.want)
			}
		})
	}
}

// Claude Code ends a turn with a finished line whose verb is chosen at random, and 2.1.353 can draw one with an
// accented letter ("✻ Sautéed for 40s"). Such a line is a finished turn, not a spinner: an idle pane under it takes
// a command at once (X165).
func TestCommandPromptStateFinishedLineWithAnyLetters(t *testing.T) {
	sauteed := commandPromptFixture(t, "claude-2.1.353-derived-idle-sauteed.ansi")
	for _, tc := range []struct {
		name, view, state string
	}{
		{"Sautéed", sauteed, "the prompt is empty"},
		{"Sautéed with a combining accent", strings.Replace(sauteed, "Sautéed", "Saute\u0301ed", 1), "the prompt is empty"},
		{"Flambéed", strings.Replace(sauteed, "Sautéed", "Flambéed", 1), "the prompt is empty"},
		{"Baked", strings.Replace(sauteed, "Sautéed", "Baked", 1), "the prompt is empty"},
		{"in minutes and seconds", strings.Replace(sauteed, "40s", "1m 40s", 1), "the prompt is empty"},
		{"an accented spinner still runs", strings.Replace(sauteed, "Sautéed for 40s · done 8:45 PM", "Sautéing… (3s · ↓ 1 tokens)", 1), "a turn is running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tmux.CommandPromptState(tc.view); got != tc.state {
				t.Fatalf("CommandPromptState = %q, want %q", got, tc.state)
			}
		})
	}
}
