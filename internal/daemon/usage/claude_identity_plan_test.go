package usage

import (
	"strings"
	"testing"
)

// A live-organization key, like every subscription key, leaves the plan out: a plan change keeps the subscription,
// and another organization is another subscription.
func TestClaudeOrganizationKeyIgnoresThePlan(t *testing.T) {
	secret := strings.Repeat("ab", 32)
	pro := claudeOrganizationSubscription(secret, "org-alpha", "pro")
	max := claudeOrganizationSubscription(secret, "org-alpha", "max")
	other := claudeOrganizationSubscription(secret, "org-beta", "max")
	if pro.SubscriptionKey == "" || pro.SubscriptionKey != max.SubscriptionKey {
		t.Fatalf("a plan change changed the key: %q vs %q", pro.SubscriptionKey, max.SubscriptionKey)
	}
	if other.SubscriptionKey == max.SubscriptionKey {
		t.Fatal("two organizations share a key")
	}
	if pro.PlanType != "pro" || max.PlanType != "max" {
		t.Fatalf("plans not reported: %q, %q", pro.PlanType, max.PlanType)
	}
	if file := subscriptionFingerprint(secret, "claude", "org-alpha", "org-alpha", "max"); file.SubscriptionKey == max.SubscriptionKey {
		t.Fatal("a live-organization key collides with a file key")
	}
	if empty := claudeOrganizationSubscription(secret, "", "max"); empty.SubscriptionKey != "" {
		t.Fatalf("no organization gave a key: %q", empty.SubscriptionKey)
	}
}
