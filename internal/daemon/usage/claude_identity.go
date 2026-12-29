package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/toolpath"
)

type claudeIdentity struct {
	LoggedIn     *bool  `json:"loggedIn"`
	Organization string `json:"orgId"`
	Email        string `json:"email"`
	Plan         string `json:"subscriptionType"`
}

func parseClaudeIdentity(raw []byte) (claudeIdentity, error) {
	var status claudeIdentity
	start := bytes.IndexByte(raw, '{')
	if start < 0 {
		return status, errors.New("missing status object")
	}
	if err := json.NewDecoder(bytes.NewReader(raw[start:])).Decode(&status); err != nil || status.LoggedIn == nil {
		return claudeIdentity{}, errors.New("invalid status object")
	}
	return status, nil
}

// liveClaudeSubscription keeps identity and email tied to one bounded CLI answer.
func (c *Collector) liveClaudeSubscription(ctx context.Context, env []string, secret string) protocol.UsageSubscription {
	file, organization := readClaudeFileSubscription(c.opts.Home, env, secret)
	d := c.subscriptions
	now := c.now()
	d.mu.Lock()
	interval := 5 * time.Minute
	if d.claudeFailed {
		interval = 10 * time.Minute
	}
	if d.claudeKnown && d.claudeFile == file && !d.refresh && now.Sub(d.claudeChecked) < interval {
		cached := d.claudeCached
		d.mu.Unlock()
		return cached
	}
	d.refresh = false
	d.mu.Unlock()
	result, answered := c.readLiveClaude(ctx, env, secret, file, organization)
	d.mu.Lock()
	if d.secret == secret {
		d.claudeKnown, d.claudeFile, d.claudeCached = true, file, result
		d.claudeChecked, d.claudeFailed = now, !answered
	}
	d.mu.Unlock()
	return result
}

func (c *Collector) readLiveClaude(ctx context.Context, env []string, secret string, file protocol.UsageSubscription, organization string) (protocol.UsageSubscription, bool) {
	probe, cancel := context.WithTimeout(ctx, claudeStatusTimeout)
	defer cancel()
	var raw []byte
	var err error
	if hook := c.subscriptions.claudeStatus; hook != nil {
		raw, err = hook(probe, env)
	} else if command, _ := toolpath.Look(daemon.ToolDirs(c.opts.Home), "claude"); command != "" {
		raw, err = runClaudeAuthStatus(probe, command, env)
	} else {
		err = errNoClaude
	}
	if err != nil {
		c.log().Debug("the Claude account lookup failed")
		return file, false
	}
	status, err := parseClaudeIdentity(raw)
	if err != nil {
		c.log().Debug("the Claude account status was not what atcd reads")
		return file, false
	}
	if !*status.LoggedIn {
		return protocol.UsageSubscription{Provider: protocol.ProviderClaude}, true
	}
	if status.Organization == "" {
		return file, false
	}
	if status.Organization != organization || file.SubscriptionKey == "" {
		file = claudeOrganizationSubscription(secret, status.Organization, status.Plan)
		c.subscriptions.mu.Lock()
		first := !c.subscriptions.mismatchLogged
		c.subscriptions.mismatchLogged = true
		c.subscriptions.mu.Unlock()
		if first {
			c.log().Info("Claude live organization differs from file metadata")
		}
	}
	if protocol.ValidSubscriptionPlan(status.Plan) {
		file.PlanType = status.Plan
	}
	file.Email = validEmail(status.Email)
	return file, true
}

// claudeOrganizationSubscription identifies a Claude sign-in by its live organization when the files name another
// account. Like every key, it leaves the plan out, so a plan change keeps the subscription.
func claudeOrganizationSubscription(secret, organization, plan string) protocol.UsageSubscription {
	if organization == "" {
		return subscriptionFingerprint(secret, protocol.ProviderClaude, "", "", plan)
	}
	return subscriptionFingerprint(secret, protocol.ProviderClaude, "org:"+organization, organization, plan)
}
