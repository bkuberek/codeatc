// Package login is atcd's side of provider sign-in (terminal.md, "Provider sign-in"): it serves the providers and
// login relays of desired state. A providers relay asks the provider CLIs again now and answers what they said. A
// login relay runs `claude auth login` or `codex login --device-auth` in a private PTY, sends the console the
// sign-in link (and Codex's device code), types the code the owner pasted once, and answers how it ended. The
// CLI stores its credentials where it always does; nothing here reads them, and the code and the CLI's raw output
// are never logged, journaled or sent.
package login

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// Timing of a sign-in (terminal.md, "Provider sign-in").
type Timing struct {
	// PromptWait is how long the CLI has to print its link. The default is 60 seconds.
	PromptWait time.Duration
	// Limit is the hard limit of a sign-in, from its start. The default is 10 minutes.
	Limit time.Duration
	// TypePause is the wait between the code and its Enter. The default is 300 milliseconds.
	TypePause time.Duration
}

// Config is the handler's.
type Config struct {
	Logger *slog.Logger
	// Home is the directory the CLI runs in, the user's home directory.
	Home string
	// Prober finds the provider CLIs and checks their sign-in. The default looks where atcd's prober does. For a
	// prober with no Env of its own the handler uses a copy with Env's, so its sign-in check reads the credential
	// root the sign-in writes; the prober passed in is not changed.
	Prober *daemon.Prober
	// Env is the agents' environment policy, which the CLI runs in. The default is that of Home.
	Env agentenv.Policy
	// Timing overrides the waits (tests).
	Timing Timing
}

// Handler serves the providers and login relays of desired state. It is a daemon.Binder and is safe for concurrent
// use.
type Handler struct {
	cfg  Config
	host daemon.HandlerHost
	ctx  context.Context
	wg   sync.WaitGroup

	mu       sync.Mutex
	inflight map[string]bool
	busy     map[string]bool // providers with a sign-in running
}

var _ daemon.Binder = (*Handler)(nil)

// New returns a handler; it does nothing until the daemon binds it.
func New(cfg Config) *Handler {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Env.Home == "" {
		cfg.Env.Home = cfg.Home
	}
	if cfg.Prober == nil {
		cfg.Prober = daemon.NewProber(cfg.Home)
	}
	if cfg.Prober.Env == nil {
		// A prober of the handler's own, with the caller's settings and the policy's environment: the caller's (the
		// demo shares one) is not changed.
		p := cfg.Prober
		cfg.Prober = &daemon.Prober{Dirs: p.Dirs, Timeout: p.Timeout, Run: p.Run, Names: p.Names, Env: cfg.Env.Environment}
	}
	if cfg.Timing.PromptWait <= 0 {
		cfg.Timing.PromptWait = time.Minute
	}
	if cfg.Timing.Limit <= 0 {
		cfg.Timing.Limit = 10 * time.Minute
	}
	if cfg.Timing.TypePause <= 0 {
		cfg.Timing.TypePause = 300 * time.Millisecond
	}
	return &Handler{cfg: cfg, inflight: map[string]bool{}, busy: map[string]bool{}}
}

// Bind takes the daemon's host.
func (h *Handler) Bind(ctx context.Context, host daemon.HandlerHost) error {
	h.host, h.ctx = host, ctx
	return nil
}

// Wait returns when every relay it served has ended, and so every CLI it started has been killed.
func (h *Handler) Wait() { h.wg.Wait() }

// Apply opens each providers and login relay of the snapshot once.
func (h *Handler) Apply(_ context.Context, desired protocol.DesiredState) error {
	if h.host == nil {
		return errors.New("the login handler is not bound to the daemon yet")
	}
	for _, item := range desired.Relays {
		if item.Kind != protocol.RelayProviders && (item.Kind != protocol.RelayLogin || item.Login == nil) {
			continue
		}
		key := "relay:" + item.RelayID
		h.mu.Lock()
		busy := h.inflight[key]
		h.inflight[key] = true
		h.mu.Unlock()
		if busy {
			continue
		}
		if _, applied, err := h.host.Applied(h.ctx, key); err != nil || applied {
			h.release(key)
			continue
		}
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			defer h.release(key)
			h.open(item, key)
		}()
	}
	return nil
}

func (h *Handler) release(key string) {
	h.mu.Lock()
	delete(h.inflight, key)
	h.mu.Unlock()
}

// open dials the relay and serves it.
func (h *Handler) open(item protocol.RelayItem, key string) {
	ctx := h.ctx
	if h.host.Now().UnixMilli() >= item.ExpiresAt {
		_ = h.host.MarkApplied(ctx, key, "expired")
		return
	}
	conn, err := h.host.DialRelay(ctx, item.RelayID)
	switch {
	case err == nil:
	case protocol.IsCode(err, protocol.CodeNotFound):
		_ = h.host.MarkApplied(ctx, key, "gone")
		return
	default:
		if ctx.Err() == nil {
			h.cfg.Logger.Warn("a sign-in relay could not be opened", "relay", item.RelayID, "error", err)
		}
		return
	}
	_ = h.host.MarkApplied(ctx, key, "opened")
	defer func() { _ = conn.CloseNow() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		if err := link.KeepAlive(ctx, conn); err != nil && ctx.Err() == nil {
			cancel()
		}
	}()
	if item.Kind == protocol.RelayProviders {
		h.send(ctx, conn, protocol.NewProvidersResult(h.check(ctx)))
	} else {
		h.serveLogin(ctx, conn, *item.Login)
	}
	h.send(ctx, conn, protocol.NewExit(protocol.ExitDetached, ""))
	_ = conn.Close(websocket.StatusNormalClosure, "done")
}

// send writes one frame; false when the relay is gone.
func (h *Handler) send(ctx context.Context, conn *websocket.Conn, f protocol.Frame) bool {
	data, err := protocol.EncodeFrame(f)
	if err != nil {
		h.cfg.Logger.Warn("a sign-in frame did not validate", "type", f.FrameType(), "error", err)
		return false
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, data) == nil
}

// check asks the provider CLIs again: through the daemon, which keeps the answer for the next heartbeat and wakes
// subscription detection, or with the handler's own prober.
func (h *Handler) check(ctx context.Context) []protocol.ProviderInfo {
	if checker, ok := h.host.(daemon.ProviderChecker); ok {
		return checker.CheckProviders(ctx)
	}
	zero := int64(0)
	out := []protocol.ProviderInfo{h.cfg.Prober.Provider(ctx, protocol.ProviderClaude), h.cfg.Prober.Provider(ctx, protocol.ProviderCodex)}
	for i := range out {
		out[i].CheckedAgeMs = &zero
	}
	return out
}

// signIn is the provider's sign-in after a check, "" when it could not be read.
func (h *Handler) signIn(ctx context.Context, provider string) string {
	if ctx.Err() != nil {
		return ""
	}
	for _, p := range h.check(ctx) {
		if p.Provider == provider {
			return p.SignIn
		}
	}
	return ""
}

// claim takes the provider for one sign-in; false while another runs.
func (h *Handler) claim(provider string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy[provider] {
		return false
	}
	h.busy[provider] = true
	return true
}

func (h *Handler) unclaim(provider string) {
	h.mu.Lock()
	delete(h.busy, provider)
	h.mu.Unlock()
}

// serveLogin runs one sign-in on its relay: the console's frames come in, the prompt and the result go out.
func (h *Handler) serveLogin(ctx context.Context, conn *websocket.Conn, req protocol.LoginRequest) {
	frames := make(chan protocol.Frame, 4)
	go func() {
		defer close(frames)
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if kind != websocket.MessageText {
				continue
			}
			f, err := protocol.DecodeConsoleFrame(data)
			if err != nil {
				// The error names no content of the frame.
				h.cfg.Logger.Debug("a sign-in frame was not understood", "error", err)
				continue
			}
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	prompt := func(p protocol.LoginPrompt) bool { return h.send(ctx, conn, p) }
	result := h.run(ctx, req, frames, prompt)
	if result == nil {
		return
	}
	h.send(ctx, conn, *result)
}

// failed returns a failed result.
func failed(reason, message string) *protocol.LoginResult {
	r := protocol.NewLoginResult(protocol.LoginFailed, reason, message, "")
	return &r
}

// phase of a sign-in.
type phase int

const (
	waitingLink phase = iota
	waitingOwner
	submitted
)

// run runs the CLI and answers how the sign-in ended, or nil when nobody can hear the answer: the relay closed or
// atcd is stopping. Every path kills the CLI.
func (h *Handler) run(ctx context.Context, req protocol.LoginRequest, frames <-chan protocol.Frame, prompt func(protocol.LoginPrompt) bool) *protocol.LoginResult {
	if err := req.Validate(); err != nil {
		return failed(protocol.LoginReasonInvalidInput, "")
	}
	if !h.claim(req.Provider) {
		return failed(protocol.LoginReasonBusy, "Another sign-in of "+req.Provider+" is running on this machine.")
	}
	defer h.unclaim(req.Provider)
	path, ok := h.cfg.Prober.Lookup(req.Provider)
	if !ok {
		return failed(protocol.LoginReasonCLIMissing, "The "+req.Provider+" CLI is not installed on this machine.")
	}
	env, err := environment(ctx, h.cfg.Env)
	if err != nil {
		// The error names the file's mode, never a value.
		h.cfg.Logger.Warn("a provider sign-in did not start: the env file was refused", "provider", req.Provider, "error", err)
		return failed(protocol.LoginReasonEnvRefused, "~/.config/atcd/env can be read by others, or a line of it is not KEY=VALUE: fix it (mode 0600), then try again.")
	}
	c, err := start(path, h.cfg.Home, env, req)
	if err != nil {
		h.cfg.Logger.Warn("a provider sign-in could not start", "provider", req.Provider, "error", err)
		return failed(protocol.LoginReasonSpawnFailed, "The "+req.Provider+" CLI could not be started.")
	}
	defer c.kill()
	h.cfg.Logger.Info("a provider sign-in started", "provider", req.Provider, "method", req.Method)

	limit := time.NewTimer(h.cfg.Timing.Limit)
	defer limit.Stop()
	promptWait := time.NewTimer(h.cfg.Timing.PromptWait)
	defer promptWait.Stop()

	state := waitingLink
	code := ""
	sentAt := 0
	needsCode := req.Provider == protocol.ProviderClaude
	unparsed := func() *protocol.LoginResult {
		c.kill()
		r := failed(protocol.LoginReasonUnparsed, h.unparsedMessage(ctx, path, req.Provider))
		r.SignIn = h.signIn(ctx, req.Provider)
		return r
	}
	finish := func(r *protocol.LoginResult) *protocol.LoginResult {
		c.kill()
		if r.SignIn == "" {
			r.SignIn = h.signIn(ctx, req.Provider)
		}
		h.cfg.Logger.Info("a provider sign-in ended", "provider", req.Provider, "outcome", r.Outcome, "reason", r.Reason)
		return r
	}
	// after returns what the CLI printed since the code was typed, or all of it before.
	after := func() string {
		if state != submitted {
			return c.output()
		}
		return c.outputSince(sentAt)
	}
	for {
		select {
		case <-c.notify:
			switch state {
			case waitingLink:
				text := c.output()
				link, end := findURL(req.Provider, text)
				if link == "" {
					continue
				}
				device := ""
				if req.Provider == protocol.ProviderCodex {
					if device = findDeviceCode(text[end:]); device == "" {
						continue
					}
				}
				// Claude Code is ready for the code only once it shows its first prompt: a code typed before it
				// would be read by nothing, and that first prompt would later look like a new one.
				if needsCode && !hasPrompt(text[end:]) {
					continue
				}
				if !prompt(protocol.NewLoginPrompt(link, device, needsCode)) {
					c.kill()
					h.signIn(ctx, req.Provider)
					return nil
				}
				promptWait.Stop()
				state = waitingOwner
			case submitted:
				if reprompted(c.outputSince(sentAt)) {
					r := failed(protocol.LoginReasonRejected, statusLine(c.outputSince(sentAt), code))
					return finish(r)
				}
			}
		case <-c.exited:
			c.settle()
			if state == waitingLink {
				return unparsed()
			}
			text := after()
			if c.exitCode == 0 {
				signIn := h.signIn(ctx, req.Provider)
				if signIn == protocol.SignedIn {
					r := protocol.NewLoginResult(protocol.LoginSignedIn, "", statusLine(text, code), signIn)
					return finish(&r)
				}
				r := failed(protocol.LoginReasonNotSignedIn, statusLine(text, code))
				r.SignIn = signIn
				return finish(r)
			}
			line := statusLine(text, code)
			reason := protocol.LoginReasonExited
			if refused.MatchString(line) {
				reason = protocol.LoginReasonRejected
			}
			return finish(failed(reason, line))
		case f, ok := <-frames:
			if !ok {
				c.kill()
				h.signIn(ctx, req.Provider)
				h.cfg.Logger.Info("a provider sign-in ended with its relay", "provider", req.Provider)
				return nil
			}
			switch f := f.(type) {
			case protocol.LoginCancel:
				r := protocol.NewLoginResult(protocol.LoginCanceled, protocol.LoginReasonCanceled, "", "")
				return finish(&r)
			case protocol.LoginCode:
				if state != waitingOwner || !needsCode || code != "" {
					h.cfg.Logger.Info("ignored a sign-in code that was not expected", "provider", req.Provider)
					continue
				}
				code = f.Code
				sentAt = c.size()
				state = submitted
				if err := c.typeCode(ctx, code, h.cfg.Timing.TypePause); err != nil && ctx.Err() == nil {
					h.cfg.Logger.Info("the sign-in code could not be typed", "provider", req.Provider)
				}
			}
		case <-promptWait.C:
			if state == waitingLink {
				return unparsed()
			}
		case <-limit.C:
			r := protocol.NewLoginResult(protocol.LoginTimedOut, protocol.LoginReasonTimedOut, "", "")
			return finish(&r)
		case <-ctx.Done():
			c.kill()
			h.cfg.Logger.Info("a provider sign-in was stopped with atcd or its relay", "provider", req.Provider)
			return nil
		}
	}
}

// promptInput returns what a line shows in Claude Code's code prompt (the text after its marker and `>`), and
// false for a line that is no code prompt.
func promptInput(line string) (string, bool) {
	loc := codePrompt.FindStringIndex(line)
	if loc == nil {
		return "", false
	}
	rest := line[loc[1]:]
	if i := strings.Index(rest, ">"); i >= 0 {
		rest = rest[i+1:]
	}
	return strings.TrimSpace(rest), true
}

// hasPrompt says text shows Claude Code's code prompt.
func hasPrompt(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if _, ok := promptInput(line); ok {
			return true
		}
	}
	return false
}

// reprompted says the CLI asked for the code again after it was typed: text, printed after the code, holds a line in
// which the CLI refuses the code (refusal) and, after it, a code prompt whose input is empty. Without that evidence an
// empty prompt is a redraw (a terminal UI that draws its prompt again after Enter, or puts the label and the input on
// lines of their own) and the sign-in goes on: the CLI's exit or the limit decides. The prompt's input is compared,
// never the whole line, so a code such as ">" cannot pass for an empty prompt or hide one. The code is typed only
// after the first prompt showed, so that one is never in text.
func reprompted(text string) bool {
	evidence := false
	for _, line := range strings.Split(text, "\n") {
		input, isPrompt := promptInput(line)
		switch {
		case isPrompt && input == "" && evidence:
			return true
		case !isPrompt && refusal.MatchString(line):
			evidence = true
		}
	}
	return false
}

// unparsedMessage names the CLI and its version, never its output.
func (h *Handler) unparsedMessage(ctx context.Context, path, provider string) string {
	name := provider
	if v := versionOf(ctx, path); v != "" {
		name += " " + v
	}
	return fmt.Sprintf("%s printed no sign-in link that CodeATC can read.", name)
}

// versionOf asks a CLI for its version, briefly; "" when it cannot say.
func versionOf(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return versionPattern.FindString(string(out))
}
