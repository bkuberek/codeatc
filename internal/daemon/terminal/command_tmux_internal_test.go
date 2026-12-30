package terminal

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// A pane that shows no recognizable prompt gets no keystroke of a command, and atcd says so: the refusal is one
// from before the first keystroke (command_not_typed), which the console may try again (X72). The pane runs cat,
// which would echo anything typed into it.
func TestACommandRefusedBeforeTypingLeavesARealPaneUntouched(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	socket := tmuxtest.NewSocket(t)
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "-x", "100", "-y", "30",
		"-s", "lab-alpha", "sh", "-c", `printf 'working\n'; trap "" TERM; exec cat`).CombinedOutput(); err != nil {
		t.Fatalf("start tmux: %v %s", err, out)
	}
	o, err := tmux.NewObserver(socket, tmux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	const target = "lab-alpha"
	term := paneTerm{screen: func(ctx context.Context) (string, error) { return o.Screen(ctx, target) }}
	term.typing = func(ctx context.Context, text string) error { return o.Type(ctx, target, text) }
	term.keys = func(ctx context.Context, keys ...string) error { return o.Keys(ctx, target, keys...) }
	deadline := time.Now().Add(5 * time.Second)
	var before string
	for {
		before, err = o.Screen(t.Context(), target)
		if err == nil && strings.Contains(before, "working") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane never showed its output: %q %v", before, err)
		}
		if !(&Handler{}).sleep(t.Context(), 20*time.Millisecond) {
			t.Fatal(t.Context().Err())
		}
	}
	input := protocol.NewInput("command", "/compact", "Enter")
	input.Command = true
	h := &Handler{ctx: t.Context(), cfg: Config{Timing: Timing{EnterDelay: time.Millisecond}}}
	err = h.typeInto(t.Context(), term, input)
	if !errors.As(err, new(commandNotTyped)) || !errors.Is(err, tmux.ErrCommandInput) || !strings.Contains(err.Error(), "the prompt is not recognized") {
		t.Fatalf("refusal = %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	// Mark the end of the test's input: once the marker shows, anything typed before it would show too.
	if err := o.Type(t.Context(), target, "marker"); err != nil {
		t.Fatal(err)
	}
	for {
		after, err := o.Screen(t.Context(), target)
		if err == nil && strings.Contains(after, "marker") {
			if strings.Contains(after, "/compact") || strings.Contains(after, "/c") {
				t.Fatalf("the refused command reached the pane: %q", after)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the marker never showed: %q %v", after, err)
		}
		if !(&Handler{}).sleep(t.Context(), 20*time.Millisecond) {
			t.Fatal(t.Context().Err())
		}
	}
}

// fakeComposer starts a real tmux pane that draws a Claude Code composer holding input, above an idle footer, and
// waits for a line. On Enter it draws a running compaction with an empty composer, and then echoes anything typed.
func fakeComposer(t *testing.T, input string) (*tmux.Observer, string) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	socket := tmuxtest.NewSocket(t)
	script := `printf '────\r\n❯ %s\r\n────\r\n  ? for shortcuts\r\n' "$ATC_TEST_INPUT"; IFS= read -r line; ` +
		`printf '\033[2J\033[H✻ Compacting conversation…\r\n\r\n────\r\n❯ \r\n────\r\n  esc to interrupt\r\n'; trap "" TERM; exec cat`
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-S", socket, "new-session", "-d", "-x", "100", "-y", "30",
		"-s", "lab-alpha", "env", "LC_ALL=C.UTF-8", "ATC_TEST_INPUT="+input, "sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("start tmux: %v %s", err, out)
	}
	o, err := tmux.NewObserver(socket, tmux.Options{})
	if err != nil {
		t.Fatal(err)
	}
	waitScreen(t, o, "lab-alpha", "for shortcuts")
	return o, "lab-alpha"
}

// waitScreen waits until the pane's screen holds want, and returns it.
func waitScreen(t *testing.T, o *tmux.Observer, target, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		screen, err := o.Screen(t.Context(), target)
		if err == nil && strings.Contains(screen, want) {
			return screen
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane never showed %q: %q %v", want, screen, err)
		}
		if !(&Handler{}).sleep(t.Context(), 20*time.Millisecond) {
			t.Fatal(t.Context().Err())
		}
	}
}

// The guarded Enter of the console's settling (X72) against a real tmux pane: atcd presses Enter only when the pane
// is in the generation asked for and shows exactly the command, unsent, above an idle footer, and then confirms the
// submission. Other text in the input, or another generation, gets no key at all: the pane, waiting for a line,
// would draw the compaction on any Enter.
func TestTheGuardedEnterOnARealPane(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		generation  int
		want        error
	}{
		{"exactly the command", "/compact", 1, nil},
		{"the owner's text after it", "/compact and the owner's words", 1, tmux.ErrCommandNoEnter},
		{"another generation", "/compact", 2, tmux.ErrCommandNoEnter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, target := fakeComposer(t, tc.input)
			term := paneTerm{lane: "lane-alpha", generation: 1,
				screen: func(ctx context.Context) (string, error) { return o.Screen(ctx, target) },
				keys:   func(ctx context.Context, keys ...string) error { return o.Keys(ctx, target, keys...) },
			}
			h := &Handler{ctx: t.Context()}
			err := h.enterCommand(t.Context(), term, protocol.NewCommandEnter("enter", tc.generation, "/compact"))
			if (tc.want == nil) != (err == nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("guarded Enter = %v, want %v", err, tc.want)
			}
			if tc.want == nil {
				waitScreen(t, o, target, "Compacting")
				return
			}
			// Mark the end of the test's input: once it shows, an Enter sent before it would have drawn the compaction.
			if err := o.Type(t.Context(), target, "marker"); err != nil {
				t.Fatal(err)
			}
			if screen := waitScreen(t, o, target, "marker"); strings.Contains(screen, "Compacting") {
				t.Fatalf("the refused Enter reached the pane: %q", screen)
			}
		})
	}
}
