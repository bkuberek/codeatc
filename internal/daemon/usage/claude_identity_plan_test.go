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
	maxPlan := claudeOrganizationSubscription(secret, "org-alpha", "max")
	other := claudeOrganizationSubscription(secret, "org-beta", "max")
	if pro.SubscriptionKey == "" || pro.SubscriptionKey != maxPlan.SubscriptionKey {
		t.Fatalf("a plan change changed the key: %q vs %q", pro.SubscriptionKey, maxPlan.SubscriptionKey)
	}
	if other.SubscriptionKey == maxPlan.SubscriptionKey {
		t.Fatal("two organizations share a key")
	}
	if pro.PlanType != "pro" || maxPlan.PlanType != "max" {
		t.Fatalf("plans not reported: %q, %q", pro.PlanType, maxPlan.PlanType)
	}
	if file := subscriptionFingerprint(secret, "claude", "org-alpha", "org-alpha", "max"); file.SubscriptionKey == maxPlan.SubscriptionKey {
		t.Fatal("a live-organization key collides with a file key")
	}
	if empty := claudeOrganizationSubscription(secret, "", "max"); empty.SubscriptionKey != "" {
		t.Fatalf("no organization gave a key: %q", empty.SubscriptionKey)
	}
}
