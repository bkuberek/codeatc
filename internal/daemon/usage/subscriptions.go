package usage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/toolpath"
)

// subscriptionDetector retains keyed digests and the signed-in accounts' emails. Raw metadata is scoped to a single
// read.
type subscriptionDetector struct {
	mu      sync.RWMutex
	secret  string
	current map[string]protocol.UsageSubscription
	wake    chan struct{}
	since   map[string]int64
	emails  map[string]emailLookup // by provider
	refresh bool                   // the next Claude lookup runs whatever its age (set by WakeSubscriptions)

	// Test hooks: nil runs the real CLI.
	claudeStatus func(ctx context.Context, env []string) ([]byte, error)
	codexSession func(ctx context.Context, env []string) (codexAnswers, error)
}

func newSubscriptionDetector() *subscriptionDetector {
	return &subscriptionDetector{
		current: map[string]protocol.UsageSubscription{}, wake: make(chan struct{}, 1), since: map[string]int64{},
		emails: map[string]emailLookup{},
	}
}

// emailLookup is the last answer about the signed-in account's email for one subscription key.
type emailLookup struct {
	key     string
	email   string
	checked time.Time // the last lookup that answered; zero when none did
	failed  time.Time // the last lookup that failed; zero when none did
}

// remember records a lookup for provider and key at now and returns the email to report. An answer replaces the
// entry. A failure keeps the entry's email when the key is the same, and otherwise reports "".
func (d *subscriptionDetector) remember(provider, key, email string, err error, now time.Time) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err == nil {
		d.emails[provider] = emailLookup{key: key, email: email, checked: now}
		return email
	}
	last, ok := d.emails[provider]
	if !ok || last.key != key {
		last = emailLookup{key: key}
	}
	last.failed = now
	d.emails[provider] = last
	return last.email
}

// Apply receives the secret through authenticated desired state; nothing is persisted.
func (c *Collector) Apply(_ context.Context, d protocol.DesiredState) error {
	if d.Unchanged {
		return nil
	}
	if err := protocol.ValidateSubscription(d.SubscriptionHMACSecret, ""); err != nil {
		return err
	}
	c.subscriptions.mu.Lock()
	changed := c.subscriptions.secret != d.SubscriptionHMACSecret
	c.subscriptions.secret = d.SubscriptionHMACSecret
	if changed {
		c.subscriptions.current = map[string]protocol.UsageSubscription{}
		c.subscriptions.since = map[string]int64{}
		// Every key changes with the secret, so no lookup stands for the new ones.
		c.subscriptions.emails = map[string]emailLookup{}
	}
	c.subscriptions.mu.Unlock()
	if changed {
		select {
		case c.subscriptions.wake <- struct{}{}:
		default:
		}
	}
	return nil
}

// WakeSubscriptions runs subscription detection now, after a provider sign-in changed an account (terminal.md,
// "Provider sign-in"), and has it look up the Claude account's email again whatever the age of the last answer. A
// wake already pending stands for this one.
func (c *Collector) WakeSubscriptions() {
	c.subscriptions.mu.Lock()
	c.subscriptions.refresh = true
	c.subscriptions.mu.Unlock()
	select {
	case c.subscriptions.wake <- struct{}{}:
	default:
	}
}

func subscriptionFingerprint(secret, provider, account, org, plan string) protocol.UsageSubscription {
	result := protocol.UsageSubscription{Provider: provider}
	if protocol.ValidSubscriptionPlan(plan) {
		result.PlanType = plan
	}
	key, err := hex.DecodeString(secret)
	if err != nil || len(key) != 32 || strings.TrimSpace(account) == "" {
		return result
	}
	payload, _ := json.Marshal([]string{"codeatc-subscription-v1", provider, account, org})
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(payload)
	result.SubscriptionKey = hex.EncodeToString(mac.Sum(nil))
	return result
}

// readClaudeSubscription decodes only metadata; credential fields are never inspected or returned. It reads them
// where the agents' environment env puts them: under CLAUDE_CONFIG_DIR when it is set, else ~/.claude and
// ~/.claude.json.
func readClaudeSubscription(home string, env []string, secret string) protocol.UsageSubscription {
	type metadata struct {
		Account      string `json:"accountUuid"`
		Organization string `json:"organizationUuid"`
		Plan         string `json:"subscriptionType"`
	}
	var credentials struct {
		OAuth metadata `json:"claudeAiOauth"`
	}
	var config struct {
		OAuth metadata `json:"oauthAccount"`
	}
	if !readMetadata(filepath.Join(agentenv.ClaudeRoot(env, home), ".credentials.json"), &credentials) {
		credentials.OAuth = metadata{}
	}
	if !readMetadata(agentenv.ClaudeConfigFile(env, home), &config) {
		config.OAuth = metadata{}
	}
	m := credentials.OAuth
	if m.Account == "" {
		m.Account, m.Organization = config.OAuth.Account, config.OAuth.Organization
	}
	return subscriptionFingerprint(secret, protocol.ProviderClaude, m.Account, m.Organization, m.Plan)
}

func readMetadata(path string, dst any) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	return json.NewDecoder(io.LimitReader(f, 4<<20)).Decode(dst) == nil
}

// parseCodexSubscription uses the account attached to this exact rate-limit response.
func parseCodexSubscription(raw []byte, secret string) protocol.UsageSubscription {
	var response struct {
		AccountID string `json:"accountId"`
		Limits    struct {
			Plan string `json:"planType"`
		} `json:"rateLimits"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return protocol.UsageSubscription{Provider: protocol.ProviderCodex}
	}
	return subscriptionFingerprint(secret, protocol.ProviderCodex, response.AccountID, "", response.Limits.Plan)
}

func (c *Collector) subscription(provider string) protocol.UsageSubscription {
	c.subscriptions.mu.RLock()
	defer c.subscriptions.mu.RUnlock()
	return c.subscriptions.current[provider]
}

func (c *Collector) runSubscriptions(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		c.pollSubscriptions(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-c.subscriptions.wake:
		}
	}
}

func (c *Collector) pollSubscriptions(ctx context.Context) {
	c.subscriptions.mu.RLock()
	secret := c.subscriptions.secret
	c.subscriptions.mu.RUnlock()
	if secret == "" {
		return
	}
	env, err := c.opts.Env(ctx)
	if err != nil {
		// A refused env file detects nothing rather than reading another credential root than the agents'. The error
		// names the file's mode, never a value.
		// The machine's env_refused warning says so in the heartbeat; the log line is for whoever reads atcd's log.
		c.log().Debug("subscription detection waits for the env file", "error", err)
		return
	}
	claude := readClaudeSubscription(c.opts.Home, env, secret)
	if claude.SubscriptionKey != "" {
		claude.Email = c.claudeEmail(ctx, claude.SubscriptionKey, env)
	}
	readings := []protocol.UsageSubscription{claude}
	var codexReadings []Reading
	codex := protocol.UsageSubscription{Provider: protocol.ProviderCodex}
	command, _ := toolpath.Look(daemon.ToolDirs(c.opts.Home), "codex")
	if session := c.subscriptions.codexSession; session != nil || command != "" {
		probeCtx, cancel := context.WithTimeout(ctx, codexProbeTimeout)
		var answers codexAnswers
		var err error
		if session != nil {
			answers, err = session(probeCtx, env)
		} else {
			answers, err = callSubscriptionAppServer(probeCtx, command, env)
		}
		cancel()
		if err == nil {
			codex = parseCodexSubscription(answers.RateLimits, secret)
			windows, _ := ParseCodexRateLimits(answers.RateLimits)
			for _, window := range windows {
				codexReadings = append(codexReadings, Reading{Window: window, ObservedAt: c.now().UnixMilli()})
			}
			if codex.SubscriptionKey != "" {
				email, err := "", answers.AccountErr
				if err == nil {
					email, err = parseCodexAccount(answers.Account)
				}
				if err != nil {
					// The message of a refused read and the result are the account's: neither is logged.
					c.log().Debug("the Codex account read failed")
				}
				codex.Email = c.subscriptions.remember(protocol.ProviderCodex, codex.SubscriptionKey, email, err, c.now())
			}
		}
	}
	readings = append(readings, codex)
	for _, reading := range readings {
		c.subscriptions.mu.Lock()
		if c.subscriptions.secret != secret {
			c.subscriptions.mu.Unlock()
			return
		}
		prev, exists := c.subscriptions.current[reading.Provider]
		c.subscriptions.current[reading.Provider] = reading
		if !exists || prev.SubscriptionKey != reading.SubscriptionKey {
			c.subscriptions.since[reading.Provider] = c.now().UnixMilli()
		}
		c.subscriptions.mu.Unlock()
		if exists && prev == reading {
			continue
		}
		if h := c.host.Load(); h != nil {
			// Emit only safe typed metadata; provider errors and stdout never enter logs.
			if _, err := (*h).Emit(ctx, daemon.EventSpec{Type: protocol.EventUsageSubscription, Data: reading}); err != nil {
				c.subscriptions.mu.Lock()
				delete(c.subscriptions.current, reading.Provider)
				c.subscriptions.mu.Unlock()
			}
		}
	}
	for i := range codexReadings {
		codexReadings[i].Window.SubscriptionKey = codex.SubscriptionKey
	}
	c.emitWindows(ctx, c.limits.due(codexReadings, c.now()))
}

// codexAnswers is what detection's stdio app-server session answered.
type codexAnswers struct {
	RateLimits json.RawMessage // result of account/rateLimits/read
	Account    json.RawMessage // result of account/read; nil when AccountErr is set
	AccountErr error           // account/read was refused or not answered in time
}

// callSubscriptionAppServer runs one stdio app-server session and reads the account's rate limits and the account
// in it. The process ends on every path. A refused or unanswered rate-limit read is an error of the call; an
// account read that is, is AccountErr.
func callSubscriptionAppServer(ctx context.Context, command string, env []string) (codexAnswers, error) {
	cmd := exec.CommandContext(ctx, command, "app-server", "--listen", "stdio://")
	cmd.Env = env
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return codexAnswers{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return codexAnswers{}, err
	}
	// Never capture stderr: it can contain provider metadata.
	if err := cmd.Start(); err != nil {
		return codexAnswers{}, err
	}
	defer func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	answers, err := exchangeReads(ctx, stdin, stdout,
		appRead{Method: "account/rateLimits/read"},
		appRead{Method: "account/read", Params: map[string]any{"refreshToken": false}})
	if err != nil {
		return codexAnswers{}, err
	}
	if answers[0].Err != nil {
		return codexAnswers{}, answers[0].Err
	}
	return codexAnswers{RateLimits: answers[0].Result, Account: answers[1].Result, AccountErr: answers[1].Err}, nil
}

// parseCodexAccount reads the result of account/read: {"account": {"type": ..., "email": ...}} or {"account": null}.
// It returns the trimmed email when it is ValidSubscriptionEmail, "" for a null account, an account without an
// email (an API-key login) or an invalid one, and an error when raw is not that JSON object.
func parseCodexAccount(raw []byte) (string, error) {
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return "", errors.New("the account is not a JSON object")
	}
	var response struct {
		Account *struct {
			Email string `json:"email"`
		} `json:"account"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", errors.New("the account is not what atcd reads")
	}
	if response.Account == nil {
		return "", nil
	}
	return validEmail(response.Account.Email), nil
}

// validEmail returns the trimmed email when a provider CLI's report of it is acceptable, and "" otherwise.
func validEmail(email string) string {
	email = strings.TrimSpace(email)
	if protocol.ValidSubscriptionEmail(email) {
		return email
	}
	return ""
}

// claudeEmailEvery is how long an answered Claude email lookup stands for the same subscription key.
const claudeEmailEvery = time.Hour

// claudeEmailRetry is the least time from a failed Claude email lookup to the next.
const claudeEmailRetry = 10 * time.Minute

// claudeStatusTimeout bounds one run of `claude auth status --json`.
const claudeStatusTimeout = 10 * time.Second

// statusOutputLimit is the most of the command's standard output atcd keeps.
const statusOutputLimit = 64 << 10

// cappedBuffer keeps the first limit bytes written to it and discards the rest, reporting every write whole.
type cappedBuffer struct {
	limit int
	buf   bytes.Buffer
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// runClaudeAuthStatus runs `<command> auth status --json` in env, with no stdin and stderr discarded, and returns
// at most statusOutputLimit bytes of its standard output. A non-zero exit is not an error: the output decides.
// Starting the command, or ctx ending, is.
func runClaudeAuthStatus(ctx context.Context, command string, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, command, "auth", "status", "--json")
	cmd.Env = env
	cmd.WaitDelay = time.Second
	out := &cappedBuffer{limit: statusOutputLimit}
	cmd.Stdout = out
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) && !errors.Is(err, exec.ErrWaitDelay) {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

// parseClaudeAuthStatus reads the JSON that `claude auth status --json` prints. It decodes the first JSON object
// in raw (text before the first '{' is skipped) into {"loggedIn": bool, "email": string}. No object, a decode
// error, or a missing loggedIn is an error. loggedIn false is "". A trimmed email that is not
// ValidSubscriptionEmail is "".
func parseClaudeAuthStatus(raw []byte) (string, error) {
	start := bytes.IndexByte(raw, '{')
	if start < 0 {
		return "", errors.New("the status has no JSON object")
	}
	var status struct {
		LoggedIn *bool  `json:"loggedIn"`
		Email    string `json:"email"`
	}
	if err := json.NewDecoder(bytes.NewReader(raw[start:])).Decode(&status); err != nil {
		return "", errors.New("the status is not what atcd reads")
	}
	if status.LoggedIn == nil {
		return "", errors.New("the status does not say whether an account is logged in")
	}
	if !*status.LoggedIn {
		return "", nil
	}
	return validEmail(status.Email), nil
}

// claudeEmail returns the email to report with the Claude key, running the lookup when it is due: a new key, a
// wake, an hour after the last answer, or ten minutes after the last failure. Otherwise it returns the last one.
func (c *Collector) claudeEmail(ctx context.Context, key string, env []string) string {
	now := c.now()
	d := c.subscriptions
	d.mu.Lock()
	last, known := d.emails[protocol.ProviderClaude]
	failed := last.failed.After(last.checked)
	due := !known || last.key != key || d.refresh ||
		(failed && now.Sub(last.failed) >= claudeEmailRetry) ||
		(!failed && now.Sub(last.checked) >= claudeEmailEvery)
	if due {
		d.refresh = false
	}
	hook := d.claudeStatus
	d.mu.Unlock()
	if !due {
		return last.email
	}
	lookupCtx, cancel := context.WithTimeout(ctx, claudeStatusTimeout)
	defer cancel()
	email, err := "", error(nil)
	var raw []byte
	if hook != nil {
		raw, err = hook(lookupCtx, env)
	} else if command, _ := toolpath.Look(daemon.ToolDirs(c.opts.Home), "claude"); command == "" {
		err = errNoClaude
	} else {
		raw, err = runClaudeAuthStatus(lookupCtx, command, env)
	}
	switch {
	case errors.Is(err, errNoClaude):
		c.log().Debug("the Claude account lookup failed")
	case err != nil:
		// Only the error of starting the command or of the limit: neither holds the account.
		c.log().Debug("the Claude account lookup failed", "error", err)
	default:
		if email, err = parseClaudeAuthStatus(raw); err != nil {
			// The output is the account's; it is never logged.
			c.log().Debug("the Claude account status was not what atcd reads")
		}
	}
	return d.remember(protocol.ProviderClaude, key, email, err, c.now())
}

// errNoClaude is the failure of a lookup when there is no claude command to run.
var errNoClaude = errors.New("claude was not found")

// TagUsage adds the cached digest before journaling; a replay retains its original attribution.
func (c *Collector) TagUsage(event daemon.EventSpec) daemon.EventSpec {
	switch p := event.Data.(type) {
	case protocol.UsageSession:
		sub := c.subscription(p.Provider)
		p.SubscriptionKey, p.PlanType = sub.SubscriptionKey, sub.PlanType
		event.Data = p
	case protocol.UsageWindow:
		sub := c.subscription(p.Provider)
		c.subscriptions.mu.RLock()
		since := c.subscriptions.since[p.Provider]
		c.subscriptions.mu.RUnlock()
		// Rollouts and drop files can predate the current login. Do not attach old readings to a new account.
		if p.SubscriptionKey == "" && !event.At.IsZero() && event.At.UnixMilli() < since-time.Minute.Milliseconds() {
			sub = protocol.UsageSubscription{}
		}
		p.SubscriptionKey = sub.SubscriptionKey
		// Plans from rollouts can predate a login change; use the detected plan when available.
		if sub.PlanType != "" {
			p.PlanType = sub.PlanType
		}
		if !protocol.ValidSubscriptionPlan(p.PlanType) {
			p.PlanType = ""
		}
		event.Data = p
	}
	return event
}
