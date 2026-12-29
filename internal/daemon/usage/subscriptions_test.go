package usage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestSubscriptionFingerprintsSeparateConsolesProvidersAndOrganizations(t *testing.T) {
	secret := strings.Repeat("ab", 32)
	original := subscriptionFingerprint(secret, "claude", "account-alpha", "org-alpha", "max")
	if original.SubscriptionKey == "" || original.Validate() != nil {
		t.Fatal("missing valid fingerprint")
	}
	changedPlan := subscriptionFingerprint(secret, "claude", "account-alpha", "org-alpha", "pro")
	if changedPlan.SubscriptionKey != original.SubscriptionKey {
		t.Fatal("plan change split a subscription")
	}
	for _, other := range []protocol.UsageSubscription{
		subscriptionFingerprint(strings.Repeat("cd", 32), "claude", "account-alpha", "org-alpha", "max"),
		subscriptionFingerprint(secret, "codex", "account-alpha", "org-alpha", "max"),
		subscriptionFingerprint(secret, "claude", "account-beta", "org-alpha", "max"),
		subscriptionFingerprint(secret, "claude", "account-alpha", "org-beta", "max"),
	} {
		if other.SubscriptionKey == original.SubscriptionKey {
			t.Fatal("separate identities collided")
		}
	}
	if subscriptionFingerprint(secret, "claude", "", "", "max").SubscriptionKey != "" {
		t.Fatal("unknown identity was hashed")
	}
}

// Detection reads Claude Code's metadata where the agents' environment puts it: under CLAUDE_CONFIG_DIR, not ~/.claude.
func TestClaudeMetadataIsReadUnderTheAgentsConfigDir(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	data := `{"claudeAiOauth":{"accountUuid":"account-gamma","organizationUuid":"","subscriptionType":"pro"}}`
	if err := os.WriteFile(filepath.Join(root, ".credentials.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("ab", 32)
	if sub := readClaudeFile(home, nil, secret).subscription; sub.SubscriptionKey != "" {
		t.Fatal("the default root holds no sign-in, but one was detected")
	}
	sub := readClaudeFile(home, []string{"CLAUDE_CONFIG_DIR=" + root}, secret).subscription
	if sub.SubscriptionKey == "" || sub.PlanType != "pro" {
		t.Fatal("the agents' root was not read")
	}
}

func TestClaudeMetadataStaysLocalAndCodexNeedsTheReadingAccount(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"claudeAiOauth":{"accountUuid":"account-alpha","organizationUuid":"org-alpha","subscriptionType":"max","accessToken":"TOKEN-PLACEHOLDER","refreshToken":"REFRESH-PLACEHOLDER"}}`
	if err := os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("ab", 32)
	file := readClaudeFile(home, nil, secret)
	sub := file.subscription
	if sub.SubscriptionKey == "" || sub.PlanType != "max" {
		t.Fatal("metadata was not detected")
	}
	raw, _ := json.Marshal(sub)
	for _, value := range []string{"account-alpha", "org-alpha", "TOKEN-PLACEHOLDER", "REFRESH-PLACEHOLDER"} {
		if strings.Contains(string(raw), value) {
			t.Fatal("identity or credential escaped metadata reader")
		}
	}
	codex := parseCodexSubscription([]byte(`{"accountId":"account-beta","rateLimits":{"planType":"pro"}}`), secret)
	if codex.SubscriptionKey == "" || codex.PlanType != "pro" {
		t.Fatal("Codex metadata not detected")
	}
	absent := parseCodexSubscription([]byte(`{"rateLimits":{"planType":"pro"}}`), secret)
	if absent.SubscriptionKey != "" {
		t.Fatal("plan alone identified an account")
	}
	unknown := parseCodexSubscription([]byte(`{"accountId":"account-beta","rateLimits":{"planType":"owner@example.com"}}`), secret)
	if unknown.PlanType != "" {
		t.Fatal("unrecognized plan was forwarded")
	}
}

func TestDesiredSecretIsMemoryOnlyAndMissingMetadataClearsAttribution(t *testing.T) {
	c := New(Options{Home: t.TempDir(), Machine: "alpha"})
	if err := c.Apply(context.Background(), protocol.DesiredState{SubscriptionHMACSecret: strings.Repeat("ab", 32)}); err != nil {
		t.Fatal(err)
	}
	sub := subscriptionFingerprint(strings.Repeat("ab", 32), "claude", "account-alpha", "", "max")
	c.subscriptions.current["claude"] = sub
	event := c.TagUsage(daemon.EventSpec{Data: protocol.UsageSession{Provider: "claude"}})
	if event.Data.(protocol.UsageSession).SubscriptionKey != sub.SubscriptionKey {
		t.Fatal("session not tagged")
	}
	if err := c.Apply(context.Background(), protocol.DesiredState{}); err != nil {
		t.Fatal(err)
	}
	event = c.TagUsage(daemon.EventSpec{Data: protocol.UsageSession{Provider: "claude"}})
	if event.Data.(protocol.UsageSession).SubscriptionKey != "" {
		t.Fatal("old attribution survived a missing secret")
	}
}
