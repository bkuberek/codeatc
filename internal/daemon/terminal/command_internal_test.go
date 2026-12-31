package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

func TestCommandFrameUsesTheGuardedLiteralSender(t *testing.T) {
	for _, prompt := range []string{"❯", "›", "❯ unsent", "unknown"} {
		t.Run(prompt, func(t *testing.T) {
			var chunks []string
			var keys []string
			term := paneTerm{
				screen: func(context.Context) (string, error) {
					if len(chunks) > 0 && len(keys) == 0 {
						return prompt + " " + strings.Join(chunks, ""), nil
					}
					return prompt, nil
				},
				typing: func(_ context.Context, text string) error { chunks = append(chunks, text); return nil },
				keys:   func(_ context.Context, sent ...string) error { keys = append(keys, sent...); return nil },
			}
			h := &Handler{cfg: Config{Timing: Timing{EnterDelay: time.Millisecond}}}
			input := protocol.NewInput("command", "/compact keep the plan", "Enter")
			input.Command = true
			err := h.typeInto(t.Context(), term, input)
			switch {
			case prompt == "❯":
				if err != nil || len(chunks) < 2 || strings.Join(chunks, "") != input.Text || strings.Join(keys, ",") != "Enter" {
					t.Fatalf("typing=%v keys=%v err=%v", chunks, keys, err)
				}
			case prompt == "›":
				// A bare Codex prompt is not its slash-command layout: Enter would run whatever a popup highlights.
				// It was typed, so its refusal is not one from before the first keystroke.
				if !errors.Is(err, tmux.ErrCommandInput) || errors.As(err, new(commandNotTyped)) || slices.Contains(keys, "Enter") {
					t.Fatalf("bare Codex prompt: typing=%v keys=%v err=%v", chunks, keys, err)
				}
			case !errors.Is(err, tmux.ErrCommandInput) || !errors.As(err, new(commandNotTyped)) || len(chunks) > 0 || len(keys) > 0:
				t.Fatalf("dirty input: typing=%v keys=%v err=%v", chunks, keys, err)
			}
		})
	}
}

// Codex 0.172.0 shows a typed slash command in its popup layout: the highlighted command above the composer, and
// the metadata line that ends the input. That layout, naming the command typed, gets one Enter.
func TestCodexCommandFrameNeedsItsPopupLayout(t *testing.T) {
	const metadata = "\n\n  GPT-6.1-Sol default · ~/example/repo"
	empty := "\x1b[1m›\x1b[0m \x1b[2mAsk Codex to do anything\x1b[0m" + metadata + "\n  \x1b[1m←\x1b[0m for agents · \x1b[1m?\x1b[0m for shortcuts"
	var chunks, keys []string
	term := paneTerm{
		screen: func(context.Context) (string, error) {
			if len(chunks) > 0 && len(keys) == 0 {
				return "\x1b[1;7m› /compact      \x1b[0;7msummarize conversation\x1b[0m\n\n\x1b[1m›\x1b[0m " + strings.Join(chunks, "") + metadata, nil
			}
			return empty, nil
		},
		typing: func(_ context.Context, text string) error { chunks = append(chunks, text); return nil },
		keys:   func(_ context.Context, sent ...string) error { keys = append(keys, sent...); return nil },
	}
	h := &Handler{cfg: Config{Timing: Timing{EnterDelay: time.Millisecond}}}
	input := protocol.NewInput("command", "/compact", "Enter")
	input.Command = true
	if err := h.typeInto(t.Context(), term, input); err != nil || strings.Join(chunks, "") != "/compact" || strings.Join(keys, ",") != "Enter" {
		t.Fatalf("typing=%v keys=%v err=%v", chunks, keys, err)
	}
}

func TestCommandRefusalUsesItsOwnFrameCode(t *testing.T) {
	for _, tc := range []struct {
		code string
		err  error
	}{
		{"command_input", tmux.ErrCommandInput},
		{"command_submit", tmux.ErrCommandSubmit},
		{protocol.PaneCodeCommandNotTyped, commandNotTyped{tmux.ErrCommandInput}},
		{"not_found", commandNotTyped{tmux.ErrNotFound}},
		{protocol.PaneCodeCommandNoEnter, tmux.ErrCommandNoEnter},
		{protocol.PaneCodeCommandNotTyped, commandNotTyped{errors.New("the idle stop could not be invalidated")}},
	} {
		t.Run(tc.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = conn.CloseNow() }()
				h := new(Handler)
				h.answer(r.Context(), conn, "command", tc.err)
			}))
			defer server.Close()
			conn, response, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			if response != nil && response.Body != nil {
				_ = response.Body.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.CloseNow() }()
			_, raw, err := conn.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var frame protocol.ErrorFrame
			if err := json.Unmarshal(raw, &frame); err != nil {
				t.Fatal(err)
			}
			if frame.Code != tc.code || frame.ReqID != "command" {
				t.Fatalf("frame=%+v", frame)
			}
		})
	}
}

func TestClearFrameReturnsPartialTextOnError(t *testing.T) {
	stop := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(stop) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		view := "────\n❯ first\nsecond\n────\n? for shortcuts"
		term := paneTerm{screen: func(context.Context) (string, error) { return view, nil }, keys: func(_ context.Context, keys ...string) error {
			if keys[0] == "C-u" {
				view = "────\n❯ first\n\n────\n? for shortcuts"
			}
			return nil
		}}
		requests := make(chan protocol.Frame, 1)
		requests <- protocol.Input{Type: protocol.FrameInput, ReqID: "clear", Clear: true}
		done := make(chan struct{})
		go func() { defer close(done); new(Handler).servePaneRequests(ctx, conn, term, requests) }()
		<-stop
		cancel()
		<-done
	}))
	t.Cleanup(server.Close)
	t.Cleanup(finish)
	conn, response, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	_, data, err := conn.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var frame protocol.ErrorFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatal(err)
	}
	if frame.Code != "command_input" || frame.Cleared != "\nsecond" || frame.ReqID != "clear" {
		t.Fatalf("frame=%+v", frame)
	}
	finish()
}

// idleGuardDown is a host whose idle-stop guard cannot be invalidated.
type idleGuardDown struct{ daemon.HandlerHost }

func (idleGuardDown) InvalidateIdleStop(context.Context, string, int) error {
	return errors.New("the idle stop could not be invalidated")
}

// A command atcd refuses before its first keystroke, because its idle-stop guard failed, is one that typed nothing
// (command_not_typed), not a failure that may have typed (X72); a guarded Enter refused the same way sends no key.
func TestARefusalBeforeTypingIsNotTyped(t *testing.T) {
	input := protocol.NewInput("command", "/compact", "Enter")
	input.Command = true
	for _, tc := range []struct {
		frame protocol.Frame
		code  string
	}{
		{input, protocol.PaneCodeCommandNotTyped},
		{protocol.NewCommandEnter("command", 1, "/compact"), protocol.PaneCodeCommandNoEnter},
	} {
		t.Run(tc.code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = conn.CloseNow() }()
				h := &Handler{ctx: r.Context(), host: idleGuardDown{}}
				untouched := func(context.Context, string) error { t.Error("typed into the pane"); return nil }
				term := paneTerm{lane: "lane-alpha", generation: 1, typing: untouched,
					keys: func(context.Context, ...string) error { t.Error("pressed a key"); return nil },
					screen: func(context.Context) (string, error) {
						return "────\n❯ /compact\n────\n  ? for shortcuts", nil
					},
				}
				requests := make(chan protocol.Frame, 1)
				requests <- tc.frame
				ctx, cancel := context.WithCancel(r.Context())
				defer cancel()
				go h.servePaneRequests(ctx, conn, term, requests)
				_, _, _ = conn.Read(r.Context())
			}))
			defer server.Close()
			conn, response, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			if response != nil && response.Body != nil {
				_ = response.Body.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.CloseNow() }()
			_, raw, err := conn.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var frame protocol.ErrorFrame
			if err := json.Unmarshal(raw, &frame); err != nil {
				t.Fatal(err)
			}
			if frame.Code != tc.code || frame.ReqID != "command" {
				t.Fatalf("frame=%+v, want code %s", frame, tc.code)
			}
		})
	}
}
