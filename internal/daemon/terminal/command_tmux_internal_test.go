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
