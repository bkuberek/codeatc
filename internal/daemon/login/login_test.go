package login

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/login/logintest"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// rig is a handler over fake CLIs in a disposable directory, with its log captured.
type rig struct {
	t   *testing.T
	dir string
	h   *Handler
	log *bytes.Buffer
	mu  *sync.Mutex
}

type lockedWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func newRig(t *testing.T, timing Timing) *rig {
	t.Helper()
	dir := t.TempDir()
	logintest.Install(t, dir)
	buf, mu := &bytes.Buffer{}, &sync.Mutex{}
	logger := slog.New(slog.NewTextHandler(lockedWriter{mu, buf}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	prober := &daemon.Prober{Dirs: []string{dir, "/usr/bin", "/bin"}, Timeout: 5 * time.Second}
	if timing.PromptWait == 0 {
		timing.PromptWait = 10 * time.Second
	}
	if timing.TypePause == 0 {
		timing.TypePause = 20 * time.Millisecond
	}
	h := New(Config{Logger: logger, Home: dir, Prober: prober, Timing: timing})
	return &rig{t: t, dir: dir, h: h, log: buf, mu: mu}
}

func (r *rig) write(name, content string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) logText() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.log.String()
}

// pidOf reads a PID a fake CLI wrote, waiting for the file.
func (r *rig) pidOf(name string) int {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(filepath.Join(r.dir, name))
		if pid, perr := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && perr == nil && pid > 0 {
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatalf("the fake CLI wrote no %s", name)
	return 0
}

// gone says a process no longer runs (it may have been reaped already).
func gone(pid int) bool {
	err := syscall.Kill(pid, 0)
	return errors.Is(err, syscall.ESRCH)
}

// requireGone waits for the CLI and its child to be gone: every end kills the whole group.
func (r *rig) requireGone(names ...string) {
	r.t.Helper()
	for _, name := range names {
		pid := r.pidOf(name)
		deadline := time.Now().Add(5 * time.Second)
		for !gone(pid) {
			if time.Now().After(deadline) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				r.t.Fatalf("the %s process %d still runs", name, pid)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// session is one sign-in run against the rig, with its frames and prompt.
type session struct {
	frames  chan protocol.Frame
	prompts chan protocol.LoginPrompt
	result  chan *protocol.LoginResult
	cancel  context.CancelFunc
}

func (r *rig) start(ctx context.Context, req protocol.LoginRequest) *session {
	ctx, cancel := context.WithCancel(ctx)
	s := &session{frames: make(chan protocol.Frame, 4), prompts: make(chan protocol.LoginPrompt, 4), result: make(chan *protocol.LoginResult, 1), cancel: cancel}
	go func() {
		s.result <- r.h.run(ctx, req, s.frames, func(p protocol.LoginPrompt) bool { s.prompts <- p; return true })
	}()
	return s
}

func (s *session) prompt(t *testing.T) protocol.LoginPrompt {
	t.Helper()
	select {
	case p := <-s.prompts:
		return p
	case r := <-s.result:
		t.Fatalf("the sign-in ended before its prompt: %+v", r)
	case <-time.After(20 * time.Second):
		t.Fatal("no prompt")
	}
	return protocol.LoginPrompt{}
}

func (s *session) end(t *testing.T) *protocol.LoginResult {
	t.Helper()
	select {
	case r := <-s.result:
		s.cancel()
		return r
	case <-time.After(30 * time.Second):
		t.Fatal("the sign-in did not end")
	}
	return nil
}

var claudeAI = protocol.LoginRequest{Provider: protocol.ProviderClaude, Method: protocol.LoginMethodClaudeAI}

func TestTheCodeIsTypedOnceAndTheProviderSignsIn(t *testing.T) {
	r := newRig(t, Timing{})
	s := r.start(t.Context(), claudeAI)
	p := s.prompt(t)
	if p.URL != "https://claude.ai/oauth/authorize?code=true&state=example" || !p.NeedsCode || p.DeviceCode != "" {
		t.Fatalf("prompt = %+v", p)
	}
	s.frames <- protocol.NewLoginCode(logintest.GoodCode)
	res := s.end(t)
	if res.Outcome != protocol.LoginSignedIn || res.SignIn != protocol.SignedIn {
		t.Fatalf("result = %+v", res)
	}
	if res.Message != "Login successful." {
		t.Errorf("message = %q", res.Message)
	}
	args, _ := os.ReadFile(filepath.Join(r.dir, "args"))
	if strings.TrimSpace(string(args)) != "auth login --claudeai" {
		t.Errorf("args = %q", args)
	}
	r.requireGone("pid", "child")
	if strings.Contains(r.logText(), logintest.GoodCode) || strings.Contains(r.logText(), "GOODCODE") {
		t.Error("the code reached the log")
	}
}

func TestTheConsoleMethodSignsInWithTheConsoleFlag(t *testing.T) {
	r := newRig(t, Timing{})
	s := r.start(t.Context(), protocol.LoginRequest{Provider: protocol.ProviderClaude, Method: protocol.LoginMethodConsole})
	s.prompt(t)
	s.frames <- protocol.NewLoginCancel()
	if res := s.end(t); res.Outcome != protocol.LoginCanceled {
		t.Fatalf("result = %+v", res)
	}
	args, _ := os.ReadFile(filepath.Join(r.dir, "args"))
	if strings.TrimSpace(string(args)) != "auth login --console" {
		t.Errorf("args = %q", args)
	}
	r.requireGone("pid", "child")
}

func TestAWrongCodeFailsWithTheCLIsSanitizedMessage(t *testing.T) {
	r := newRig(t, Timing{})
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCode(logintest.BadCode)
	res := s.end(t)
	if res.Outcome != protocol.LoginFailed || res.Reason != protocol.LoginReasonRejected {
		t.Fatalf("result = %+v", res)
	}
	if !strings.HasPrefix(res.Message, "Couldn't log in: That code wasn't accepted.") || strings.Contains(res.Message, "BADCODE") {
		t.Errorf("message = %q", res.Message)
	}
	if res.SignIn != protocol.SignedOut {
		t.Errorf("sign_in = %q", res.SignIn)
	}
	r.requireGone("pid", "child")
	if strings.Contains(r.logText(), "BADCODE") {
		t.Error("the code reached the log")
	}
}

func TestACodeTheCLIAsksForAgainIsRejectedWithoutASecondEnter(t *testing.T) {
	r := newRig(t, Timing{})
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCode("no-hash-in-this-code")
	res := s.end(t)
	if res.Outcome != protocol.LoginFailed || res.Reason != protocol.LoginReasonRejected {
		t.Fatalf("result = %+v", res)
	}
	if !strings.HasPrefix(res.Message, "That doesn't look like the full code.") {
		t.Errorf("message = %q", res.Message)
	}
	// The fake waits for a second line after its second prompt: had atcd typed again, it would have exited 1 on
	// its own instead of being killed while it waited.
	r.requireGone("pid", "child")
}

func TestASecondCodeIsIgnored(t *testing.T) {
	r := newRig(t, Timing{Limit: 2 * time.Second})
	r.write("mode", "hang")
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCode(logintest.GoodCode)
	s.frames <- protocol.NewLoginCode(logintest.BadCode)
	res := s.end(t)
	if res.Outcome != protocol.LoginTimedOut {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(r.logText(), "ignored a sign-in code that was not expected") {
		t.Error("the second code was not ignored")
	}
	r.requireGone("pid", "child")
}

func TestASlowCLIStillShowsItsLink(t *testing.T) {
	r := newRig(t, Timing{PromptWait: 10 * time.Second})
	r.write("slow", "1")
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCode(logintest.GoodCode)
	if res := s.end(t); res.Outcome != protocol.LoginSignedIn {
		t.Fatalf("result = %+v", res)
	}
}

func TestACLIThatExitsEarlyIsUnparsedAndNamesItsVersion(t *testing.T) {
	r := newRig(t, Timing{})
	r.write("mode", "early")
	s := r.start(t.Context(), claudeAI)
	res := s.end(t)
	if res.Outcome != protocol.LoginFailed || res.Reason != protocol.LoginReasonUnparsed {
		t.Fatalf("result = %+v", res)
	}
	if res.Message != "claude 9.9.9 printed no sign-in link that CodeATC can read." {
		t.Errorf("message = %q", res.Message)
	}
	r.requireGone("pid", "child")
}

func TestACLIThatNeverPrintsALinkIsUnparsedAndKilled(t *testing.T) {
	r := newRig(t, Timing{PromptWait: 500 * time.Millisecond})
	r.write("mode", "nolink")
	s := r.start(t.Context(), claudeAI)
	res := s.end(t)
	if res.Outcome != protocol.LoginFailed || res.Reason != protocol.LoginReasonUnparsed {
		t.Fatalf("result = %+v", res)
	}
	r.requireGone("pid", "child")
}

func TestASignInPastItsLimitTimesOutAndIsKilled(t *testing.T) {
	r := newRig(t, Timing{Limit: time.Second})
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	res := s.end(t)
	if res.Outcome != protocol.LoginTimedOut || res.Reason != protocol.LoginReasonTimedOut {
		t.Fatalf("result = %+v", res)
	}
	r.requireGone("pid", "child")
}

func TestCancelKillsTheCLI(t *testing.T) {
	r := newRig(t, Timing{})
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCancel()
	if res := s.end(t); res.Outcome != protocol.LoginCanceled {
		t.Fatalf("result = %+v", res)
	}
	r.requireGone("pid", "child")
}

func TestShutdownKillsTheCLIWithoutAnAnswer(t *testing.T) {
	r := newRig(t, Timing{})
	ctx, stop := context.WithCancel(t.Context())
	r.h.ctx = ctx
	s := r.start(ctx, claudeAI)
	s.prompt(t)
	stop()
	if res := s.end(t); res != nil {
		t.Fatalf("result after shutdown = %+v", res)
	}
	r.requireGone("pid", "child")
	if !strings.Contains(r.logText(), "stopped with atcd") {
		t.Error("the shutdown was not logged")
	}
}

func TestALostRelayKillsTheCLI(t *testing.T) {
	r := newRig(t, Timing{})
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	close(s.frames)
	if res := s.end(t); res != nil {
		t.Fatalf("result after the relay closed = %+v", res)
	}
	r.requireGone("pid", "child")
}

func TestCodexShowsItsDeviceCodeAndSignsInWhenTheOwnerFinishes(t *testing.T) {
	r := newRig(t, Timing{})
	s := r.start(t.Context(), protocol.LoginRequest{Provider: protocol.ProviderCodex, Method: protocol.LoginMethodDevice})
	p := s.prompt(t)
	if p.URL != "https://auth.openai.com/codex/device" || p.DeviceCode != "WXYZ-98765" || p.NeedsCode {
		t.Fatalf("prompt = %+v", p)
	}
	// A code sent to Codex is ignored: it takes none.
	s.frames <- protocol.NewLoginCode("anything")
	r.write("approved", "")
	res := s.end(t)
	if res.Outcome != protocol.LoginSignedIn || res.SignIn != protocol.SignedIn || res.Message != "Successfully logged in" {
		t.Fatalf("result = %+v", res)
	}
	args, _ := os.ReadFile(filepath.Join(r.dir, "args"))
	if strings.TrimSpace(string(args)) != "login --device-auth" {
		t.Errorf("args = %q", args)
	}
	r.requireGone("pid")
}

func TestOneSignInPerProviderAtATime(t *testing.T) {
	r := newRig(t, Timing{})
	first := r.start(t.Context(), claudeAI)
	first.prompt(t)
	second := r.start(t.Context(), claudeAI)
	if res := second.end(t); res.Outcome != protocol.LoginFailed || res.Reason != protocol.LoginReasonBusy {
		t.Fatalf("second = %+v", res)
	}
	first.frames <- protocol.NewLoginCancel()
	first.end(t)
	r.requireGone("pid", "child")
}

func TestAMissingCLIIsSaid(t *testing.T) {
	r := newRig(t, Timing{})
	r.h.cfg.Prober = &daemon.Prober{Dirs: []string{t.TempDir()}}
	s := r.start(t.Context(), claudeAI)
	if res := s.end(t); res.Outcome != protocol.LoginFailed || res.Reason != protocol.LoginReasonCLIMissing {
		t.Fatalf("result = %+v", res)
	}
}

func TestTheCLIRunsWithoutADisplayOrABrowser(t *testing.T) {
	env := environment([]string{"/opt/tools"})
	joined := "\n" + strings.Join(env, "\n") + "\n"
	for _, want := range []string{"\nPATH=/opt/tools\n", "\nBROWSER=true\n", "\nTERM=xterm-256color\n"} {
		if !strings.Contains(joined, want) {
			t.Errorf("environment lacks %q", strings.TrimSpace(want))
		}
	}
	for _, banned := range []string{"\nDISPLAY=", "\nWAYLAND_DISPLAY="} {
		if strings.Contains(joined, banned) {
			t.Errorf("environment keeps %q", strings.TrimSpace(banned))
		}
	}
}
