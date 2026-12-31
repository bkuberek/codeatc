package usage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	oldLoginSession = "6f0c2c1e-0000-4000-8000-0000000000a1"
	newLoginSession = "6f0c2c1e-0000-4000-8000-0000000000b2"
)

func claudeStatus(org, email string) []byte {
	return []byte(`{"loggedIn": true, "email": "` + email + `", "orgId": "` + org + `", "subscriptionType": "max"}`)
}

// weeklyDrop writes a session's drop file with only a weekly window, written now.
func (e *emailRig) weeklyDrop(t *testing.T, session string, pct float64, resets time.Time) {
	t.Helper()
	drop(t, filepath.Join(e.stateDir, LimitsDirName), session, func(b map[string]any) {
		b["written_at"] = float64(e.clock.Now().Unix())
		b["rate_limits"] = map[string]any{"seven_day": map[string]any{"used_percentage": pct, "resets_at": resets.Unix()}}
	})
}

// weeklyReadings returns the weekly readings journaled from the given event on, tagged as the daemon tags them.
func (e *emailRig) weeklyReadings(from int) []protocol.UsageWindow {
	var out []protocol.UsageWindow
	for _, ev := range e.host.ofType(protocol.EventUsageWindow)[from:] {
		if w := e.c.TagUsage(ev).Data.(protocol.UsageWindow); w.WindowName == protocol.WindowNameFor(10080) {
			out = append(out, w)
		}
	}
	return out
}

// X152: after a Claude login change, the sessions started before it keep the earlier account's token and go on
// writing its windows to the status line drop directory. Those readings keep the earlier login's key, so the new
// login's windows, and the launch ceiling that reads them, show only the new account's use.
func TestReadingsOfASessionOfTheEarlierLoginKeepItsKey(t *testing.T) {
	e := newEmailRig(t)
	e.claude.set(claudeStatus("00000000-0000-0000-0000-00000000000a", "alice@example.com"), nil)
	e.poll()
	oldKey := e.c.subscription(protocol.ProviderClaude).SubscriptionKey
	if oldKey == "" {
		t.Fatal("no Claude detection")
	}
	oldReset, newReset := e.clock.Now().Add(86*time.Hour), e.clock.Now().Add(70*time.Hour)
	e.weeklyDrop(t, oldLoginSession, 99, oldReset)
	e.c.pollLimits(context.Background())

	e.claude.set(claudeStatus("00000000-0000-0000-0000-00000000000b", "alice@example.com"), nil)
	e.clock.Advance(claudeCheckEvery)
	e.poll()
	newKey := e.c.subscription(protocol.ProviderClaude).SubscriptionKey
	if newKey == "" || newKey == oldKey {
		t.Fatalf("the login change was not detected: key %q, earlier %q", newKey, oldKey)
	}

	from := len(e.host.ofType(protocol.EventUsageWindow))
	e.weeklyDrop(t, newLoginSession, 6, newReset)
	e.clock.Advance(time.Minute)
	e.weeklyDrop(t, oldLoginSession, 100, oldReset)
	e.c.pollLimits(context.Background())

	got := map[string]protocol.UsageWindow{}
	for _, w := range e.weeklyReadings(from) {
		if _, dup := got[w.SubscriptionKey]; dup {
			t.Fatalf("two weekly readings of one key in one pass: %+v", e.weeklyReadings(from))
		}
		got[w.SubscriptionKey] = w
	}
	if w, ok := got[newKey]; !ok || w.UsedPct != 6 || w.ResetsAt != newReset.UnixMilli() {
		t.Errorf("the new login's weekly reading = %+v (present %v), want the new session's 6%%", w, ok)
	}
	if w, ok := got[oldKey]; !ok || w.UsedPct != 100 || w.ResetsAt != oldReset.UnixMilli() || w.PlanType != "max" {
		t.Errorf("the earlier login's weekly reading = %+v (present %v), want the old session's 100%% under its key", w, ok)
	}
	if len(got) != 2 {
		t.Errorf("weekly readings by key = %+v, want the two logins only", got)
	}
}

// X152: a session atcd first sees after the login change belongs to the new login.
func TestANewSessionTakesTheCurrentLogin(t *testing.T) {
	e := newEmailRig(t)
	e.claude.set(claudeStatus("00000000-0000-0000-0000-00000000000a", "alice@example.com"), nil)
	e.poll()
	e.claude.set(claudeStatus("00000000-0000-0000-0000-00000000000b", "alice@example.com"), nil)
	e.clock.Advance(claudeCheckEvery)
	e.poll()
	key := e.c.subscription(protocol.ProviderClaude).SubscriptionKey

	from := len(e.host.ofType(protocol.EventUsageWindow))
	e.weeklyDrop(t, newLoginSession, 6, e.clock.Now().Add(70*time.Hour))
	e.c.pollLimits(context.Background())
	got := e.weeklyReadings(from)
	if len(got) != 1 || got[0].SubscriptionKey != key || got[0].UsedPct != 6 {
		t.Fatalf("weekly readings = %+v, want one of the current login", got)
	}
}
