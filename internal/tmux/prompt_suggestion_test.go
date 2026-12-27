package tmux_test

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

func TestCapturedPromptSuggestions(t *testing.T) {
	suggestion := commandPromptFixture(t, "claude-2.1.353-real-prompt-suggestion.ansi")
	typed := commandPromptFixture(t, "claude-2.1.353-real-suggestion-typed-draft.ansi")
	// Derived cases retain the captured styling but insert a draft, or drop SGR
	// as NO_COLOR does. They are not additional live captures.
	withDraft := strings.Replace(suggestion, "❯\u00a0", "❯\u00a0owner draft", 1)
	plain := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(suggestion, "")
	for _, tc := range []struct {
		name, view  string
		empty, text bool
	}{
		{"Claude suggestion", suggestion, true, false},
		{"Claude typed text", typed, false, true},
		{"typed text followed by suggestion", withDraft, false, true},
		{"unstyled suggestion remains input", plain, false, true},
		{"Codex hint", commandPromptFixture(t, "codex-0.172.0-real-idle-placeholder.ansi"), true, false},
		{"unknown layout", "unrecognized dialog\n\x1b[2msuggested text\x1b[0m", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tmux.EmptyCommandPrompt(tc.view); got != tc.empty {
				t.Errorf("empty=%v, want %v", got, tc.empty)
			}
			if got := tmux.InputHasText(tc.view); got != tc.text {
				t.Errorf("text=%v, want %v", got, tc.text)
			}
		})
	}
}

func TestClearCapturedSuggestionSendsNoKeys(t *testing.T) {
	suggestion := commandPromptFixture(t, "claude-2.1.353-real-prompt-suggestion.ansi")
	for _, view := range []string{suggestion, "unrecognized dialog\n\x1b[2msuggested text\x1b[0m"} {
		preview, err := tmux.ClearInput(t.Context(), func(context.Context) (string, error) {
			return view, nil
		}, func(context.Context, ...string) error {
			t.Fatal("sent keys to a suggestion or unknown layout")
			return nil
		})
		if preview != "" || (view == suggestion && err != nil) || (view != suggestion && !errors.Is(err, tmux.ErrCommandInput)) {
			t.Fatalf("preview=%q err=%v", preview, err)
		}
	}
}
