package protocol

import (
	"errors"
	"regexp"
)

var subscriptionKeyPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidSubscriptionPlan permits only known plan identifiers, never account data.
func ValidSubscriptionPlan(plan string) bool {
	switch plan {
	case "", "free", "plus", "pro", "prolite", "team", "business", "enterprise", "edu", "go", "max", "claude_pro", "claude_max":
		return true
	}
	return false
}

// ValidateSubscription accepts only a keyed digest and an allowlisted plan.
func ValidateSubscription(key, plan string) error {
	if key != "" && !subscriptionKeyPattern.MatchString(key) {
		return errors.New("subscription_key is a lowercase SHA-256 HMAC digest")
	}
	if !ValidSubscriptionPlan(plan) {
		return errors.New("plan_type is a known subscription plan")
	}
	return nil
}

// UsageSubscription reports current local detection without an account identity.
type UsageSubscription struct {
	Provider        string `json:"provider"`
	SubscriptionKey string `json:"subscription_key,omitempty"`
	PlanType        string `json:"plan_type,omitempty"`
}

// Validate checks the provider and privacy-safe metadata.
func (s UsageSubscription) Validate() error {
	if !ValidProvider(s.Provider) {
		return errors.New("provider is claude or codex")
	}
	return ValidateSubscription(s.SubscriptionKey, s.PlanType)
}
