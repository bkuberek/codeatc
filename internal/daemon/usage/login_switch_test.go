package usage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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

const (
	orgA = "00000000-0000-0000-0000-00000000000a"
	orgB = "00000000-0000-0000-0000-00000000000b"
)

// detect makes Claude detection report the login of org and returns its key.
func (e *emailRig) detect(t *testing.T, org string) string {
	t.Helper()
	e.claude.set(claudeStatus(org, "alice@example.com"), nil)
	e.clock.Advance(claudeCheckEvery)
	e.poll()
	key := e.c.subscription(protocol.ProviderClaude).SubscriptionKey
	if key == "" {
		t.Fatalf("no Claude detection of %s", org)
	}
	return key
}

// bareDrop writes a session's drop file with no rate_limits, as before its first reply with limit headers.
func (e *emailRig) bareDrop(t *testing.T, session string) {
	t.Helper()
	drop(t, filepath.Join(e.stateDir, LimitsDirName), session, func(b map[string]any) {
		b["written_at"] = float64(e.clock.Now().Unix())
		b["rate_limits"] = nil
	})
}

// X152 review: a session takes its login at its first file, not at its first window reading. A session of login
// A whose status line has no windows yet still belongs to A when it writes A's full weekly window after the switch.
func TestASessionWithNoWindowsYetKeepsTheLoginOfItsFirstFile(t *testing.T) {
	e := newEmailRig(t)
	oldKey := e.detect(t, orgA)
	e.bareDrop(t, oldLoginSession)
	e.c.pollLimits(context.Background())
	newKey := e.detect(t, orgB)

	from := len(e.host.ofType(protocol.EventUsageWindow))
	reset := e.clock.Now().Add(80 * time.Hour)
	e.weeklyDrop(t, oldLoginSession, 100, reset)
	e.c.pollLimits(context.Background())
	got := e.weeklyReadings(from)
	if len(got) != 1 || got[0].SubscriptionKey != oldKey || got[0].UsedPct != 100 {
		t.Fatalf("weekly readings = %+v, want the 100%% under the earlier key only (new key %s)", got, newKey)
	}
}

// X152 review: the logins of the sessions are kept in the state directory, so after a restart of atcd the
// sessions of the earlier login still carry its key, and never block the new login.
func TestARestartKeepsTheLoginsOfRunningSessions(t *testing.T) {
	e := newEmailRig(t)
	oldKey := e.detect(t, orgA)
	e.weeklyDrop(t, oldLoginSession, 99, e.clock.Now().Add(80*time.Hour))
	e.c.pollLimits(context.Background())
	newKey := e.detect(t, orgB)
	e.c.pollLimits(context.Background())

	path := filepath.Join(e.stateDir, SessionLoginsFile)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), e.secret) || strings.Contains(string(raw), "alice") || strings.Contains(string(raw), orgA) {
		t.Errorf("the stored logins hold a secret or an account: %s", raw)
	}

	after := newEmailRig(t, func(o *Options) { o.StateDir = e.stateDir })
	after.clock.Advance(e.clock.Now().Sub(after.clock.Now()) + time.Minute)
	after.claude.set(claudeStatus(orgB, "alice@example.com"), nil)
	reset := after.clock.Now().Add(80 * time.Hour)
	after.weeklyDrop(t, oldLoginSession, 100, reset)
	after.c.pollLimits(context.Background())
	after.poll()
	if key := after.c.subscription(protocol.ProviderClaude).SubscriptionKey; key != newKey {
		t.Fatalf("detection after the restart = %q, want %q", key, newKey)
	}
	after.clock.Advance(time.Minute)
	after.weeklyDrop(t, oldLoginSession, 100, reset)
	after.c.pollLimits(context.Background())
	got := after.weeklyReadings(0)
	if len(got) == 0 {
		t.Fatal("no weekly reading after the restart")
	}
	for _, w := range got {
		if w.SubscriptionKey != oldKey || w.UsedPct != 100 {
			t.Errorf("weekly reading after the restart = %+v, want the earlier key %s only", w, oldKey)
		}
	}
}

// X152 review: after the console secret changes (re-enrollment, another console), the stored keys can't be
// compared with the current one, so a session of an earlier login reports nothing rather than take the current
// login; a session first seen after the change takes the current login.
func TestASecretChangeLeavesEarlierSessionsUnknown(t *testing.T) {
	e := newEmailRig(t)
	e.detect(t, orgA)
	e.weeklyDrop(t, oldLoginSession, 99, e.clock.Now().Add(80*time.Hour))
	e.c.pollLimits(context.Background())
	e.detect(t, orgB)

	if err := e.c.Apply(context.Background(), protocol.DesiredState{SubscriptionHMACSecret: strings.Repeat("cd", 32)}); err != nil {
		t.Fatal(err)
	}
	key := e.detect(t, orgB)
	from := len(e.host.ofType(protocol.EventUsageWindow))
	e.clock.Advance(time.Minute)
	e.weeklyDrop(t, oldLoginSession, 100, e.clock.Now().Add(80*time.Hour))
	e.weeklyDrop(t, newLoginSession, 6, e.clock.Now().Add(70*time.Hour))
	e.c.pollLimits(context.Background())
	got := e.weeklyReadings(from)
	if len(got) != 1 || got[0].SubscriptionKey != key || got[0].UsedPct != 6 {
		t.Fatalf("weekly readings = %+v, want only the new session's 6%% under the current key", got)
	}
}

// X152: a session first read while detection reports no login has an unknown account, and reports no window once
// a login is detected.
func TestASessionFirstSeenSignedOutIsNotReported(t *testing.T) {
	e := newEmailRig(t)
	e.claude.set([]byte(`{"loggedIn": false}`), nil)
	e.poll()
	if key := e.c.subscription(protocol.ProviderClaude).SubscriptionKey; key != "" {
		t.Fatalf("signed out, the key is %q", key)
	}
	e.weeklyDrop(t, oldLoginSession, 50, e.clock.Now().Add(80*time.Hour))
	e.c.pollLimits(context.Background())
	e.detect(t, orgA)

	from := len(e.host.ofType(protocol.EventUsageWindow))
	e.clock.Advance(time.Minute)
	e.weeklyDrop(t, oldLoginSession, 60, e.clock.Now().Add(80*time.Hour))
	e.c.pollLimits(context.Background())
	if got := e.weeklyReadings(from); len(got) != 0 {
		t.Fatalf("weekly readings = %+v, want none of a session of unknown account", got)
	}
}

// X152: the login of a session is forgotten, in memory and on disk, once its drop file is gone.
func TestTheLoginOfADeletedSessionIsForgotten(t *testing.T) {
	e := newEmailRig(t)
	e.detect(t, orgA)
	e.weeklyDrop(t, oldLoginSession, 10, e.clock.Now().Add(80*time.Hour))
	e.c.pollLimits(context.Background())
	if n := len(e.c.limits.logins.Sessions); n != 1 {
		t.Fatalf("%d sessions held, want 1", n)
	}
	if err := os.Remove(filepath.Join(e.stateDir, LimitsDirName, oldLoginSession+".json")); err != nil {
		t.Fatal(err)
	}
	e.c.pollLimits(context.Background())
	if n := len(e.c.limits.logins.Sessions); n != 0 {
		t.Fatalf("%d sessions held after the file went, want 0", n)
	}
	stored, err := loadSessionLogins(filepath.Join(e.stateDir, SessionLoginsFile))
	if err != nil || len(stored.Sessions) != 0 {
		t.Fatalf("stored = %+v, %v; want no session", stored, err)
	}
}
