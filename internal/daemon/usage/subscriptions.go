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
	mu             sync.RWMutex
	secret         string
	current        map[string]protocol.UsageSubscription
	wake           chan struct{}
	since          map[string]int64
	first          map[string]int64       // when detection first answered for a provider since the secret came (epoch ms)
	emails         map[string]emailLookup // Codex's, by provider
	claude         claudeState
	mismatchLogged bool // the log line about a stale Claude file has been written
	refresh        bool // the next Claude lookup runs whatever its age (set by WakeSubscriptions)

	started       time.Time          // when the collector was made: windows are held at most detectionWait after it
	held          []daemon.EventSpec // usage.window and usage.session events waiting for their provider's first detection
	codexAnswered time.Time          // the last Codex read that answered; zero when none has
	codexWoken    bool               // a provider sign-in woke detection and no Codex read has run since
	stopping      bool               // Run is stopping: windows are journaled at once, and the held ones go out

	// Test hooks: nil runs the real CLI.
	claudeStatus func(ctx context.Context, env []string) ([]byte, error)
	codexSession func(ctx context.Context, env []string) (codexAnswers, error)
}

const (
	// detectionWait bounds how long after atcd starts a window reading or a session's counters wait for their
	// provider's first detection pass, so that they carry the login's key (metrics.md, "Subscription detection and
	// assignment"). After it, they are journaled at once, with whatever detection knows.
	detectionWait = 5 * time.Minute

	// maxHeldWindows bounds the readings and counters waiting for detection; past it, one is journaled at once.
	maxHeldWindows = 256

	// codexKeepFor is how long a failed Codex read keeps the last answer's detection.
	codexKeepFor = 10 * time.Minute
)

func newSubscriptionDetector(now time.Time) *subscriptionDetector {
	return &subscriptionDetector{
		current: map[string]protocol.UsageSubscription{}, wake: make(chan struct{}, 1), since: map[string]int64{},
		first: map[string]int64{}, emails: map[string]emailLookup{}, started: now,
	}
}

// pending says whether a usage event of provider waits for detection at now: atcd started less than
// detectionWait ago and has no secret yet, or no detection pass has reported the provider since the secret came.
// The caller holds d.mu.
func (d *subscriptionDetector) pending(provider string, now time.Time) bool {
	if now.Sub(d.started) >= detectionWait {
		return false
	}
	_, known := d.current[provider]
	return d.secret == "" || !known
}

// usageWindow returns the window reading an event carries, whether as the typed payload or, from session discovery,
// already encoded.
func usageWindow(event daemon.EventSpec) (protocol.UsageWindow, bool) {
	if event.Type != protocol.EventUsageWindow {
		return protocol.UsageWindow{}, false
	}
	switch data := event.Data.(type) {
	case protocol.UsageWindow:
		return data, true
	case json.RawMessage:
		var w protocol.UsageWindow
		if json.Unmarshal(data, &w) != nil {
			return protocol.UsageWindow{}, false
		}
		return w, true
	}
	return protocol.UsageWindow{}, false
}

// usageSession returns the counters a usage.session event carries, whether as the typed payload or, from session
// discovery, already encoded. Its provider is "" when the event names none.
func usageSession(event daemon.EventSpec) (protocol.UsageSession, bool) {
	if event.Type != protocol.EventUsageSession {
		return protocol.UsageSession{}, false
	}
	switch data := event.Data.(type) {
	case protocol.UsageSession:
		return data, true
	case json.RawMessage:
		var s protocol.UsageSession
		if json.Unmarshal(data, &s) != nil {
			return protocol.UsageSession{}, false
		}
		return s, true
	}
	return protocol.UsageSession{}, false
}

// usageKey returns the provider and the subscription key of a usage.window or usage.session event, and whether it is
// one with a provider.
func usageKey(event daemon.EventSpec) (provider, key string, ok bool) {
	if w, ok := usageWindow(event); ok {
		return w.Provider, w.SubscriptionKey, true
	}
	if s, ok := usageSession(event); ok && s.Provider != "" {
		return s.Provider, s.SubscriptionKey, true
	}
	return "", "", false
}

// HoldUsage keeps a usage.window or usage.session event out of the journal, and reports whether it did. It holds the
// event while its provider's detection is pending: releaseWindows journals it once detection has run, or
// detectionWait after atcd started. It discards a status line reading that predates the detection (staleReplay).
func (c *Collector) HoldUsage(event daemon.EventSpec) bool {
	provider, key, ok := usageKey(event)
	if !ok || key != "" {
		return false
	}
	d := c.subscriptions
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopping {
		return false
	}
	if len(d.held) >= maxHeldWindows || !d.pending(provider, c.now()) {
		return d.staleReplay(event)
	}
	d.held = append(d.held, event)
	return true
}

// staleReplay says whether event is a status line reading that atcd read again after a start, and that has no
// account to go to. The reader keeps no memory of what it reported across a restart, so it reads the newest reading
// of each window again, and one written more than a minute before the first detection can no longer be told from
// a reading of another login: it would go out unattributed, a second row beside the one the console has or dropped
// as too close to its neighbor. It is discarded when detection has a key. A reading that predates a later change of
// login is not one: this run has seen the change. The caller holds d.mu.
func (d *subscriptionDetector) staleReplay(event daemon.EventSpec) bool {
	w, ok := usageWindow(event)
	if !ok || w.Source != protocol.WindowSourceStatusline || event.At.IsZero() {
		return false
	}
	first, known := d.first[w.Provider]
	return known && d.current[w.Provider].SubscriptionKey != "" && event.At.UnixMilli() < first-time.Minute.Milliseconds()
}

// releaseWindows journals the held readings whose provider no longer waits, in the order they came. A reading whose
// Emit fails is logged and dropped, not held again: it would otherwise wait past detectionWait.
func (c *Collector) releaseWindows(ctx context.Context) { c.release(ctx, false) }

// releaseHeld journals every held reading, waiting or not, with whatever detection knows (none when no pass has
// run), and holds no reading after it. Run calls it on a graceful stop: a held reading lives only in memory, and its
// source (session discovery's offsets, for one) already counts it journaled.
func (c *Collector) releaseHeld(ctx context.Context) { c.release(ctx, true) }

func (c *Collector) release(ctx context.Context, stop bool) {
	h := c.host.Load()
	if h == nil {
		return
	}
	d := c.subscriptions
	now := c.now()
	d.mu.Lock()
	if stop {
		d.stopping = true
	}
	var ready, wait []daemon.EventSpec
	for _, event := range d.held {
		provider, _, _ := usageKey(event)
		if !stop && d.pending(provider, now) {
			wait = append(wait, event)
		} else {
			ready = append(ready, event)
		}
	}
	d.held = wait
	d.mu.Unlock()
	for _, event := range ready {
		if _, err := (*h).Emit(ctx, event); err != nil {
			c.log().Error("a held usage event was not journaled", "error", err)
		}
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
		c.subscriptions.first = map[string]int64{}
		// Every key changes with the secret, so no lookup stands for the new ones.
		c.subscriptions.emails = map[string]emailLookup{}
		c.subscriptions.claude = claudeState{}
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
// "Provider sign-in"), and has it ask the Claude CLI who is signed in again whatever the age of the last answer. The
// next Codex read that fails clears Codex detection instead of keeping it, since the account may have changed. A wake
// already pending stands for this one.
func (c *Collector) WakeSubscriptions() {
	c.subscriptions.mu.Lock()
	c.subscriptions.refresh = true
	c.subscriptions.codexWoken = true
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
	if strings.TrimSpace(account) != "" {
		result.SubscriptionKey = subscriptionDigest(secret, "codeatc-subscription-v1", provider, account, org)
	}
	return result
}

// subscriptionDigest returns the lowercase hexadecimal HMAC-SHA-256 of the UTF-8 JSON array of parts under the
// console's secret, or "" when the secret is not 32 bytes of hexadecimal.
func subscriptionDigest(secret string, parts ...string) string {
	key, err := hex.DecodeString(secret)
	if err != nil || len(key) != 32 {
		return ""
	}
	payload, _ := json.Marshal(parts)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// readClaudeFile decodes only metadata; credential fields are never inspected or returned. It reads them where the
// agents' environment env puts them: under CLAUDE_CONFIG_DIR when it is set, else ~/.claude and ~/.claude.json.
func readClaudeFile(home string, env []string, secret string) claudeFile {
	type metadata struct {
		Account      string `json:"accountUuid"`
		Organization string `json:"organizationUuid"`
		Plan         string `json:"subscriptionType"`
		Email        string `json:"emailAddress"`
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
	return claudeFile{
		subscription: subscriptionFingerprint(secret, protocol.ProviderClaude, m.Account, m.Organization, m.Plan),
		organization: m.Organization,
		email:        strings.ToLower(strings.TrimSpace(config.OAuth.Email)),
	}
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

// keepCodex says whether a failed Codex read leaves detection as it is: within codexKeepFor of the last read that
// answered or, before any has, of atcd's start. Past that, Codex detection is unavailable and reports no key.
func (c *Collector) keepCodex() bool {
	d := c.subscriptions
	d.mu.RLock()
	defer d.mu.RUnlock()
	since := d.codexAnswered
	if since.IsZero() {
		since = d.started
	}
	return c.now().Sub(since) < codexKeepFor
}

func (c *Collector) runSubscriptions(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		c.pollSubscriptions(ctx)
		c.releaseWindows(ctx)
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
	claude := c.liveClaudeSubscription(ctx, env, secret)
	readings := []protocol.UsageSubscription{claude}
	var codexReadings []Reading
	codex := protocol.UsageSubscription{Provider: protocol.ProviderCodex}
	skipCodex := false
	command, _ := toolpath.Look(daemon.ToolDirs(c.opts.Home), "codex")
	if session := c.subscriptions.codexSession; session != nil || command != "" {
		// A wake that comes during the read stands for the next pass.
		c.subscriptions.mu.Lock()
		woken := c.subscriptions.codexWoken
		c.subscriptions.codexWoken = false
		c.subscriptions.mu.Unlock()
		probeCtx, cancel := context.WithTimeout(ctx, codexProbeTimeout)
		var answers codexAnswers
		var err error
		if session != nil {
			answers, err = session(probeCtx, env)
		} else {
			answers, err = callSubscriptionAppServer(probeCtx, command, env)
		}
		cancel()
		if err != nil && !woken && c.keepCodex() {
			// A read that failed (a timeout, or an app-server that did not answer) says nothing about who is signed
			// in: the last answer's detection stands, so this pass reports nothing for Codex. Not after a sign-in
			// through CodeATC, which may have changed the account: then the pass reports no key.
			c.log().Debug("the Codex subscription read failed; the last detection stands")
			skipCodex = true
		}
		if err == nil {
			c.subscriptions.mu.Lock()
			c.subscriptions.codexAnswered = c.now()
			c.subscriptions.mu.Unlock()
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
	if !skipCodex {
		readings = append(readings, codex)
	}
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
		if !exists {
			c.subscriptions.first[reading.Provider] = c.now().UnixMilli()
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
	c.emitWindows(ctx, codexReadings)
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

// errNoClaude is the failure of a lookup when there is no claude command to run.
var errNoClaude = errors.New("claude was not found")

// TagUsage adds the cached digest before journaling; a replay retains its original attribution.
// A window reading or a session's counters from session discovery arrive encoded, and are decoded here so they are
// tagged like the others; counters that name no provider (from an older engine) are left as they are.
func (c *Collector) TagUsage(event daemon.EventSpec) daemon.EventSpec {
	if w, ok := usageWindow(event); ok {
		event.Data = w
	} else if s, ok := usageSession(event); ok && s.Provider != "" {
		event.Data = s
	}
	switch p := event.Data.(type) {
	case protocol.UsageSession:
		if p.Provider == "" {
			break
		}
		sub := c.subscription(p.Provider)
		p.SubscriptionKey, p.PlanType = sub.SubscriptionKey, sub.PlanType
		event.Data = p
	case protocol.UsageWindow:
		if p.Source == protocol.WindowSourceStatusline && p.SubscriptionKey != "" {
			// A session of an earlier login: attributeDrops gave it that login's key and plan.
			break
		}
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
