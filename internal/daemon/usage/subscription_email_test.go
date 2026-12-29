package usage

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	testEmail = "alice@example.com"
	// rateLimitsBeta is the result of account/rateLimits/read of the account "account-beta".
	rateLimitsBeta  = `{"accountId":"account-beta","rateLimits":{"planType":"pro"}}`
	rateLimitsGamma = `{"accountId":"account-gamma","rateLimits":{"planType":"pro"}}`
)

func TestParseClaudeAuthStatus(t *testing.T) {
	maxStatus := fixture(t, "claude-auth-status-max.json")
	for _, tc := range []struct {
		name    string
		raw     []byte
		want    string
		wantErr bool
	}{
		{name: "max", raw: maxStatus, want: testEmail},
		{name: "text before the object", raw: append([]byte("Checking the login...\n"), maxStatus...), want: testEmail},
		{name: "signed out", raw: fixture(t, "claude-auth-status-signed-out.json")},
		{name: "no email", raw: fixture(t, "claude-auth-status-no-email.json")},
		{name: "not an address", raw: []byte(`{"loggedIn": true, "email": "not an address"}`)},
		{name: "a space inside", raw: []byte(`{"loggedIn": true, "email": "a b@example.com"}`)},
		{name: "padded", raw: []byte(`{"loggedIn": true, "email": "  alice@example.com "}`), want: testEmail},
		{name: "signed out with an email", raw: []byte(`{"loggedIn": false, "email": "alice@example.com"}`)},
		{name: "text", raw: []byte("Logged in"), wantErr: true},
		{name: "empty", raw: nil, wantErr: true},
		{name: "no loggedIn", raw: []byte(`{"email":"alice@example.com"}`), wantErr: true},
		{name: "a broken object", raw: []byte(`{"loggedIn": tru`), wantErr: true},
		{name: "an email that is not text", raw: []byte(`{"loggedIn": true, "email": 5}`), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseClaudeAuthStatus(tc.raw)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Errorf("parseClaudeAuthStatus = %q, %v; want %q, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestParseCodexAccount(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     []byte
		want    string
		wantErr bool
	}{
		{name: "chatgpt", raw: fixture(t, "codex-account-chatgpt.json"), want: testEmail},
		{name: "null account", raw: []byte(`{"account":null}`)},
		{name: "no account", raw: []byte(`{}`)},
		{name: "api key login", raw: []byte(`{"account":{"type":"apiKey"}}`)},
		{name: "invalid email", raw: []byte(`{"account":{"type":"chatgpt","email":"a@b@example.com"}}`)},
		{name: "padded", raw: []byte(`{"account":{"type":"chatgpt","email":" alice@example.com\n"}}`), want: testEmail},
		{name: "text", raw: []byte("nope"), wantErr: true},
		{name: "null", raw: []byte("null"), wantErr: true},
		{name: "empty", raw: nil, wantErr: true},
		{name: "an email that is not text", raw: []byte(`{"account":{"email":5}}`), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCodexAccount(tc.raw)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Errorf("parseCodexAccount = %q, %v; want %q, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// appServerRecord is what a pipe app-server received.
type appServerRecord struct {
	mu      sync.Mutex
	methods []string
	params  map[int]string
}

func (r *appServerRecord) list() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.methods, ",")
}

func (r *appServerRecord) paramsOf(id int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.params[id]
}

// pipeAppServer serves one app-server on pipes. answer is called for each request with an id, in the order the
// client sent them, and writes the server's lines. The streams close when the test ends.
func pipeAppServer(t *testing.T, answer func(id int, w io.Writer)) (io.Writer, io.Reader, *appServerRecord) {
	t.Helper()
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	record := &appServerRecord{params: map[int]string{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(serverIn)
		for scanner.Scan() {
			var req struct {
				ID     int             `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(scanner.Bytes(), &req) != nil {
				continue
			}
			record.mu.Lock()
			record.methods = append(record.methods, req.Method)
			record.params[req.ID] = string(req.Params)
			record.mu.Unlock()
			if req.ID != 0 {
				answer(req.ID, serverOut)
			}
		}
	}()
	t.Cleanup(func() {
		_ = clientOut.Close()
		_ = serverOut.Close()
		_ = serverIn.Close()
		_ = clientIn.Close()
		<-done
	})
	return clientOut, clientIn, record
}

// line writes one JSON line of the server's, with each %s replaced by an argument.
func line(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format+"\n", args...)
}

func shortGrace(t *testing.T, d time.Duration) {
	t.Helper()
	old := accountReadGrace
	accountReadGrace = d
	t.Cleanup(func() { accountReadGrace = old })
}

func TestExchangeReadsAnswersEveryRead(t *testing.T) {
	reads := []appRead{
		{Method: "account/rateLimits/read"},
		{Method: "account/read", Params: map[string]any{"refreshToken": false}},
	}
	rateLimits, account := `{"rateLimits":{"planType":"pro"}}`, `{"account":{"type":"chatgpt","email":"alice@example.com"}}`

	t.Run("id 3 is answered before id 2", func(t *testing.T) {
		clientOut, clientIn, record := pipeAppServer(t, func(id int, w io.Writer) {
			switch id {
			case 1:
				line(w, `{"id":1,"result":{}}`)
			case 3:
				line(w, `{"method":"account/updated","params":{}}`)
				line(w, `{"id":3,"result":%s}`, account)
				line(w, `{"id":2,"result":%s}`, rateLimits)
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		answers, err := exchangeReads(ctx, clientOut, clientIn, reads...)
		if err != nil || len(answers) != 2 {
			t.Fatalf("answers = %+v, %v", answers, err)
		}
		if string(answers[0].Result) != rateLimits || string(answers[1].Result) != account || answers[0].Err != nil || answers[1].Err != nil {
			t.Errorf("answers = %+v", answers)
		}
		if got := record.list(); got != "initialize,initialized,account/rateLimits/read,account/read" {
			t.Errorf("the client sent %s", got)
		}
		if got := record.paramsOf(3); got != `{"refreshToken":false}` {
			t.Errorf("id 3 params = %s", got)
		}
		if got := record.paramsOf(2); got != "" {
			t.Errorf("id 2 params = %q, want none", got)
		}
	})

	t.Run("a refused second read is its answer's error", func(t *testing.T) {
		clientOut, clientIn, _ := pipeAppServer(t, func(id int, w io.Writer) {
			switch id {
			case 2:
				line(w, `{"id":2,"result":%s}`, rateLimits)
			case 3:
				line(w, `{"id":3,"error":{"code":-32601,"message":"no such method"}}`)
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		answers, err := exchangeReads(ctx, clientOut, clientIn, reads...)
		if err != nil {
			t.Fatal(err)
		}
		if answers[0].Err != nil || string(answers[0].Result) != rateLimits {
			t.Errorf("answers[0] = %+v", answers[0])
		}
		if answers[1].Err == nil || !strings.Contains(answers[1].Err.Error(), "no such method") || answers[1].Result != nil {
			t.Errorf("answers[1] = %+v", answers[1])
		}
	})

	t.Run("a second read that is never answered waits the grace and no longer", func(t *testing.T) {
		shortGrace(t, 50*time.Millisecond)
		clientOut, clientIn, _ := pipeAppServer(t, func(id int, w io.Writer) {
			if id == 2 {
				line(w, `{"id":2,"result":%s}`, rateLimits)
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		start := time.Now()
		answers, err := exchangeReads(ctx, clientOut, clientIn, reads...)
		if err != nil {
			t.Fatal(err)
		}
		if answers[0].Err != nil || answers[1].Err == nil || !strings.Contains(answers[1].Err.Error(), "account/read") {
			t.Errorf("answers = %+v", answers)
		}
		if took := time.Since(start); took > time.Second {
			t.Errorf("the call took %v with a grace of 50 ms", took)
		}
	})

	t.Run("a stream that closes after the first answer ends the wait", func(t *testing.T) {
		in, out := io.Pipe()
		go func() { _, _ = io.Copy(io.Discard, in) }()
		defer in.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		answers, err := exchangeReads(ctx, out, strings.NewReader(`{"id":2,"result":{}}`+"\n"), reads...)
		if err != nil || answers[0].Err != nil || answers[1].Err == nil {
			t.Errorf("answers = %+v, %v", answers, err)
		}
	})

	t.Run("a server that answers nothing ends with the context", func(t *testing.T) {
		clientOut, clientIn, _ := pipeAppServer(t, func(int, io.Writer) {})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		answers, err := exchangeReads(ctx, clientOut, clientIn, reads...)
		if answers != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("answers = %+v, err = %v", answers, err)
		}
	})

	t.Run("a closed stream before the first answer is an error", func(t *testing.T) {
		in, out := io.Pipe()
		go func() { _, _ = io.Copy(io.Discard, in) }()
		defer in.Close()
		if answers, err := exchangeReads(context.Background(), out, strings.NewReader(""), reads...); answers != nil || err == nil {
			t.Errorf("answers = %+v, err = %v", answers, err)
		}
	})
}

// writeScript writes an executable shell script into a temporary directory and returns its path.
func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-cli")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// readPID waits for a fake CLI to write its process ID to the file.
func readPID(t *testing.T, file string) int {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(file); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
				return pid
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the fake CLI never wrote its process ID")
	return 0
}

// waitGone fails the test unless the process ends within the limit.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running", pid)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTheSubscriptionAppServerAnswersAndIsKilled(t *testing.T) {
	t.Run("an account read that is never answered", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		env := []string{"PIDFILE=" + pidFile}
		shortGrace(t, 50*time.Millisecond)
		command := writeScript(t, `echo $$ > "$PIDFILE"
while read line; do
  case "$line" in
    *'"id":1,'*) echo '{"id":1,"result":{"userAgent":"codex"}}' ;;
    *'"id":2,'*) echo '{"id":2,"result":`+rateLimitsBeta+`}' ;;
  esac
done
`)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		answers, err := callSubscriptionAppServer(ctx, command, env)
		if err != nil {
			t.Fatal(err)
		}
		if string(answers.RateLimits) != rateLimitsBeta || answers.AccountErr == nil || answers.Account != nil {
			t.Errorf("answers = %+v", answers)
		}
		waitGone(t, readPID(t, pidFile))
	})

	t.Run("both reads answered", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		env := []string{"PIDFILE=" + pidFile}
		command := writeScript(t, `echo $$ > "$PIDFILE"
while read line; do
  case "$line" in
    *'"id":1,'*) echo '{"id":1,"result":{"userAgent":"codex"}}' ;;
    *'"id":2,'*) echo '{"id":2,"result":`+rateLimitsBeta+`}' ;;
    *'"id":3,'*) echo '{"id":3,"result":{"account":{"type":"chatgpt","email":"alice@example.com"}}}' ;;
  esac
done
`)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		answers, err := callSubscriptionAppServer(ctx, command, env)
		if err != nil || answers.AccountErr != nil {
			t.Fatalf("answers = %+v, %v", answers, err)
		}
		if email, err := parseCodexAccount(answers.Account); err != nil || email != testEmail {
			t.Errorf("email = %q, %v", email, err)
		}
		waitGone(t, readPID(t, pidFile))
	})

	t.Run("a server that answers nothing", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		command := writeScript(t, `echo $$ > "$PIDFILE"
while read line; do :; done
`)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := callSubscriptionAppServer(ctx, command, []string{"PIDFILE=" + pidFile})
			result <- err
		}()
		pid := readPID(t, pidFile)
		cancel()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("err = %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the call did not end with its context")
		}
		waitGone(t, pid)
	})
}

func TestClaudeAuthStatusRunIsBoundedAndKilled(t *testing.T) {
	path := os.Getenv("PATH")
	t.Run("a command that never ends", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		command := writeScript(t, `echo $$ > "$PIDFILE"
exec sleep 30
`)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := runClaudeAuthStatus(ctx, command, []string{"PATH=" + path, "PIDFILE=" + pidFile})
			result <- err
		}()
		pid := readPID(t, pidFile)
		cancel()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("err = %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the run did not end with its context")
		}
		waitGone(t, pid)
	})

	t.Run("a signed-out status with a non-zero exit", func(t *testing.T) {
		dir := t.TempDir()
		status := filepath.Join(dir, "status.json")
		if err := os.WriteFile(status, fixture(t, "claude-auth-status-signed-out.json"), 0o600); err != nil {
			t.Fatal(err)
		}
		command := writeScript(t, `if [ "$1 $2 $3" != "auth status --json" ]; then exit 3; fi
cat "$STATUS"
exit 1
`)
		out, err := runClaudeAuthStatus(context.Background(), command, []string{"PATH=" + path, "STATUS=" + status})
		if err != nil {
			t.Fatalf("a non-zero exit is not an error: %v", err)
		}
		if email, err := parseClaudeAuthStatus(out); err != nil || email != "" {
			t.Errorf("email = %q, %v", email, err)
		}
	})

	t.Run("a command that prints a lot", func(t *testing.T) {
		command := writeScript(t, `head -c 1048576 /dev/zero
`)
		out, err := runClaudeAuthStatus(context.Background(), command, []string{"PATH=" + path})
		if err != nil || len(out) != statusOutputLimit {
			t.Errorf("kept %d bytes, %v; want %d", len(out), err, statusOutputLimit)
		}
	})

	t.Run("a command that is not there", func(t *testing.T) {
		if _, err := runClaudeAuthStatus(context.Background(), filepath.Join(t.TempDir(), "claude"), nil); err == nil {
			t.Error("starting a missing command succeeded")
		}
	})
}

// emailRig is a rig whose detection runs on hooks: no real claude or codex runs, and the agents' environment is
// the test's home.
type emailRig struct {
	*rig
	logs     *bytes.Buffer
	claude   claudeHook
	codex    codexHook
	secret   string
	credPath string
}

type claudeHook struct {
	calls  atomic.Int32
	mu     sync.Mutex
	status []byte
	err    error
}

func (h *claudeHook) set(status []byte, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status, h.err = status, err
}

func (h *claudeHook) run(context.Context, []string) ([]byte, error) {
	h.calls.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.status, h.err
}

type codexHook struct {
	calls   atomic.Int32
	mu      sync.Mutex
	answers codexAnswers
	err     error
}

func (h *codexHook) set(answers codexAnswers, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answers, h.err = answers, err
}

func (h *codexHook) run(context.Context, []string) (codexAnswers, error) {
	h.calls.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.answers, h.err
}

func newEmailRig(t *testing.T) *emailRig {
	t.Helper()
	home := t.TempDir()
	logs := &bytes.Buffer{}
	r := newRig(t, func(o *Options) {
		o.Home = home
		o.Env = func(context.Context) ([]string, error) { return []string{"HOME=" + home}, nil }
	})
	r.host.logger = slog.New(slog.NewTextHandler(&lockedWriter{w: logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e := &emailRig{rig: r, logs: logs, secret: strings.Repeat("ab", 32)}
	e.claude.set(fixture(t, "claude-auth-status-max.json"), nil)
	e.codex.set(codexAnswers{}, errors.New("no session"))
	r.c.subscriptions.claudeStatus = e.claude.run
	r.c.subscriptions.codexSession = e.codex.run
	if err := r.c.Apply(context.Background(), protocol.DesiredState{SubscriptionHMACSecret: e.secret}); err != nil {
		t.Fatal(err)
	}
	return e
}

// lockedWriter serializes writes to a buffer that two goroutines of a test share.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// signInClaude writes the metadata of a Claude sign-in for account under the test's home.
func (e *emailRig) signInClaude(t *testing.T, account string) {
	t.Helper()
	dir := filepath.Join(e.home, ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	e.credPath = filepath.Join(dir, ".credentials.json")
	data := `{"claudeAiOauth":{"accountUuid":"` + account + `","organizationUuid":"00000000-0000-0000-0000-000000000001","subscriptionType":"max"}}`
	if err := os.WriteFile(e.credPath, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e *emailRig) poll() { e.c.pollSubscriptions(context.Background()) }

// reports returns the usage.subscription events of a provider, in order.
func (e *emailRig) reports(t *testing.T, provider string) []protocol.UsageSubscription {
	t.Helper()
	var out []protocol.UsageSubscription
	for _, ev := range e.host.ofType(protocol.EventUsageSubscription) {
		s, ok := ev.Data.(protocol.UsageSubscription)
		if !ok {
			t.Fatalf("event data is %T", ev.Data)
		}
		if err := s.Validate(); err != nil {
			t.Errorf("%+v does not validate: %v", s, err)
		}
		if s.Provider == provider {
			out = append(out, s)
		}
	}
	return out
}

func TestDetectionReportsTheAccountEmail(t *testing.T) {
	e := newEmailRig(t)
	e.signInClaude(t, "account-alpha")
	e.codex.set(codexAnswers{RateLimits: json.RawMessage(rateLimitsBeta), Account: fixture(t, "codex-account-chatgpt.json")}, nil)
	e.poll()

	claude, codex := e.reports(t, protocol.ProviderClaude), e.reports(t, protocol.ProviderCodex)
	if len(claude) != 1 || len(codex) != 1 {
		t.Fatalf("reports: claude %+v, codex %+v", claude, codex)
	}
	for _, s := range []protocol.UsageSubscription{claude[0], codex[0]} {
		if s.Email != testEmail || s.SubscriptionKey == "" || s.PlanType == "" {
			t.Errorf("report = %+v, want the email with its key and plan", s)
		}
	}
	if claude[0].SubscriptionKey == codex[0].SubscriptionKey {
		t.Error("the providers share a key")
	}
	// A second pass with the same answers reports nothing new.
	e.poll()
	if got := len(e.host.ofType(protocol.EventUsageSubscription)); got != 2 {
		t.Errorf("%d reports after a second pass, want 2", got)
	}
	if strings.Contains(e.logs.String(), testEmail) || strings.Contains(e.logs.String(), "example.com") {
		t.Errorf("the log holds the email:\n%s", e.logs.String())
	}
	// Usage carries the key and the plan, never the email.
	tagged := e.c.TagUsage(daemon.EventSpec{Data: protocol.UsageSession{Provider: protocol.ProviderClaude}})
	if raw, _ := json.Marshal(tagged.Data); strings.Contains(string(raw), "@") {
		t.Errorf("usage carries the email: %s", raw)
	}
}

func TestDetectionLogsNoAccountOnFailure(t *testing.T) {
	e := newEmailRig(t)
	e.signInClaude(t, "account-alpha")
	e.claude.set([]byte("Logged in as alice@example.com"), nil)
	e.codex.set(codexAnswers{RateLimits: json.RawMessage(rateLimitsBeta), AccountErr: errors.New("the app-server refused the read: alice@example.com")}, nil)
	e.poll()
	e.claude.set(nil, errors.New("exec: start"))
	e.c.WakeSubscriptions()
	e.poll()
	if !strings.Contains(e.logs.String(), "the Claude account status was not what atcd reads") ||
		!strings.Contains(e.logs.String(), "the Claude account lookup failed") ||
		!strings.Contains(e.logs.String(), "the Codex account read failed") {
		t.Errorf("the failures were not logged:\n%s", e.logs.String())
	}
	if strings.Contains(e.logs.String(), "alice") {
		t.Errorf("the log holds the account:\n%s", e.logs.String())
	}
}

func TestClaudeIdentityFollowsLiveSignIn(t *testing.T) {
	for _, credentials := range []bool{false, true} {
		t.Run(fmt.Sprint("credentials=", credentials), func(t *testing.T) {
			e := newEmailRig(t)
			const org = "00000000-0000-0000-0000-000000000001"
			if credentials {
				e.signInClaude(t, "account-alpha")
			} else {
				data := `{"oauthAccount":{"accountUuid":"account-alpha","organizationUuid":"` + org + `"}}`
				if err := os.WriteFile(filepath.Join(e.home, ".claude.json"), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			e.clock.Advance(10 * time.Minute)
			e.poll()
			first := e.c.subscription(protocol.ProviderClaude)
			want := subscriptionFingerprint(e.secret, protocol.ProviderClaude, "account-alpha", org, "")
			if first.SubscriptionKey != want.SubscriptionKey || first.Email != testEmail {
				t.Fatalf("matching identity: %+v", first)
			}
			e.claude.set([]byte(`{"loggedIn":true,"orgId":"org-beta","email":"bob@example.com","subscriptionType":"max"}`), nil)
			e.clock.Advance(10 * time.Minute)
			e.poll()
			switched := e.c.subscription(protocol.ProviderClaude)
			if switched.SubscriptionKey == first.SubscriptionKey || switched.Email != "bob@example.com" {
				t.Fatalf("switch: %+v", switched)
			}
			e.clock.Advance(10 * time.Minute)
			e.poll()
			if strings.Count(e.logs.String(), "Claude live organization differs") != 1 {
				t.Fatal("mismatch must log once")
			}
			for _, private := range []string{"org-beta", "bob@example.com", "account-alpha", testEmail} {
				if strings.Contains(e.logs.String(), private) {
					t.Fatal("private metadata in logs")
				}
			}
			e.claude.set(nil, errors.New("unavailable"))
			e.clock.Advance(10 * time.Minute)
			e.poll()
			fallback := e.c.subscription(protocol.ProviderClaude)
			if fallback.SubscriptionKey != first.SubscriptionKey || fallback.Email != "" {
				t.Fatalf("fallback: %+v", fallback)
			}
			e.claude.set([]byte(`{"loggedIn":false}`), nil)
			e.clock.Advance(10 * time.Minute)
			e.poll()
			if e.c.subscription(protocol.ProviderClaude).SubscriptionKey != "" {
				t.Fatal("signed out identity retained")
			}
		})
	}
}

func TestACodexAccountReadFailureKeepsTheEmail(t *testing.T) {
	e := newEmailRig(t)
	reports := func() []protocol.UsageSubscription { return e.reports(t, protocol.ProviderCodex) }
	answers := func(limits string, account []byte, accountErr error) {
		e.codex.set(codexAnswers{RateLimits: json.RawMessage(limits), Account: account, AccountErr: accountErr}, nil)
	}

	answers(rateLimitsBeta, fixture(t, "codex-account-chatgpt.json"), nil)
	e.poll()
	if got := reports(); len(got) != 1 || got[0].Email != testEmail {
		t.Fatalf("reports = %+v", got)
	}
	key := reports()[0].SubscriptionKey

	// A refused read changes nothing.
	answers(rateLimitsBeta, nil, errors.New("the app-server refused the read"))
	e.poll()
	if got := reports(); len(got) != 1 {
		t.Fatalf("a failed read reported %+v", got)
	}
	// So does an answer that is not an account.
	answers(rateLimitsBeta, []byte("nope"), nil)
	e.poll()
	if got := reports(); len(got) != 1 {
		t.Fatalf("an unreadable account reported %+v", got)
	}

	// An answer without an account says there is no email.
	answers(rateLimitsBeta, []byte(`{"account":null}`), nil)
	e.poll()
	if got := reports(); len(got) != 2 || got[1].Email != "" || got[1].SubscriptionKey != key {
		t.Fatalf("reports = %+v", got)
	}

	// Another account is another key, and a failure there reports no email.
	answers(rateLimitsBeta, fixture(t, "codex-account-chatgpt.json"), nil)
	e.poll()
	answers(rateLimitsGamma, nil, errors.New("the app-server did not answer account/read"))
	e.poll()
	got := reports()
	if len(got) != 4 || got[3].Email != "" || got[3].SubscriptionKey == key || got[2].Email != testEmail {
		t.Fatalf("reports = %+v", got)
	}
}

func TestClaudeIdentityLookupCadence(t *testing.T) {
	e := newEmailRig(t)
	e.signInClaude(t, "account-alpha")
	e.poll()
	calls := func(want int32) {
		t.Helper()
		if got := e.claude.calls.Load(); got != want {
			t.Fatalf("calls = %d, want %d", got, want)
		}
	}
	calls(1)
	e.clock.Advance(5*time.Minute - time.Millisecond)
	e.poll()
	calls(1)
	e.clock.Advance(time.Millisecond)
	e.poll()
	calls(2)
	e.c.WakeSubscriptions()
	e.poll()
	calls(3)
	e.signInClaude(t, "account-beta")
	e.poll()
	calls(4)
	e.claude.set(nil, errors.New("unavailable"))
	e.c.WakeSubscriptions()
	e.poll()
	calls(5)
	if e.c.subscription(protocol.ProviderClaude).Email != "" {
		t.Fatal("failed lookup retained email")
	}
	e.clock.Advance(10*time.Minute - time.Millisecond)
	e.poll()
	calls(5)
	e.clock.Advance(time.Millisecond)
	e.poll()
	calls(6)
	e.claude.set(fixture(t, "claude-auth-status-max.json"), nil)
	e.c.WakeSubscriptions()
	e.poll()
	calls(7)
}
