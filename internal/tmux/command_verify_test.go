package tmux_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/tmux"
)

func TestCommandVerifiesInputBeforeEnter(t *testing.T) {
	fixture := func(name string) string { return commandPromptFixture(t, "claude-2.1.353-"+name+".ansi") }
	idle, typed := fixture("default-idle-empty"), fixture("default-typed-command")
	normal, overlay, busy := fixture("vim-normal-empty"), fixture("vim-normal-history-search"), fixture("default-busy-empty")
	for _, tc := range []struct {
		name      string
		views     []string
		wantKeys  []string
		refused   bool
		wantError string
	}{
		{"captured default", []string{idle, typed, typed, idle}, []string{"Enter"}, false, ""},
		{"captured cursor", []string{fixture("default-idle-cursor"), fixture("default-typed-cursor"), fixture("default-typed-cursor"), idle}, []string{"Enter"}, false, ""},
		{"captured insert", []string{fixture("vim-insert-empty"), typed, typed, idle}, []string{"Enter"}, false, ""},
		{"cursor inside input", []string{idle, "❯ /com\x1b[7m \x1b[0mpact test", "❯ /com\x1b[7m \x1b[0mpact test", idle}, []string{"Enter"}, false, ""},
		{"concurrent input", []string{idle, "❯ /compact test owner", "❯ /compact test owner", idle}, []string{"C-u"}, true, ""},
		{"captured normal search", []string{normal, overlay, normal}, []string{"Escape"}, true, ""},
		{"overlay then draft", []string{normal, overlay, typed}, []string{"Escape"}, true, "remains nonempty"},
		{"quoted overlay above prompt", []string{idle, "Search prompts\n⌕ old\nesc to cancel\n❯ /compact test owner", "Search prompts\n⌕ old\nesc to cancel\n❯ /compact test owner", idle}, []string{"C-u"}, true, ""},
		{"delayed overlay redraw", []string{normal, overlay, "redrawing", overlay, normal}, []string{"Escape"}, true, ""},
		{"overlay stays open", []string{normal, overlay, overlay}, []string{"Escape"}, true, "clear it manually"},
		{"cleanup ignored", []string{idle, "❯ unexpected", "❯ unexpected"}, []string{"C-u"}, true, "remains nonempty"},
		{"working before typing", []string{busy}, nil, true, ""},
		{"working after typing", []string{idle, busy}, nil, true, "started working"},
		{"working after escape", []string{normal, overlay, busy}, []string{"Escape"}, true, "started working"},
		{"unknown after typing", []string{idle, "unrecognized dialog"}, nil, true, "clear it manually"},
		{"space draft", []string{"❯   "}, nil, true, ""},
		{"synthetic normal indicator", []string{"❯ \n────\n-- NORMAL --"}, nil, true, ""},
	} {
		// These screens stay as they are: cleanup or verification looks again until its bound.
		repeatLast := map[string]bool{"overlay stays open": true, "cleanup ignored": true, "unknown after typing": true}
		t.Run(tc.name, func(t *testing.T) {
			captures := 0
			var sent []string
			var written string
			captureSinceKey := true
			err := tmux.SendCommand(t.Context(), func(context.Context) (string, error) {
				if captures >= len(tc.views) {
					if repeatLast[tc.name] {
						captures++
						captureSinceKey = true
						return tc.views[len(tc.views)-1], nil
					}
					t.Fatal("unexpected capture")
				}
				view := tc.views[captures]
				captures++
				captureSinceKey = true
				return view, nil
			}, func(_ context.Context, text string) error { written += text; return nil }, func(_ context.Context, keys ...string) error {
				if len(keys) != 1 {
					t.Fatalf("bundled keys: %v", keys)
				}
				if !captureSinceKey {
					t.Fatal("no capture between keys")
				}
				captureSinceKey = false
				sent = append(sent, keys...)
				return nil
			}, "/compact test", 0)
			if errors.Is(err, tmux.ErrCommandInput) != tc.refused || !reflect.DeepEqual(sent, tc.wantKeys) {
				t.Fatalf("err=%v keys=%v", err, sent)
			}
			if tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("missing failure detail: %v", err)
			}
			if captures != len(tc.views) && !repeatLast[tc.name] {
				t.Fatalf("captures=%d want=%d", captures, len(tc.views))
			}
			if captures == 1 && written != "" {
				t.Fatal("typed into refused prompt")
			}
			if !tc.refused && written != "/compact test" {
				t.Fatalf("typed %q", written)
			}
		})
	}
}

func TestCommandCaptureFailureSendsNoCleanupKeys(t *testing.T) {
	captures := 0
	failure := errors.New("capture failed")
	err := tmux.SendCommand(t.Context(), func(context.Context) (string, error) {
		captures++
		if captures == 1 {
			return "❯ ", nil
		}
		return "", failure
	}, func(context.Context, string) error { return nil }, func(context.Context, ...string) error { t.Fatal("keys after unreadable screen"); return nil }, "/compact", 0)
	if !errors.Is(err, failure) || !errors.Is(err, tmux.ErrCommandInput) {
		t.Fatalf("err=%v", err)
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

func TestCapturedInlineHistorySearchIsNeverCommandInput(t *testing.T) {
	idle := commandPromptFixture(t, "claude-2.1.353-real-b-dialog.before.txt")
	draft := commandPromptFixture(t, "claude-2.1.353-real-k-draft.before.txt")
	if !tmux.EmptyCommandPrompt(idle) || tmux.EmptyCommandPrompt(draft) {
		t.Fatal("real post-dialog prompt recognition failed")
	}
	for _, name := range []string{"claude-2.1.353-real-d-normal-dialog.after.txt", "claude-2.1.353-real-g-nd-hist.after.txt"} {
		search := commandPromptFixture(t, name)
		for _, match := range []string{"", "/compact test", "/clear"} {
			t.Run(name+"/"+match, func(t *testing.T) {
				// Real footer, synthetic loaded-history contents (including exact equality).
				loaded := strings.Replace(search, "❯\u00a0", "❯\u00a0"+match, 1)
				if tmux.EmptyCommandPrompt(loaded) {
					t.Fatal("active search accepted as an empty prompt")
				}
				captures := 0
				var sent []string
				err := tmux.SendCommand(t.Context(), func(context.Context) (string, error) {
					captures++
					switch captures {
					case 1:
						return idle, nil
					case 2:
						return loaded, nil
					default:
						return idle, nil
					}
				}, func(context.Context, string) error { return nil }, func(_ context.Context, keys ...string) error {
					if len(keys) != 1 {
						t.Fatalf("bundled keys: %v", keys)
					}
					sent = append(sent, keys...)
					return nil
				}, "/compact test", 0)
				if !errors.Is(err, tmux.ErrCommandInput) || !reflect.DeepEqual(sent, []string{"Escape"}) || captures != 3 {
					t.Fatalf("err=%v keys=%v captures=%d", err, sent, captures)
				}
			})
		}
	}
}

func TestInterruptAndInlineSearchHintsAreReadOnlyBelowTheLowerRule(t *testing.T) {
	idle := commandPromptFixture(t, "claude-2.1.353-real-b-dialog.before.txt")
	for _, quote := range []string{"esc to interrupt", "search prompts: /compact", "no matching prompt: /compact"} {
		if !tmux.EmptyCommandPrompt(quote + "\n" + idle) {
			t.Fatalf("conversation hint treated as footer: %q", quote)
		}
	}
	for _, footer := range []string{"esc to interrupt", "search prompts:", "no matching prompt:"} {
		if tmux.EmptyCommandPrompt(idle + footer + "\n") {
			t.Fatalf("footer hint ignored: %q", footer)
		}
	}
}

func TestCommandSubmissionRequiresScreenEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, after string
		wantError   bool
		enters      int
	}{
		{"empty", "❯ ", false, 1},
		{"running", "────\n❯ \n────\nesc to interrupt", false, 1},
		{"unchanged", "❯ /compact test", true, 1},
		{"changed", "❯ owner draft", true, 1},
		{"unknown", "redrawing", true, 1},
		{"search", "Search prompts\n⌕ /compact test\nesc to cancel", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captures, enters := 0, 0
			err := tmux.SendCommand(t.Context(), func(context.Context) (string, error) {
				captures++
				switch captures {
				case 1:
					return "❯ ", nil
				case 2, 3:
					return "❯ /compact test", nil
				default:
					return tc.after, nil
				}
			}, func(context.Context, string) error { return nil }, func(_ context.Context, keys ...string) error {
				if len(keys) != 1 || keys[0] != "Enter" {
					t.Fatalf("unexpected keys: %v", keys)
				}
				enters++
				return nil
			}, "/compact test", 0)
			if errors.Is(err, tmux.ErrCommandSubmit) != tc.wantError || enters != tc.enters {
				t.Fatalf("err=%v enters=%d", err, enters)
			}
		})
	}
}

func TestCommandSubmissionTransitionsNeverSendMoreKeys(t *testing.T) {
	for _, first := range []string{"redrawing", "Search prompts\n⌕ /compact test\nesc to cancel"} {
		t.Run(first, func(t *testing.T) {
			captures, enters, postCaptures := 0, 0, 0
			err := tmux.SendCommand(t.Context(), func(context.Context) (string, error) {
				captures++
				if captures == 1 {
					return "❯ ", nil
				}
				if enters == 0 {
					return "❯ /compact test", nil
				}
				postCaptures++
				if postCaptures == 1 {
					return first, nil
				}
				return "❯ /compact test", nil
			}, func(context.Context, string) error { return nil }, func(_ context.Context, keys ...string) error {
				if len(keys) != 1 || keys[0] != "Enter" || enters != 0 {
					t.Fatalf("extra keys after submission: %v", keys)
				}
				enters++
				return nil
			}, "/compact test", 0)
			if !errors.Is(err, tmux.ErrCommandSubmit) || enters != 1 || postCaptures < 2 {
				t.Fatalf("err=%v enters=%d captures=%d", err, enters, postCaptures)
			}
		})
	}
}
