package terminal

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

func TestCommandFrameUsesTheGuardedLiteralSender(t *testing.T) {
	for _, prompt := range []string{"❯", "›", "❯ unsent", "unknown"} {
		t.Run(prompt, func(t *testing.T) {
			var chunks []string
			var keys []string
			term := paneTerm{
				screen: func(context.Context) (string, error) { return prompt, nil },
				typing: func(_ context.Context, text string) error { chunks = append(chunks, text); return nil },
				keys:   func(_ context.Context, sent ...string) error { keys = append(keys, sent...); return nil },
			}
			h := &Handler{cfg: Config{Timing: Timing{EnterDelay: time.Millisecond}}}
			input := protocol.NewInput("command", "/compact keep the plan", "Enter")
			input.Command = true
			err := h.typeInto(t.Context(), term, input)
			if prompt == "❯" || prompt == "›" {
				if err != nil || len(chunks) < 2 || strings.Join(chunks, "") != input.Text || strings.Join(keys, ",") != "Enter" {
					t.Fatalf("typing=%v keys=%v err=%v", chunks, keys, err)
				}
			} else if !errors.Is(err, tmux.ErrCommandInput) || len(chunks) > 0 || len(keys) > 0 {
				t.Fatalf("dirty input: typing=%v keys=%v err=%v", chunks, keys, err)
			}
		})
	}
}
