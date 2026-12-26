package protocol

import (
	"strings"
	"testing"
)

func TestValidSubscriptionEmail(t *testing.T) {
	long := strings.Repeat("a", 254-len("@example.com")) + "@example.com"
	for _, tc := range []struct {
		name  string
		email string
		want  bool
	}{
		{"an address", "alice@example.com", true},
		{"the shortest", "a@b", true},
		{"254 bytes", long, true},
		{"a plus tag", "alice+atc@example.com", true},
		{"a non-ASCII name", "alicé@example.com", true},
		{"255 bytes", "a" + long, false},
		{"empty", "", false},
		{"two bytes", "a@", false},
		{"no name", "@example.com", false},
		{"no domain", "alice@", false},
		{"no at", "alice.example.com", false},
		{"two ats", "a@b@c", false},
		{"a space", "alice @example.com", false},
		{"a tab", "alice\t@example.com", false},
		{"a trailing newline", "alice@example.com\n", false},
		{"a no-break space", "alice\u00a0@example.com", false},
		{"a NUL", "alice\x00@example.com", false},
		{"angle brackets", "<alice@example.com>", false},
		{"a quote", `"alice"@example.com`, false},
		{"a comma", "alice,bob@example.com", false},
		{"invalid UTF-8", "alice\xff@example.com", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidSubscriptionEmail(tc.email); got != tc.want {
				t.Errorf("ValidSubscriptionEmail(%q) = %v, want %v", tc.email, got, tc.want)
			}
		})
	}
}

func TestUsageSubscriptionValidatesItsEmail(t *testing.T) {
	key := strings.Repeat("ab", 32)
	ok := UsageSubscription{Provider: ProviderClaude, SubscriptionKey: key, PlanType: "max", Email: "alice@example.com"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a valid report: %v", err)
	}
	if err := (UsageSubscription{Provider: ProviderCodex, SubscriptionKey: key}).Validate(); err != nil {
		t.Fatalf("a report without an email: %v", err)
	}
	noKey := ok
	noKey.SubscriptionKey = ""
	if err := noKey.Validate(); err == nil || !strings.Contains(err.Error(), "subscription_key") {
		t.Errorf("an email without a key = %v", err)
	}
	bad := ok
	bad.Email = "not an address"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "email") {
		t.Errorf("an invalid email = %v", err)
	}
	// The event decoder applies the same check to what a machine uploads.
	event := Event{Type: EventUsageSubscription, Data: []byte(`{"provider":"claude","email":"alice@example.com"}`)}
	if _, err := event.Payload(); err == nil {
		t.Error("the catalog accepted an email without a key")
	}
	// An older console ignores a field it does not know: the payload without the email is the same report.
	older := Event{Type: EventUsageSubscription, Data: []byte(`{"provider":"claude","subscription_key":"` + key + `","plan_type":"max"}`)}
	if _, err := older.Payload(); err != nil {
		t.Errorf("a report without an email: %v", err)
	}
}
