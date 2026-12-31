package store_test

import (
	"strings"
	"testing"
	"time"
)

// A machine that was offline while the account changed plan uploads a backlog that carries the old plan. The
// plan is the account's: the newest observation wins, not the last upload (metrics.md, "Subscription detection
// and assignment").
func TestLateUsageEventDoesNotRewindThePlan(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	beta := f.machine(t, "beta")
	key := strings.Repeat("ab", 32)
	now := f.ms()
	plan := func() string {
		t.Helper()
		subs, err := f.ListSubscriptions(f.ctx)
		if err != nil || len(subs) != 1 {
			t.Fatal(subs, err)
		}
		if subs[0].PlanType == nil {
			return ""
		}
		return *subs[0].PlanType
	}

	if err := f.DetectSubscriptionAt(f.ctx, alpha.ID, "claude", key, "pro", "", now); err != nil {
		t.Fatal(err)
	}
	// The account moves to max; alpha reports it.
	if err := f.DetectSubscriptionAt(f.ctx, alpha.ID, "claude", key, "max", "", now+time.Hour.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	// beta was offline meanwhile; its backlog, observed before the change, carries plan pro.
	if _, err := f.ResolveSubscriptionAt(f.ctx, beta.ID, "claude", key, "pro", now+time.Minute.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if got := plan(); got != "max" {
		t.Fatalf("plan = %q after a late event; want max, the newest observation", got)
	}
	// A detection older than the stored observation does not rewind it either.
	if err := f.DetectSubscriptionAt(f.ctx, beta.ID, "claude", key, "pro", "", now+2*time.Minute.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if got := plan(); got != "max" {
		t.Fatalf("plan = %q after a late detection; want max", got)
	}
	// A newer report replaces the plan, in either direction.
	if _, err := f.ResolveSubscriptionAt(f.ctx, beta.ID, "claude", key, "pro", now+2*time.Hour.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if got := plan(); got != "pro" {
		t.Fatalf("plan = %q after a newer downgrade; want pro", got)
	}
	// A report with no plan changes nothing, and neither does a plan older than the stored observation.
	if _, err := f.ResolveSubscriptionAt(f.ctx, beta.ID, "claude", key, "", now+3*time.Hour.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ResolveSubscriptionAt(f.ctx, alpha.ID, "claude", key, "max", now+2*time.Hour.Milliseconds()-1); err != nil {
		t.Fatal(err)
	}
	if got := plan(); got != "pro" {
		t.Fatalf("plan = %q; want pro", got)
	}
}
