package tmux_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

func TestCommandVerifiesInputBeforeEnter(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		wantKeys            []string
		busy                bool
	}{
		{"exact", "❯ ", "❯ /compact", []string{"Enter"}, false},
		{"concurrent input", "❯ ", "❯ /compact owner", []string{"Escape", "C-u"}, true},
		{"history search", "❯ ", "history search: compact", []string{"Escape", "C-u"}, true},
		{"space draft", "❯   ", "", nil, true},
		{"normal mode", "❯ \n────\n-- NORMAL --", "", nil, true},
		{"bracket normal mode", "❯ \n────\n[NORMAL]", "", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captures := 0
			var typed string
			var keys []string
			err := tmux.SendCommand(t.Context(), func(context.Context) (string, error) {
				captures++
				if captures == 1 {
					return tc.before, nil
				}
				return tc.after, nil
			},
				func(_ context.Context, text string) error { typed += text; return nil },
				func(_ context.Context, got ...string) error { keys = append(keys, got...); return nil }, "/compact", 0)
			if errors.Is(err, tmux.ErrCommandInput) != tc.busy || !reflect.DeepEqual(keys, tc.wantKeys) {
				t.Fatalf("err=%v keys=%v", err, keys)
			}
			if tc.wantKeys == nil && typed != "" {
				t.Fatalf("typed into refused prompt: %q", typed)
			}
			if !tc.busy && (captures != 2 || typed != "/compact") {
				t.Fatalf("captures=%d typed=%q", captures, typed)
			}
		})
	}
}

func TestClaudeCursorHintAndStatusPrompt(t *testing.T) {
	for _, hint := range []string{"Press up…", `Try "a task"`} {
		// Claude Code 2.1.353 hint style from the review's capture.
		screen := "────\n❯\u00a0\x1b[7m\x1b[39m" + hint[:1] + "\x1b[0;2m" + hint[1:] + "\x1b[0m\n────\n❯ status"
		if !tmux.EmptyCommandPrompt(screen) {
			t.Fatalf("cursor hint was input: %q", hint)
		}
		dirty := "────\n❯ draft\n────\n❯ status"
		if tmux.EmptyCommandPrompt(dirty) {
			t.Fatal("status prompt hid draft")
		}
	}
	if tmux.EmptyCommandPrompt("❯   \x1b[7mP\x1b[0;2mress up…\x1b[0m") {
		t.Fatal("hint hid a space-only draft")
	}
	if tmux.EmptyCommandPrompt("❯ \x1b[7mP\x1b[0m") {
		t.Fatal("inverse draft counted as hint")
	}
}
