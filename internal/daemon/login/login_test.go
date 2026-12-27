package login

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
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
	env := agentenv.Policy{Home: dir, File: filepath.Join(dir, ".config", "atcd", "env"), Environ: logintest.Environ(dir)}
	h := New(Config{Logger: logger, Home: dir, Prober: prober, Timing: timing, Env: env})
	return &rig{t: t, dir: dir, h: h, log: buf, mu: mu}
}

// setEnviron gives atcd another environment of its own, for the sign-in and its sign-in checks alike.
func (r *rig) setEnviron(environ func() []string) {
	r.h.cfg.Env.Environ = environ
	r.h.cfg.Prober.Env = r.h.cfg.Env.Environment
}

// envFile writes the agents' env file with a mode.
func (r *rig) envFile(content string, mode os.FileMode) {
	r.t.Helper()
	path := r.h.cfg.Env.File
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		r.t.Fatal(err)
	}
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

// The CLI gets the agents' environment and nothing else of atcd's: the base variables, the launch PATH, the env file,
// a terminal type and a browser that opens nothing. Sentinels in atcd's own environment never reach it; a failure
// names a variable, never its value.
func TestTheCLIGetsTheAgentsEnvironmentAndNothingElse(t *testing.T) {
	r := newRig(t, Timing{})
	sentinels := map[string]string{
		"ATC_TOWER_DATABASE_URL":     "postgres://sentinel-database-7f3a@db.invalid/atc",
		"ATC_TOWER_OWNER_TOKEN_HASH": "sentinel-owner-hash-91c2",
		"ATCD_OTLP_FORWARD_ENDPOINT": "https://sentinel-forward.invalid",
		"OPENAI_API_KEY":             "sk-sentinel-atcd-own-5d1e",
		"DISPLAY":                    ":77-sentinel",
		"WAYLAND_DISPLAY":            "wayland-sentinel",
		"BROWSER":                    "browser-sentinel",
		"TERM":                       "term-sentinel",
		"SSH_AUTH_SOCK":              "/tmp/sentinel-agent.sock",
	}
	r.setEnviron(func() []string {
		env := logintest.Environ(r.dir)()
		for name, value := range sentinels {
			env = append(env, name+"="+value)
		}
		return env
	})
	r.envFile("# the agents' settings\nAGENT_SETTING=from-env-file\nCLAUDE_CONFIG_DIR="+filepath.Join(r.dir, "claude-root")+"\n", 0o600)
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCancel()
	s.end(t)
	raw, err := os.ReadFile(filepath.Join(r.dir, "environ"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			got[name] = value
		}
	}
	for name, value := range sentinels {
		if strings.Contains(string(raw), value) {
			t.Errorf("atcd's own %s reached the CLI", name)
		}
	}
	want := map[string]string{
		"HOME": r.dir, "USER": "alpha", "LANG": "C.UTF-8", "TERM": "xterm-256color", "BROWSER": "true",
		"AGENT_SETTING": "from-env-file", "CLAUDE_CONFIG_DIR": filepath.Join(r.dir, "claude-root"),
		"PATH": agentenv.PathList(r.dir, runtime.GOOS),
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s is not the agents' value", name)
		}
	}
	// The shell adds its own few; anything else came from atcd.
	allowed := map[string]bool{"PWD": true, "OLDPWD": true, "SHLVL": true, "_": true, "LOGNAME": true, "SHELL": true}
	for name := range got {
		if _, ok := want[name]; !ok && !allowed[name] {
			t.Errorf("the CLI got %s, which no policy gives it", name)
		}
	}
}

// A sign-in writes, and its check reads, the credential root the agents use: CODEX_HOME and CLAUDE_CONFIG_DIR of the
// env file, not the default roots under the home directory.
func TestASignInUsesTheAgentsCredentialRoot(t *testing.T) {
	r := newRig(t, Timing{})
	codexRoot, claudeRoot := filepath.Join(r.dir, "codex-root"), filepath.Join(r.dir, "claude-root")
	r.envFile("CODEX_HOME="+codexRoot+"\nCLAUDE_CONFIG_DIR="+claudeRoot+"\n", 0o600)

	s := r.start(t.Context(), protocol.LoginRequest{Provider: protocol.ProviderCodex, Method: protocol.LoginMethodDevice})
	s.prompt(t)
	r.write("approved", "")
	if res := s.end(t); res.Outcome != protocol.LoginSignedIn || res.SignIn != protocol.SignedIn {
		t.Fatalf("codex = %+v", res)
	}
	s = r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCode(logintest.GoodCode)
	if res := s.end(t); res.Outcome != protocol.LoginSignedIn || res.SignIn != protocol.SignedIn {
		t.Fatalf("claude = %+v", res)
	}
	for _, path := range []string{filepath.Join(codexRoot, "signed-in"), filepath.Join(claudeRoot, "signed-in")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the sign-in did not write the agents' root: %v", err)
		}
	}
	for _, path := range []string{filepath.Join(r.dir, ".codex", "signed-in"), filepath.Join(r.dir, ".claude", "signed-in")} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("the sign-in wrote the default root %s", path)
		}
	}
	// A check in atcd's own environment, which has no CODEX_HOME, reads the default root and sees no sign-in: the
	// mismatch the policy prevents.
	own := &daemon.Prober{Dirs: r.h.cfg.Prober.Dirs, Env: func(context.Context) ([]string, error) { return logintest.Environ(r.dir)(), nil }}
	if got := own.Provider(t.Context(), protocol.ProviderCodex).SignIn; got != protocol.SignedOut {
		t.Errorf("the default root reads %s", got)
	}
	if got := r.h.cfg.Prober.Provider(t.Context(), protocol.ProviderCodex).SignIn; got != protocol.SignedIn {
		t.Errorf("the agents' root reads %s", got)
	}
}

// An env file its group or others can read starts nothing, and nothing of it is said or logged.
func TestARefusedEnvFileStartsNothing(t *testing.T) {
	r := newRig(t, Timing{})
	r.envFile("OPENAI_API_KEY=sk-sentinel-loose-file-2b7c\n", 0o644)
	s := r.start(t.Context(), claudeAI)
	res := s.end(t)
	if res.Outcome != protocol.LoginFailed || res.Reason != protocol.LoginReasonEnvRefused {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "args")); err == nil {
		t.Error("the CLI ran")
	}
	if strings.Contains(res.Message, "sentinel") || strings.Contains(r.logText(), "sentinel") {
		t.Error("the env file's value was said")
	}
	// The sign-in check fails closed too: unknown, not the default root's answer.
	if got := r.h.cfg.Prober.Provider(t.Context(), protocol.ProviderClaude).SignIn; got != protocol.SignedUnknown {
		t.Errorf("the check with a refused env file = %s", got)
	}
}

// Claude Code shows its link before its first prompt: the owner may send the code at once, and the first prompt is
// not taken for a new one.
func TestACodeSentBeforeALatePromptIsTypedIntoIt(t *testing.T) {
	r := newRig(t, Timing{})
	r.write("mode", "lateprompt")
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCode(logintest.GoodCode)
	if res := s.end(t); res.Outcome != protocol.LoginSignedIn {
		t.Fatalf("result = %+v", res)
	}
}

// A terminal UI that draws its prompt again, empty, after Enter, with the label and the input on lines of their own,
// is not asking again: a good code signs in. One that refuses the code and then asks again is still rejected.
func TestARedrawnPromptIsNotARefusal(t *testing.T) {
	r := newRig(t, Timing{})
	r.write("mode", "tui")
	s := r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCode(logintest.GoodCode)
	if res := s.end(t); res.Outcome != protocol.LoginSignedIn {
		t.Fatalf("redraw = %+v", res)
	}

	r = newRig(t, Timing{})
	r.write("mode", "tuireject")
	s = r.start(t.Context(), claudeAI)
	s.prompt(t)
	s.frames <- protocol.NewLoginCode(logintest.BadCode)
	res := s.end(t)
	if res.Outcome != protocol.LoginFailed || res.Reason != protocol.LoginReasonRejected || !strings.HasPrefix(res.Message, "That code wasn't accepted.") {
		t.Fatalf("refusal = %+v", res)
	}
	r.requireGone("pid", "child")
}

// An offset taken before the buffer is trimmed still names the same point of the output: text printed before it,
// the first prompt included, never comes back as text after it.
func TestTheOutputOffsetSurvivesATrim(t *testing.T) {
	c := &cli{}
	c.out = []byte("Paste code here if prompted > ")
	at := c.size()
	push := func(b []byte) {
		c.out = append(c.out, b...)
		if len(c.out) > outputLimit {
			c.trimmed += len(c.out) - outputLimit
			c.out = append([]byte(nil), c.out[len(c.out)-outputLimit:]...)
		}
	}
	push([]byte("after\r\n"))
	if got := c.outputSince(at); got != "after\n" {
		t.Fatalf("before a trim = %q", got)
	}
	push([]byte(strings.Repeat("x", outputLimit)))
	if got := c.outputSince(at); strings.Contains(got, "Paste code") || len(got) != outputLimit {
		t.Fatalf("after a trim the offset moved (%d bytes)", len(got))
	}
	if c.size() != len("Paste code here if prompted > ")+len("after\r\n")+outputLimit {
		t.Fatalf("size = %d", c.size())
	}
}

// The handler never changes a prober it is given: the demo shares one with its daemon.
func TestTheCallersProberIsNotChanged(t *testing.T) {
	shared := &daemon.Prober{Dirs: []string{t.TempDir()}}
	h := New(Config{Home: t.TempDir(), Prober: shared})
	if shared.Env != nil {
		t.Fatal("the caller's prober was given an Env")
	}
	if h.cfg.Prober == shared || h.cfg.Prober.Env == nil {
		t.Fatal("the handler's prober has no environment of its own")
	}
}
