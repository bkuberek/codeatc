package tmux_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// wrapCells is the terminal width of a rune: two cells for Han, one otherwise.
func wrapCells(r rune) int {
	if unicode.Is(unicode.Han, r) {
		return 2
	}
	return 1
}

// wrapRows word-wraps text the way Claude Code 2.1.353's composer was captured doing it: rows of at most width
// cells, broken after the last space that fits, with the spaces at the break dropped from both rows, and a word
// longer than a row broken where the row ends. It returns each row's start offset and its text.
func wrapRows(text string, width int) (starts []int, rows []string) {
	start := 0
	for {
		starts = append(starts, start)
		cells, end, lastSpace := 0, start, -1
		for end < len(text) {
			r, n := utf8.DecodeRuneInString(text[end:])
			if cells+wrapCells(r) > width {
				break
			}
			if r == ' ' {
				lastSpace = end
			}
			cells += wrapCells(r)
			end += n
		}
		if end == len(text) {
			rows = append(rows, text[start:])
			return starts, rows
		}
		cut, next := end, end
		if text[end] == ' ' {
			cut = end
		} else if lastSpace > start {
			cut, next = lastSpace, lastSpace
		}
		for next < len(text) && text[next] == ' ' {
			next++
		}
		rows = append(rows, strings.TrimRight(text[start:cut], " "))
		start = next
	}
}

// TestWrappedComposerHelper is a CLI whose input wraps like Claude Code's: a ❯ prompt between rules, rows that
// start with a two-space indent, an inverse cursor cell, Ctrl-U that removes the last wrapped row, and, with
// ATC_WRAP_MAX_ROWS, a frame that shows only the last rows under an "↑ N more" rule. ATC_WRAP_DROP names a
// character the CLI swallows, so the input never matches what was typed. Enter records the input. It runs only in
// the test's disposable tmux server.
func TestWrappedComposerHelper(_ *testing.T) {
	if os.Getenv("ATC_WRAP_HELPER") != "1" {
		return
	}
	raw := exec.Command("stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	if err := raw.Run(); err != nil {
		os.Exit(2)
	}
	width, _ := strconv.Atoi(os.Getenv("ATC_WRAP_WIDTH"))
	maxRows, _ := strconv.Atoi(os.Getenv("ATC_WRAP_MAX_ROWS"))
	drop := os.Getenv("ATC_WRAP_DROP")
	avail := width - 2
	var pending []byte
	text := ""
	rule := strings.Repeat("─", width)
	redraw := func() {
		_, rows := wrapRows(text, avail)
		// The cursor cell follows the text, on a row of its own when the last row is full.
		last := rows[len(rows)-1]
		cells := 0
		for _, r := range last {
			cells += wrapCells(r)
		}
		cursorRow := len(rows) - 1
		if cells+1 > avail {
			rows = append(rows, "")
			cursorRow++
		}
		var b strings.Builder
		b.WriteString("\x1b[2J\x1b[Hconversation\r\n")
		shown, hidden := rows, 0
		if maxRows > 0 && len(rows) > maxRows {
			hidden = len(rows) - maxRows
			shown = rows[hidden:]
			label := fmt.Sprintf("─── ↑ %d more ", hidden)
			b.WriteString(label + strings.Repeat("─", width-utf8.RuneCountInString(label)) + "\r\n")
		} else {
			b.WriteString(rule + "\r\n")
		}
		for i, row := range shown {
			prefix := "  "
			if hidden == 0 && i == 0 {
				prefix = "\x1b[39m❯\u00a0"
			}
			b.WriteString(prefix + row)
			if hidden+i == cursorRow {
				b.WriteString("\x1b[7m \x1b[0m")
			}
			b.WriteString("\r\n")
		}
		b.WriteString(rule + "\r\n  ? for shortcuts")
		fmt.Print(b.String())
	}
	redraw()
	// Like Ink, draw once for all the input read at once, not once per byte.
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			os.Exit(3)
		}
		for _, c := range buf[:n] {
			switch c {
			case 21: // Ctrl-U removes the last wrapped row.
				starts, _ := wrapRows(text, avail)
				last := starts[len(starts)-1]
				if last == len(text) && len(starts) > 1 {
					// Only the spaces of a break are left on the last row: remove the row before it.
					last = starts[len(starts)-2]
				}
				text = text[:last]
			case '\r':
				data, _ := json.Marshal(text)
				if os.WriteFile(os.Getenv("ATC_WRAP_OUTPUT"), data, 0o600) != nil {
					os.Exit(4)
				}
				text = ""
			default:
				pending = append(pending, c)
				if !utf8.FullRune(pending) {
					continue
				}
				if r := string(pending); r != drop {
					text += r
				}
				pending = nil
			}
		}
		redraw()
	}
}

type wrapPane struct {
	screen func(context.Context) (string, error)
	typing func(context.Context, string) error
	keys   func(context.Context, ...string) error
	output string
	sent   *[]string
}

func startWrapPane(ctx context.Context, t *testing.T, width, maxRows int, drop string) wrapPane {
	t.Helper()
	requireTmux(t)
	socket := tmuxtest.NewSocket(t)
	tmuxtest.Own(t, socket)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "submitted.json")
	out, err := exec.Command("tmux", "-S", socket, "-f", "/dev/null", "new-session", "-d", "-s", "alpha", "-x", strconv.Itoa(width), "-y", "80",
		"env", "ATC_WRAP_HELPER=1", "ATC_WRAP_WIDTH="+strconv.Itoa(width), "ATC_WRAP_MAX_ROWS="+strconv.Itoa(maxRows), "ATC_WRAP_DROP="+drop,
		"ATC_WRAP_OUTPUT="+output, binary, "-test.run=^TestWrappedComposerHelper$").CombinedOutput()
	if err != nil {
		t.Fatalf("tmux: %v %s", err, out)
	}
	observer, err := tmux.NewObserver(socket, tmux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var sent []string
	p := wrapPane{
		screen: func(ctx context.Context) (string, error) { return observer.Screen(ctx, "alpha:0.0") },
		typing: func(ctx context.Context, text string) error { return observer.Type(ctx, "alpha:0.0", text) },
		keys: func(ctx context.Context, keys ...string) error {
			sent = append(sent, keys...)
			return observer.Keys(ctx, "alpha:0.0", keys...)
		},
		output: output,
		sent:   &sent,
	}
	for {
		view, err := p.screen(ctx)
		if err == nil && tmux.EmptyCommandPrompt(view) {
			return p
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the wrapped composer never showed an empty prompt: %q", view)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// wrapInstructions is instructions of n runes with quotes, a tilde, commas, parentheses, a period and unicode.
func wrapInstructions(n int) string {
	unit := []rune(`Keep the "X21" state (fix/own-lane), ~/notes, café 界 plans; drop old logs. `)
	var b []rune
	for len(b) < n {
		b = append(b, unit...)
	}
	return strings.TrimSpace(string(b[:n]))
}

func TestSendCommandConfirmsAWrappedComposer(t *testing.T) {
	for _, width := range []int{40, 200} {
		for _, n := range []int{50, 250, 1000} {
			t.Run(fmt.Sprintf("width%d/%d", width, n), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				p := startWrapPane(ctx, t, width, 0, "")
				text := "/compact " + wrapInstructions(n)
				if err := tmux.SendCommand(ctx, p.screen, p.typing, p.keys, text, 50*time.Millisecond); err != nil {
					view, _ := p.screen(ctx)
					t.Fatalf("%v\n%s", err, view)
				}
				if strings.Join(*p.sent, ",") != "Enter" {
					t.Fatalf("keys %v, want one Enter", *p.sent)
				}
				data, err := os.ReadFile(p.output)
				var got string
				if err != nil || json.Unmarshal(data, &got) != nil || got != text {
					t.Fatalf("submitted %q (%v), want %q", got, err, text)
				}
			})
		}
	}
}

// A command that does not arrive whole, or that the frame cannot show whole, gets no Enter, and every wrapped row
// of it is removed, so no part of it stays in the input.
func TestSendCommandClearsAWrappedCommandItCannotConfirm(t *testing.T) {
	for _, tc := range []struct {
		name           string
		width, maxRows int
		drop           string
		n              int
	}{
		{"swallowed tilde, wide", 200, 0, "~", 250},
		{"swallowed tilde, narrow", 40, 0, "~", 1000},
		{"scrolled frame", 40, 6, "", 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			p := startWrapPane(ctx, t, tc.width, tc.maxRows, tc.drop)
			err := tmux.SendCommand(ctx, p.screen, p.typing, p.keys, "/compact "+wrapInstructions(tc.n), 50*time.Millisecond)
			if !errors.Is(err, tmux.ErrCommandInput) || errors.Is(err, tmux.ErrCommandSubmit) {
				t.Fatalf("err=%v", err)
			}
			if strings.Contains(err.Error(), "manually") {
				v, _ := p.screen(ctx)
				t.Fatalf("the input was left for manual clearing: %v\n%q", err, v)
			}
			for _, key := range *p.sent {
				if key != "C-u" {
					t.Fatalf("keys %v, want Ctrl-U alone", *p.sent)
				}
			}
			if len(*p.sent) < 2 {
				t.Fatalf("keys %v: a wrapped command needs a Ctrl-U per row", *p.sent)
			}
			view, err := p.screen(ctx)
			if err != nil || !tmux.EmptyCommandPrompt(view) {
				t.Fatalf("the input is not empty (%v):\n%s", err, view)
			}
			if _, err := os.Stat(p.output); !os.IsNotExist(err) {
				t.Fatal("an unconfirmed command was submitted")
			}
		})
	}
}

// realWrappedCommand is the command typed into the captured claude-2.1.353-real-wrapped-* screens.
const realWrappedCommand = `/compact Keep the "X21" task state, the branch name (fix/own-lane-compact), the test plan, and ~/notes paths; ` +
	`drop tool output, logs, and old diffs. Summarize decisions (why, not how), open questions, and the next step "run the suite" for review. End.`

// replayCommand runs SendCommand against captured screens: next picks each capture from the keys sent so far.
func replayCommand(t *testing.T, text string, next func(captures int, keys []string) string) ([]string, error) {
	t.Helper()
	captures := 0
	var sent []string
	err := tmux.SendCommand(t.Context(), func(context.Context) (string, error) {
		captures++
		return next(captures, sent), nil
	}, func(context.Context, string) error { return nil }, func(_ context.Context, keys ...string) error {
		if len(keys) != 1 {
			t.Fatalf("bundled keys: %v", keys)
		}
		sent = append(sent, keys...)
		return nil
	}, text, 0)
	return sent, err
}

func TestRealWrappedClaudeComposer(t *testing.T) {
	idle := commandPromptFixture(t, "claude-2.1.353-default-idle-empty.ansi")
	wrapped := commandPromptFixture(t, "claude-2.1.353-real-wrapped-command.ansi")
	afterCtrlU := commandPromptFixture(t, "claude-2.1.353-real-wrapped-after-ctrl-u.ansi")
	scrolled := commandPromptFixture(t, "claude-2.1.353-real-scrolled-command.ansi")
	for _, view := range []string{wrapped, afterCtrlU, scrolled} {
		if tmux.EmptyCommandPrompt(view) {
			t.Fatal("a typed command reads as an empty prompt")
		}
	}

	t.Run("the wrapped rows confirm the command", func(t *testing.T) {
		sent, err := replayCommand(t, realWrappedCommand, func(captures int, keys []string) string {
			if captures == 1 || len(keys) > 0 {
				return idle
			}
			return wrapped
		})
		if err != nil || strings.Join(sent, ",") != "Enter" {
			t.Fatalf("keys %v err %v", sent, err)
		}
	})

	t.Run("an unconfirmed command loses every row", func(t *testing.T) {
		// Ctrl-U took only the last row: one key left the first ~190 characters in the input.
		other := strings.Replace(realWrappedCommand, "old diffs", "new diffs", 1)
		sent, err := replayCommand(t, other, func(captures int, keys []string) string {
			switch {
			case captures == 1 || len(keys) >= 2:
				return idle
			case len(keys) == 1:
				return afterCtrlU
			}
			return wrapped
		})
		if !errors.Is(err, tmux.ErrCommandInput) || strings.Contains(err.Error(), "manually") || strings.Join(sent, ",") != "C-u,C-u" {
			t.Fatalf("keys %v err %v", sent, err)
		}
	})

	t.Run("a scrolled composer fails closed and is cleared", func(t *testing.T) {
		text := "/compact " + strings.TrimSpace(strings.Repeat(`Keep the "X21" task state (fix/own-lane-compact), the test plan, and ~/notes paths; drop logs, café notes, and old diffs. `, 8))
		sent, err := replayCommand(t, text, func(captures int, keys []string) string {
			if captures == 1 || len(keys) > 0 {
				return idle
			}
			return scrolled
		})
		if !errors.Is(err, tmux.ErrCommandInput) || strings.Contains(err.Error(), "manually") || strings.Join(sent, ",") != "C-u" {
			t.Fatalf("keys %v err %v", sent, err)
		}
	})
}

// Codex 0.172.0 draws its input placeholder dim, which is no input, and while a slash command is typed it lists the
// matching commands above the composer and drops the `← for agents` footer; Enter then runs the highlighted one.
func TestRealCodexPlaceholderAndSlashPopup(t *testing.T) {
	idle := commandPromptFixture(t, "codex-0.172.0-real-idle-placeholder.ansi")
	slash := commandPromptFixture(t, "codex-0.172.0-real-slash-popup.ansi")
	compact := commandPromptFixture(t, "codex-0.172.0-real-compact-popup-under-output.ansi")
	if !tmux.EmptyCommandPrompt(idle) {
		t.Fatal("the dim placeholder reads as input")
	}
	if tmux.EmptyCommandPrompt(slash) || !tmux.InputHasText(slash) {
		t.Fatal("the typed slash is not read as input")
	}
	if cleared, err := tmux.ClearInput(t.Context(), func(context.Context) (string, error) { return idle, nil },
		func(context.Context, ...string) error { t.Fatal("keys for an empty input"); return nil }); err != nil || cleared != "" {
		t.Fatalf("clear of the placeholder: %q %v", cleared, err)
	}

	t.Run("another highlighted command gets no Enter", func(t *testing.T) {
		other := strings.Replace(compact, "› /compact  ", "› /compress ", 1)
		sent, err := replayCommand(t, "/compact", func(captures int, keys []string) string {
			if captures == 1 || len(keys) > 0 {
				return idle
			}
			return other
		})
		if !errors.Is(err, tmux.ErrCommandInput) || strings.Join(sent, ",") != "C-u" {
			t.Fatalf("keys %v err %v", sent, err)
		}
	})
}

// Codex 0.172.0 draws its slash popup right under the last line of conversation output, with no blank row between
// them, and one blank row over the composer: the popup is read up from that blank row, and Enter is sent only when its
// one highlighted row names the command typed.
func TestRealCodexPopupUnderOutput(t *testing.T) {
	idle := commandPromptFixture(t, "codex-0.172.0-real-idle-placeholder.ansi")
	compact := commandPromptFixture(t, "codex-0.172.0-real-compact-popup-under-output.ansi")
	slash := commandPromptFixture(t, "codex-0.172.0-real-slash-popup-under-output.ansi")
	if !strings.Contains(compact, "Worked for 20m 48s • 1:19 PM\n\x1b[0;1;7m› /compact") ||
		!strings.Contains(slash, "example note.\x1b[0m\n\x1b[1;7m› /model") {
		t.Fatal("the fixtures no longer draw the popup right under the output")
	}
	replay := func(t *testing.T, view string) []string {
		t.Helper()
		sent, err := replayCommand(t, "/compact", func(captures int, keys []string) string {
			if captures == 1 || len(keys) > 0 {
				return idle
			}
			return view
		})
		if (err == nil) != slices.Contains(sent, "Enter") || (err != nil && !errors.Is(err, tmux.ErrCommandInput)) {
			t.Fatalf("keys %v err %v", sent, err)
		}
		return sent
	}

	t.Run("the highlighted /compact gets exactly one Enter", func(t *testing.T) {
		if sent := replay(t, compact); strings.Join(sent, ",") != "Enter" {
			t.Fatalf("keys %v", sent)
		}
	})
	t.Run("the popup after a slash highlights /model: no Enter", func(t *testing.T) {
		if sent := replay(t, slash); strings.Join(sent, ",") != "C-u" {
			t.Fatalf("keys %v", sent)
		}
	})
	t.Run("/compact typed while /model is highlighted: no Enter", func(t *testing.T) {
		typed := strings.Replace(slash, "\x1b[1m›\x1b[0m /\n", "\x1b[1m›\x1b[0m /compact\n", 1)
		if typed == slash {
			t.Fatal("the composer row changed")
		}
		if sent := replay(t, typed); strings.Join(sent, ",") != "C-u" {
			t.Fatalf("keys %v", sent)
		}
	})
}

// A screen that could show more than one typed text is never taken for the command: a line break inside the input,
// and a command whose own spaces at a wrapped row's break differ from the one space the wrap drops, get no Enter.
func TestAmbiguousRowBreaksAreNeverConfirmed(t *testing.T) {
	idle := commandPromptFixture(t, "claude-2.1.353-default-idle-empty.ansi")
	wrapped := commandPromptFixture(t, "claude-2.1.353-real-wrapped-command.ansi")
	for _, tc := range []struct{ name, view, text string }{
		{"a line break inside the input", "────\n❯ /compact open\n\nquestions\n────\n? for shortcuts", "/compact openquestions"},
		{"an indented line break", "────\n❯ /compact open\n\n  questions\n────\n? for shortcuts", "/compact open questions"},
		{"the space at the break removed", wrapped, strings.Replace(realWrappedCommand, "open questions", "openquestions", 1)},
		{"an extra space at the break", wrapped, strings.Replace(realWrappedCommand, "open questions", "open  questions", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent, err := replayCommand(t, tc.text, func(captures int, keys []string) string {
				if captures == 1 || len(keys) > 0 {
					return idle
				}
				return tc.view
			})
			if !errors.Is(err, tmux.ErrCommandInput) || slices.Contains(sent, "Enter") {
				t.Fatalf("keys %v err %v", sent, err)
			}
		})
	}
}

// Enter in Codex runs what its popup highlights, so only the complete popup layout confirms a command: a frame
// without the highlight, without the metadata line that ends the input, or caught mid-redraw stays unconfirmed.
func TestIncompleteCodexPopupIsNeverConfirmed(t *testing.T) {
	idle := commandPromptFixture(t, "codex-0.172.0-real-idle-placeholder.ansi")
	compact := commandPromptFixture(t, "codex-0.172.0-real-compact-popup-under-output.ansi")
	lines := strings.Split(compact, "\n")
	for _, tc := range []struct{ name, view string }{
		{"no highlight", strings.ReplaceAll(strings.ReplaceAll(compact, "\x1b[0;1;7m", "\x1b[0;1m"), "\x1b[0;7m", "\x1b[0m")},
		{"no metadata line", strings.Join(slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return strings.Contains(l, "GPT-6.1-Sol") }), "\n")},
		{"a redraw caught halfway", "› /compress  another command\n\n› /compact"},
		{"a color whose code ends in 7", strings.Replace(compact, "\x1b[0;1;7m", "\x1b[0;1;38;5;237m", 1)},
		{"inverse turned off", strings.Replace(compact, "\x1b[0;1;7m", "\x1b[0;1;7;27m", 1)},
		{"a second highlighted row above the popup", strings.Replace(compact, "\x1b[2m  Worked for 20m 48s • 1:19 PM", "\x1b[0;1;7m› /compress  compress the thread\x1b[0m", 1)},
		{"output above the blank row and no popup", strings.Join(slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return strings.Contains(l, "summarize conversation") }), "\n")},
		{"no blank row over the composer", strings.Replace(compact, "\x1b[1m\n\x1b[0m\n\x1b[1m›", "\x1b[1m\n\x1b[1m›", 1)},
		{"two blank rows over the composer", strings.Replace(compact, "\x1b[1m\n\x1b[0m\n\x1b[1m›", "\x1b[1m\n\x1b[0m\n\n\x1b[1m›", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent, err := replayCommand(t, "/compact", func(captures int, keys []string) string {
				if captures == 1 || len(keys) > 0 {
					return idle
				}
				return tc.view
			})
			if !errors.Is(err, tmux.ErrCommandInput) || slices.Contains(sent, "Enter") {
				t.Fatalf("keys %v err %v", sent, err)
			}
		})
	}
}

// A composer scrolled past its frame cannot be read whole, but it holds text: a message must not be typed after it.
func TestScrolledComposerHoldsText(t *testing.T) {
	scrolled := commandPromptFixture(t, "claude-2.1.353-real-scrolled-command.ansi")
	if tmux.EmptyCommandPrompt(scrolled) || !tmux.InputHasText(scrolled) {
		t.Fatal("a scrolled composer reads as empty or unknown")
	}
	if tmux.InputHasText(commandPromptFixture(t, "claude-2.1.353-default-idle-empty.ansi")) {
		t.Fatal("an empty composer holds text")
	}
	// The owner moved the cursor up in a draft taller than the frame: rows are hidden below, and maybe above too.
	plain := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	lines := strings.Split(scrolled, "\n")
	upper, lower := -1, -1
	for i, line := range lines {
		text := plain.ReplaceAllString(line, "")
		if strings.HasPrefix(text, "─") {
			if upper < 0 {
				upper = i
			}
			lower = i
		}
	}
	if upper < 0 || lower <= upper+1 || !strings.Contains(lines[upper], "↑ 1 more") {
		t.Fatal("the fixture's frame changed")
	}
	down := slices.Clone(lines)
	down[lower] = strings.Replace(down[lower], "──────────", "─── ↓ 2 more ───", 1)
	top := slices.Clone(down)
	top[upper] = strings.Repeat("─", 60)
	top[upper+1] = "❯\u00a0/compact Keep the \"X21\" task state"
	for name, view := range map[string]string{"↑ and ↓": strings.Join(down, "\n"), "↓ only": strings.Join(top, "\n")} {
		if tmux.EmptyCommandPrompt(view) || !tmux.InputHasText(view) {
			t.Fatalf("%s: a draft scrolled down reads as empty or unknown:\n%s", name, view)
		}
	}
}
