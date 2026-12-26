package protocol

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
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

// ValidSubscriptionEmail accepts what a provider CLI reports as the signed-in account's email: 3 to 254 bytes of
// valid UTF-8 with exactly one "@", something on both sides of it, and no space, control character, '<', '>',
// '"' or ','.
func ValidSubscriptionEmail(email string) bool {
	if len(email) < 3 || len(email) > 254 || !utf8.ValidString(email) || strings.Count(email, "@") != 1 {
		return false
	}
	if email[0] == '@' || email[len(email)-1] == '@' {
		return false
	}
	return !strings.ContainsFunc(email, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`<>",`, r)
	})
}

// UsageSubscription reports current local detection: a keyed digest, an allowlisted plan, and the signed-in
// account's email as the provider CLI reports it.
type UsageSubscription struct {
	Provider        string `json:"provider"`
	SubscriptionKey string `json:"subscription_key,omitempty"`
	PlanType        string `json:"plan_type,omitempty"`
	Email           string `json:"email,omitempty"`
}

// Validate checks the provider, the digest, the plan and the email, which needs a digest to belong to.
func (s UsageSubscription) Validate() error {
	if !ValidProvider(s.Provider) {
		return errors.New("provider is claude or codex")
	}
	if err := ValidateSubscription(s.SubscriptionKey, s.PlanType); err != nil {
		return err
	}
	if s.Email == "" {
		return nil
	}
	if s.SubscriptionKey == "" {
		return errors.New("email needs a subscription_key")
	}
	if !ValidSubscriptionEmail(s.Email) {
		return errors.New("email is an address of at most 254 characters")
	}
	return nil
}
