package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/toolpath"
)

const (
	// claudeCheckEvery is how long an answer of `claude auth status --json` stands while the files stay the same.
	claudeCheckEvery = 5 * time.Minute

	// claudeCheckRetry is the least time from a lookup without a usable answer to the next.
	claudeCheckRetry = 10 * time.Minute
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

// claudeFile is what Claude Code's metadata files say about the signed-in account. One detection pass reads it and
// drops it: the cache keeps only a claudeFileMark, and nothing here is reported or logged.
type claudeFile struct {
	subscription protocol.UsageSubscription // the key and plan the files give; no key when they name no account
	organization string
	email        string // oauthAccount.emailAddress in lowercase; "" when the file has none
}

// current reports whether the files still name the account that the CLI says is signed in: they give a key, name the
// live organization and, when they hold an email, the live one, whatever its case. The CLI reports no account ID, so
// the organization alone cannot tell two seats of one organization apart.
func (f claudeFile) current(organization, email string) bool {
	return f.subscription.SubscriptionKey != "" && f.organization == organization &&
		(f.email == "" || f.email == strings.ToLower(email))
}

// claudeFileMark identifies the files of one pass without holding them: the key and plan they give, and a keyed
// digest of their organization and email.
type claudeFileMark struct {
	subscription protocol.UsageSubscription
	digest       string
}

func (f claudeFile) mark(secret string) claudeFileMark {
	return claudeFileMark{subscription: f.subscription, digest: subscriptionDigest(secret, "codeatc-claude-file-v1", f.organization, f.email)}
}

// claudeState is what detection remembers about Claude between passes.
type claudeState struct {
	known   bool // a lookup stands for file
	file    claudeFileMark
	result  protocol.UsageSubscription // what that lookup gave
	checked time.Time
	failed  bool // that lookup had no usable answer

	// live is the identity of the last usable answer, read against liveFile. A lookup without a usable answer reports
	// it again while the files are the same, so one failure never moves the machine to another subscription.
	live     protocol.UsageSubscription
	liveFile claudeFileMark
	hasLive  bool
}

// liveClaudeSubscription returns the Claude subscription to report. The key and the email come from one bounded CLI
// answer and are cached together.
func (c *Collector) liveClaudeSubscription(ctx context.Context, env []string, secret string) protocol.UsageSubscription {
	file := readClaudeFile(c.opts.Home, env, secret)
	mark := file.mark(secret)
	d := c.subscriptions
	now := c.now()
	d.mu.Lock()
	interval := claudeCheckEvery
	if d.claude.failed {
		interval = claudeCheckRetry
	}
	if d.claude.known && d.claude.file == mark && !d.refresh && now.Sub(d.claude.checked) < interval {
		cached := d.claude.result
		d.mu.Unlock()
		return cached
	}
	d.refresh = false
	d.mu.Unlock()
	live, answered := c.readLiveClaude(ctx, env, secret, file)
	d.mu.Lock()
	defer d.mu.Unlock()
	st := &d.claude
	result := live
	if !answered {
		// The last usable answer stands while the files are the same; with none, the files' key and no email.
		result = file.subscription
		if st.hasLive && st.liveFile == mark {
			result = st.live
		}
	}
	if d.secret != secret {
		// Apply replaced the secret during the lookup: every key here is the old secret's.
		return result
	}
	if answered {
		st.live, st.liveFile, st.hasLive = live, mark, true
	} else if st.liveFile != mark {
		st.hasLive = false
	}
	st.known, st.file, st.result = true, mark, result
	st.checked, st.failed = now, !answered
	return result
}

// readLiveClaude asks the CLI who is signed in. It reports false when there is no usable answer: the CLI is missing
// or fails, its output is not what atcd reads, or it names no organization. A signed-out answer is an answer, and
// clears detection.
func (c *Collector) readLiveClaude(ctx context.Context, env []string, secret string, file claudeFile) (protocol.UsageSubscription, bool) {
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
		return protocol.UsageSubscription{}, false
	}
	status, err := parseClaudeIdentity(raw)
	if err != nil {
		// The output is the account's; it is never logged.
		c.log().Debug("the Claude account status was not what atcd reads")
		return protocol.UsageSubscription{}, false
	}
	if !*status.LoggedIn {
		return protocol.UsageSubscription{Provider: protocol.ProviderClaude}, true
	}
	if status.Organization == "" {
		return protocol.UsageSubscription{}, false
	}
	email := validEmail(status.Email)
	live := file.subscription
	if !file.current(status.Organization, email) {
		live = claudeLiveSubscription(secret, status.Organization, email, status.Plan)
		if file.subscription.SubscriptionKey != "" {
			c.logStaleClaudeFile()
		}
	}
	if protocol.ValidSubscriptionPlan(status.Plan) {
		live.PlanType = status.Plan
	}
	if live.SubscriptionKey != "" {
		live.Email = email
	}
	return live, true
}

// logStaleClaudeFile writes one info line, the first time the files name another account than the CLI's, with no
// identifier and no email.
func (c *Collector) logStaleClaudeFile() {
	c.subscriptions.mu.Lock()
	first := !c.subscriptions.mismatchLogged
	c.subscriptions.mismatchLogged = true
	c.subscriptions.mu.Unlock()
	if first {
		c.log().Info("Claude live organization differs from file metadata")
	}
}

// claudeLiveSubscription identifies a Claude sign-in by what the CLI reports when the files do not name it: the
// organization and, when there is one, the account's email in lowercase, so two seats of one organization are two
// subscriptions. Like every key, it leaves the plan out: a plan change keeps the subscription.
func claudeLiveSubscription(secret, organization, email, plan string) protocol.UsageSubscription {
	if organization == "" {
		return subscriptionFingerprint(secret, protocol.ProviderClaude, "", "", plan)
	}
	identity := "org:" + organization
	if email != "" {
		identity = "live:" + organization + ":" + strings.ToLower(email)
	}
	return subscriptionFingerprint(secret, protocol.ProviderClaude, identity, organization, plan)
}
