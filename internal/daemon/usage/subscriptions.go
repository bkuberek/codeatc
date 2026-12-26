package usage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

// subscriptionDetector retains only keyed digests. Raw metadata is scoped to a single read.
type subscriptionDetector struct {
	mu      sync.RWMutex
	secret  string
	current map[string]protocol.UsageSubscription
	wake    chan struct{}
	since   map[string]int64
}

func newSubscriptionDetector() *subscriptionDetector {
	return &subscriptionDetector{current: map[string]protocol.UsageSubscription{}, wake: make(chan struct{}, 1), since: map[string]int64{}}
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
// "Provider sign-in"). A wake already pending stands for this one.
func (c *Collector) WakeSubscriptions() {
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
	env, err := c.opts.Env()
	if err != nil {
		// A refused env file detects nothing rather than reading another credential root than the agents'. The error
		// names the file's mode, never a value.
		// The machine's env_refused warning says so in the heartbeat; the log line is for whoever reads atcd's log.
		c.log().Debug("subscription detection waits for the env file", "error", err)
		return
	}
	readings := []protocol.UsageSubscription{readClaudeSubscription(c.opts.Home, env, secret)}
	var codexReadings []Reading
	codex := protocol.UsageSubscription{Provider: protocol.ProviderCodex}
	command, _ := toolpath.Look(daemon.ToolDirs(c.opts.Home), "codex")
	if command != "" {
		probeCtx, cancel := context.WithTimeout(ctx, codexProbeTimeout)
		raw, err := callSubscriptionAppServer(probeCtx, command, env)
		cancel()
		if err == nil {
			codex = parseCodexSubscription(raw, secret)
			windows, _ := ParseCodexRateLimits(raw)
			for _, window := range windows {
				codexReadings = append(codexReadings, Reading{Window: window, ObservedAt: c.now().UnixMilli()})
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

func callSubscriptionAppServer(ctx context.Context, command string, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, command, "app-server", "--listen", "stdio://")
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	// Never capture stderr: it can contain provider metadata.
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	return exchange(ctx, stdin, stdout)
}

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
