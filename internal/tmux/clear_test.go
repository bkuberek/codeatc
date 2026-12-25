package tmux_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

func TestClearCapturedInput(t *testing.T) {
	idle := commandPromptFixture(t, "claude-2.1.353-default-idle-empty.ansi")
	draft := commandPromptFixture(t, "claude-2.1.353-real-k-draft.before.txt")
	codex := commandPromptFixture(t, "codex-0.172.0-empty.ansi")
	for _, tc := range []struct {
		name    string
		views   []string
		keys    []string
		refused bool
	}{
		{"captured Claude draft", []string{draft, idle}, []string{"C-u"}, false},
		{"captured Codex with draft", []string{strings.Replace(codex, "›", "› old draft", 1), codex}, []string{"C-u"}, false},
		{"already empty", []string{idle}, nil, false},
		{"spaces", []string{"❯   ", idle}, []string{"C-u"}, false},
		{"search", []string{commandPromptFixture(t, "claude-2.1.353-vim-normal-history-search.ansi"), idle}, []string{"Escape"}, false},
		{"inline search", []string{commandPromptFixture(t, "claude-2.1.353-real-g-nd-hist.after.txt"), idle}, []string{"Escape"}, false},
		{"busy", []string{commandPromptFixture(t, "claude-2.1.353-default-busy-empty.ansi")}, nil, true},
		{"unknown", []string{"unknown dialog"}, nil, true},
		{"ignored clear", []string{draft, draft}, []string{"C-u"}, true},
		{"started working", []string{draft, commandPromptFixture(t, "claude-2.1.353-default-busy-empty.ansi")}, []string{"C-u"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			var sent []string
			cleared, err := tmux.ClearInput(t.Context(), func(context.Context) (string, error) {
				view := tc.views[min(reads, len(tc.views)-1)]
				reads++
				return view, nil
			}, func(_ context.Context, keys ...string) error {
				if len(keys) != 1 || reads == 0 {
					t.Fatalf("unverified or bundled keys: %v", keys)
				}
				sent = append(sent, keys...)
				return nil
			})
			if errors.Is(err, tmux.ErrCommandInput) != tc.refused || !reflect.DeepEqual(sent, tc.keys) {
				t.Fatalf("cleared=%q keys=%v err=%v", cleared, sent, err)
			}
		})
	}
}

func TestClearPreviewIsBounded(t *testing.T) {
	view := "❯ " + strings.Repeat("界", 250)
	preview, err := tmux.ClearInput(t.Context(), func(context.Context) (string, error) { return view, nil }, func(context.Context, ...string) error { view = "❯ "; return nil })
	if err != nil || len([]rune(preview)) != 201 || !strings.HasSuffix(preview, "…") {
		t.Fatalf("preview=%q err=%v", preview, err)
	}
}
