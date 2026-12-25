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
		{"captured Claude draft", []string{draft, draft, idle}, []string{"End", "C-u"}, false},
		{"captured Codex with draft", []string{strings.Replace(codex, "›", "› old draft", 1), strings.Replace(codex, "›", "› old draft", 1), codex}, []string{"End", "C-u"}, false},
		{"already empty", []string{idle}, nil, false},
		{"spaces", []string{"❯   ", "❯   ", idle}, []string{"End", "C-u"}, false},
		{"search", []string{commandPromptFixture(t, "claude-2.1.353-vim-normal-history-search.ansi"), idle}, nil, true},
		{"inline search", []string{commandPromptFixture(t, "claude-2.1.353-real-g-nd-hist.after.txt"), idle}, []string{"Escape"}, false},
		{"busy", []string{commandPromptFixture(t, "claude-2.1.353-default-busy-empty.ansi")}, nil, true},
		{"unknown", []string{"unknown dialog"}, nil, true},
		{"ignored clear", []string{draft, draft, draft}, []string{"End", "C-u"}, true},
		{"started working", []string{draft, draft, commandPromptFixture(t, "claude-2.1.353-default-busy-empty.ansi")}, []string{"End", "C-u"}, true},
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
	preview, err := tmux.ClearInput(t.Context(), func(context.Context) (string, error) { return view, nil }, func(_ context.Context, keys ...string) error {
		if keys[0] == "C-u" {
			view = "❯ "
		}
		return nil
	})
	if err != nil || len([]rune(preview)) != 201 || !strings.HasSuffix(preview, "…") {
		t.Fatalf("preview=%q err=%v", preview, err)
	}
}

func TestClearReviewDraftsAndPartialFailure(t *testing.T) {
	fixture := func(name string) string { return commandPromptFixture(t, "review-"+name+".ansi") }
	claude, codex := fixture("claude-mid-cursor"), fixture("codex-mid-cursor")
	multi := fixture("claude-multiline")
	first := "────\n❯ first draft line\n\n────\n? for shortcuts\n"
	joined := "────\n❯ first draft line\n────\n? for shortcuts\n"
	idle := "────\n❯ \n────\n? for shortcuts\n"
	for _, tc := range []struct {
		name    string
		views   []string
		removed string
		keys    []string
		refused bool
	}{
		{"Claude cursor tail", []string{claude, claude, idle}, "hello draft worldkeep this tail", []string{"End", "C-u"}, false},
		{"Codex cursor tail", []string{codex, codex, "› "}, "keep codex tail", []string{"End", "C-u"}, false},
		{"Claude multiline", []string{multi, multi, first, joined, idle}, "first draft linesecond draft line", []string{"End", "C-u", "C-u", "C-u"}, false},
		{"Codex multiline", []string{fixture("codex-multiline"), fixture("codex-multiline"), "› first codex line\n", "› first codex line", "› "}, "first codex linesecond codex line", []string{"End", "C-u", "C-u", "C-u"}, false},
		{"partial stalled clear", []string{multi, multi, first, first}, "second draft line", []string{"End", "C-u", "C-u"}, true},
		{"Claude busy draft", []string{fixture("claude-busy-draft")}, "", nil, true},
		{"Codex busy draft", []string{fixture("codex-busy-draft")}, "", nil, true},
		{"search hides idle evidence", []string{fixture("claude-busy-search")}, "", nil, true},
		{"busy after cursor movement", []string{claude, fixture("claude-busy-draft")}, "", []string{"End"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			var sent []string
			captured := true
			removed, err := tmux.ClearInput(t.Context(), func(context.Context) (string, error) {
				if reads >= len(tc.views) {
					t.Fatal("unexpected capture")
				}
				view := tc.views[reads]
				reads++
				captured = true
				return view, nil
			}, func(_ context.Context, keys ...string) error {
				if !captured || len(keys) != 1 || keys[0] == "Enter" {
					t.Fatalf("unsafe keys %v", keys)
				}
				captured = false
				sent = append(sent, keys...)
				return nil
			})
			if removed != tc.removed || errors.Is(err, tmux.ErrCommandInput) != tc.refused || !reflect.DeepEqual(sent, tc.keys) {
				t.Fatalf("removed=%q keys=%v err=%v", removed, sent, err)
			}
		})
	}
}

func TestClearIsBoundedAndReturnsTheVerifiedPartialText(t *testing.T) {
	view := "❯ abcdef"
	calls := 0
	removed, err := tmux.ClearInput(t.Context(), func(context.Context) (string, error) { return view, nil }, func(_ context.Context, keys ...string) error {
		calls++
		if keys[0] == "C-u" {
			view = view[:len(view)-1]
		}
		return nil
	})
	if !errors.Is(err, tmux.ErrCommandInput) || removed != "def" || calls != 4 {
		t.Fatalf("removed=%q calls=%d err=%v", removed, calls, err)
	}
}

func TestBusyHintsAreNotConversationOrCompletedStatus(t *testing.T) {
	for _, view := range []string{
		"The hint says tab to queue message.\n› ",
		"✻ Worked for 2m\n────\n❯ \n────\n? for shortcuts",
	} {
		if !tmux.EmptyCommandPrompt(view) {
			t.Fatalf("refused idle view: %q", view)
		}
	}
}
