package store_test

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestSubscriptionDetectionOverridesMergesAndHistoricalAttribution(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "UTC")
	alpha := f.machine(t, "alpha")
	beta := f.machine(t, "beta")
	key := strings.Repeat("ab", 32)
	otherKey := strings.Repeat("cd", 32)
	if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", key, "pro", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.DetectSubscription(f.ctx, beta.ID, "codex", key, "pro", ""); err != nil {
		t.Fatal(err)
	}
	subs, err := f.ListSubscriptions(f.ctx)
	if err != nil || len(subs) != 1 {
		t.Fatal("same login did not group", err)
	}
	first := subs[0]
	split, err := f.CreateSubscription(f.ctx, "codex", "Work subscription")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.AssignSubscription(f.ctx, beta.ID, "codex", split.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.DetectSubscription(f.ctx, beta.ID, "codex", otherKey, "plus", ""); err != nil {
		t.Fatal(err)
	}
	id, err := f.ResolveSubscription(f.ctx, beta.ID, "codex", otherKey, "plus")
	if err != nil || id == nil || *id != split.ID {
		t.Fatal("override did not win", err)
	}
	lane := f.started(t, beta.ID, "", 1)
	minute := f.ms() / 60000 * 60000
	for _, u := range []store.UsageMinute{
		{MachineID: beta.ID, Provider: "codex", LaneID: &lane.LaneID, MinuteAt: minute, InputTokens: 10},
		{MachineID: beta.ID, Provider: "codex", LaneID: &lane.LaneID, MinuteAt: minute, InputTokens: 20, SubscriptionID: &first.ID},
		{MachineID: beta.ID, Provider: "codex", LaneID: &lane.LaneID, MinuteAt: minute, InputTokens: 30, SubscriptionID: &split.ID},
	} {
		if err := f.AddUsageMinute(f.ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	filter := store.SeriesQuery{From: minute, To: minute + 60000, StepMs: 60000}
	usage, err := f.SubscriptionUsage(f.ctx, filter)
	if err != nil || len(usage) != 3 {
		t.Fatalf("usage before merge: %+v %v", usage, err)
	}
	if err := f.MergeSubscriptions(f.ctx, split.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	usage, err = f.SubscriptionUsage(f.ctx, filter)
	if err != nil || len(usage) != 2 {
		t.Fatalf("usage after merge: %+v %v", usage, err)
	}
	for _, u := range usage {
		if u.SubscriptionID == first.ID && (u.Tokens != 50 || u.Sessions != 1) {
			t.Fatalf("merge totals %+v", u)
		}
		if u.SubscriptionID == "" && u.Tokens != 10 {
			t.Fatal("historical unattributed row changed")
		}
	}
	if err := f.AssignSubscription(f.ctx, beta.ID, "codex", ""); err != nil {
		t.Fatal(err)
	}
	id, err = f.ResolveSubscription(f.ctx, beta.ID, "codex", otherKey, "plus")
	if err != nil || id == nil || *id == first.ID {
		t.Fatal("clearing override did not restore detection", err)
	}
	claude, err := f.CreateSubscription(f.ctx, "claude", "Personal")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.AssignSubscription(f.ctx, alpha.ID, "codex", claude.ID); err == nil {
		t.Fatal("cross-provider assignment accepted")
	}
	if err := f.MergeSubscriptions(f.ctx, claude.ID, first.ID); err == nil {
		t.Fatal("cross-provider merge accepted")
	}
	if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", "", "", ""); err != nil {
		t.Fatal(err)
	}
	assignments, err := f.MachineSubscriptions(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range assignments {
		if a.MachineID == alpha.ID && a.SubscriptionID != nil {
			t.Fatal("stale identity retained")
		}
	}
}

func TestSubscriptionSecretIsStableAndDailyRollupsKeepDistinctSessions(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "UTC")
	alpha := f.machine(t, "alpha")
	lane := f.started(t, alpha.ID, "", 1)
	secret, err := f.SubscriptionSecret(f.ctx)
	if err != nil || len(secret) != 64 {
		t.Fatal("secret creation failed", err)
	}
	second, err := f.SubscriptionSecret(f.ctx)
	if err != nil || second != secret {
		t.Fatal("secret changed", err)
	}
	sub, err := f.CreateSubscription(f.ctx, "claude", "Personal")
	if err != nil {
		t.Fatal(err)
	}
	at := f.ms() / 60000 * 60000
	for i := range 2 {
		if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: alpha.ID, Provider: "claude", LaneID: &lane.LaneID, MinuteAt: at + int64(i)*60000, InputTokens: 12, SubscriptionID: &sub.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.RollupUsageDaily(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := f.SubscriptionUsage(f.ctx, store.SeriesQuery{From: at - 60000, To: at + 3*60000, StepMs: 60000})
	if err != nil || len(rows) != 1 || rows[0].Tokens != 24 || rows[0].Sessions != 1 {
		t.Fatalf("daily double count: %+v %v", rows, err)
	}
	f.clock.Advance(40 * 24 * time.Hour)
	if _, err := f.RunRetention(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows, err = f.SubscriptionUsage(f.ctx, store.SeriesQuery{From: at - 60000, To: f.ms(), StepMs: 60000})
	if err != nil || len(rows) != 1 || rows[0].Tokens != 24 || rows[0].Sessions != 1 {
		t.Fatalf("retained attribution: %+v %v", rows, err)
	}
}

func TestMissingSubscriptionSecretDoesNotReplaceExistingFingerprints(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	if _, err := f.SubscriptionSecret(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.DetectSubscription(f.ctx, alpha.ID, "claude", strings.Repeat("ab", 32), "max", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.RawExec(f.ctx, `DELETE FROM subscription_secrets`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SubscriptionSecret(f.ctx); err == nil {
		t.Fatal("missing secret was silently replaced")
	}
}

func TestCurrentProviderWindowsFollowDetectionAndManualAssignment(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			f := newFixture(t)
			alpha := f.machine(t, "alpha")
			beta := f.machine(t, "beta")
			first, err := f.CreateSubscription(f.ctx, provider, "Earlier login")
			if err != nil {
				t.Fatal(err)
			}
			key := strings.Repeat("ab", 32)
			if err := f.DetectSubscription(f.ctx, alpha.ID, provider, key, "pro", ""); err != nil {
				t.Fatal(err)
			}
			current, err := f.ResolveSubscription(f.ctx, alpha.ID, provider, key, "pro")
			if err != nil || current == nil {
				t.Fatal("missing current subscription", err)
			}
			source := store.SourceStatusline
			if provider == "codex" {
				source = store.SourceCodexTokenCount
			}
			for i, reading := range []store.ProviderWindow{
				{MachineID: alpha.ID, SubscriptionID: &first.ID, UsedPct: 99},
				{MachineID: alpha.ID, SubscriptionID: current, UsedPct: 10},
				{MachineID: alpha.ID, UsedPct: 90},
				{MachineID: beta.ID, UsedPct: 20},
			} {
				reading.Provider, reading.WindowName, reading.Source = provider, "weekly", source
				reading.ObservedAt = f.ms() + int64(i)*60000
				if stored, err := f.RecordProviderWindow(f.ctx, reading); err != nil || !stored {
					t.Fatalf("store reading: %t, %v", stored, err)
				}
			}
			check := func(want float64) {
				t.Helper()
				rows, err := f.CurrentProviderWindows(f.ctx)
				if err != nil || len(rows) != 2 {
					t.Fatalf("current windows: %+v, %v", rows, err)
				}
				for _, row := range rows {
					if row.MachineID == alpha.ID && row.UsedPct != want || row.MachineID == beta.ID && row.UsedPct != 20 {
						t.Fatalf("wrong current window: %+v", row)
					}
				}
			}
			check(10)
			if err := f.AssignSubscription(f.ctx, alpha.ID, provider, first.ID); err != nil {
				t.Fatal(err)
			}
			check(99)
			if err := f.AssignSubscription(f.ctx, alpha.ID, provider, ""); err != nil {
				t.Fatal(err)
			}
			check(10)
			if err := f.DetectSubscription(f.ctx, alpha.ID, provider, "", "", ""); err != nil {
				t.Fatal(err)
			}
			check(90)
			history, err := f.LatestProviderWindows(f.ctx)
			if err != nil || len(history) != 4 {
				t.Fatalf("historical windows changed: %+v, %v", history, err)
			}
		})
	}
}

// A machine that joins a subscription other machines already report for has the subscription's windows before it
// reports any of its own, and the newest reading of a window counts whichever machine reported it. Unattributed
// readings stay with the machine that reported them.
func TestCurrentProviderWindowsOfAMachineThatJoinsASubscription(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	beta := f.machine(t, "beta")
	gamma := f.machine(t, "gamma")
	delta := f.machine(t, "delta")
	key := strings.Repeat("cd", 32)
	if err := f.DetectSubscription(f.ctx, alpha.ID, "claude", key, "max", ""); err != nil {
		t.Fatal(err)
	}
	shared, err := f.ResolveSubscription(f.ctx, alpha.ID, "claude", key, "max")
	if err != nil || shared == nil {
		t.Fatal("missing subscription", err)
	}
	record := func(machine string, sub *string, window string, pct float64, at int64) {
		t.Helper()
		w := store.ProviderWindow{
			MachineID: machine, SubscriptionID: sub, Provider: "claude", WindowName: window, UsedPct: pct,
			Source: store.SourceStatusline, ObservedAt: at,
		}
		if stored, err := f.RecordProviderWindow(f.ctx, w); err != nil || !stored {
			t.Fatalf("store reading: %t, %v", stored, err)
		}
	}
	start := f.ms()
	record(alpha.ID, shared, "weekly", 61, start)
	record(alpha.ID, shared, "five_hour", 20, start)
	record(gamma.ID, nil, "weekly", 75, start)
	current := func() map[string]float64 {
		t.Helper()
		rows, err := f.CurrentProviderWindows(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]float64{}
		for _, row := range rows {
			name := map[string]string{alpha.ID: "alpha", beta.ID: "beta", gamma.ID: "gamma", delta.ID: "delta"}[row.MachineID]
			if _, dup := got[name+"/"+row.WindowName]; dup {
				t.Fatalf("two readings of %s on %s: %+v", row.WindowName, name, rows)
			}
			got[name+"/"+row.WindowName] = row.UsedPct
		}
		return got
	}
	want := func(got, want map[string]float64) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("current windows = %v, want %v", got, want)
		}
		for k, v := range want {
			if got[k] != v {
				t.Fatalf("current windows = %v, want %v", got, want)
			}
		}
	}
	want(current(), map[string]float64{"alpha/weekly": 61, "alpha/five_hour": 20, "gamma/weekly": 75})

	// beta signs in to the same account: it has the account's windows at once.
	if err := f.DetectSubscription(f.ctx, beta.ID, "claude", key, "max", ""); err != nil {
		t.Fatal(err)
	}
	if id, err := f.ResolveSubscription(f.ctx, beta.ID, "claude", key, "max"); err != nil || id == nil || *id != *shared {
		t.Fatalf("beta joined %v, want %s: %v", id, *shared, err)
	}
	want(current(), map[string]float64{
		"alpha/weekly": 61, "alpha/five_hour": 20, "beta/weekly": 61, "beta/five_hour": 20, "gamma/weekly": 75,
	})

	// A newer reading from beta is the account's newest, for alpha too.
	record(beta.ID, shared, "weekly", 63, start+120000)
	want(current(), map[string]float64{
		"alpha/weekly": 63, "alpha/five_hour": 20, "beta/weekly": 63, "beta/five_hour": 20, "gamma/weekly": 75,
	})

	// delta has no subscription and no reading: gamma's unattributed reading is not delta's.
	if err := f.DetectSubscription(f.ctx, delta.ID, "claude", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := current(); len(got) != 5 || got["delta/weekly"] != 0 {
		t.Fatalf("an unattributed machine took another's reading: %v", got)
	}

	// An owner's assignment of beta to another subscription leaves it without the shared readings.
	other, err := f.CreateSubscription(f.ctx, "claude", "Other login")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.AssignSubscription(f.ctx, beta.ID, "claude", other.ID); err != nil {
		t.Fatal(err)
	}
	want(current(), map[string]float64{"alpha/weekly": 63, "alpha/five_hour": 20, "gamma/weekly": 75})
}

// subscriptionByID returns the listed subscription and the name that machine's assignment shows for it.
func (f *fixture) subscriptionByID(t *testing.T, id string) store.Subscription {
	t.Helper()
	subs, err := f.ListSubscriptions(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range subs {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("subscription %s not listed", id)
	return store.Subscription{}
}

// shownFor returns the name the machine's assignment of the provider shows.
func (f *fixture) shownFor(t *testing.T, machine, provider string) string {
	t.Helper()
	assignments, err := f.MachineSubscriptions(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range assignments {
		if a.MachineID == machine && a.Provider == provider {
			if a.Name == nil {
				t.Fatalf("assignment of %s/%s has no name", machine, provider)
			}
			return *a.Name
		}
	}
	t.Fatalf("no assignment of %s/%s", machine, provider)
	return ""
}

// idOf returns the subscription a machine's detected login of the provider belongs to.
func (f *fixture) idOf(t *testing.T, machine, provider string) string {
	t.Helper()
	assignments, err := f.MachineSubscriptions(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range assignments {
		if a.MachineID == machine && a.Provider == provider && a.SubscriptionID != nil {
			return *a.SubscriptionID
		}
	}
	t.Fatalf("no subscription of %s/%s", machine, provider)
	return ""
}

func TestSubscriptionNamesFollowTheEmailUnlessTheOwnerNamedThem(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	beta := f.machine(t, "beta")
	key := strings.Repeat("ab", 32)

	// A detected email is the name, in both queries that read it.
	if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", key, "pro", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	id := f.idOf(t, alpha.ID, "codex")
	sub := f.subscriptionByID(t, id)
	if sub.Name != "alice@example.com" || sub.Email == nil || *sub.Email != "alice@example.com" || sub.OwnerNamed {
		t.Fatalf("detected subscription = %+v", sub)
	}
	if got := f.shownFor(t, alpha.ID, "codex"); got != "alice@example.com" {
		t.Fatalf("the machine shows %q", got)
	}

	// A changed email for the same fingerprint replaces it, and the name follows.
	if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", key, "pro", "alice.new@example.com"); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, id); sub.Name != "alice.new@example.com" || *sub.Email != "alice.new@example.com" {
		t.Fatalf("after a new email = %+v", sub)
	}
	// No email never clears the stored one.
	if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", key, "pro", ""); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, id); sub.Name != "alice.new@example.com" || sub.Email == nil || *sub.Email != "alice.new@example.com" {
		t.Fatalf("after a report without an email = %+v", sub)
	}
	// Neither does an attributed row that resolves the key.
	if _, err := f.ResolveSubscription(f.ctx, alpha.ID, "codex", key, "pro"); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, id); *sub.Email != "alice.new@example.com" {
		t.Fatalf("resolving changed the email: %+v", sub)
	}

	// The owner's name wins, keeps the email beside it, and stays when the email changes.
	if err := f.RenameSubscription(f.ctx, id, "Personal"); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, id); sub.Name != "Personal" || !sub.OwnerNamed || *sub.Email != "alice.new@example.com" {
		t.Fatalf("after a rename = %+v", sub)
	}
	if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", key, "pro", "alice.newest@example.com"); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, id); sub.Name != "Personal" || *sub.Email != "alice.newest@example.com" {
		t.Fatalf("a later email changed the owner's name: %+v", sub)
	}
	if got := f.shownFor(t, alpha.ID, "codex"); got != "Personal" {
		t.Fatalf("the machine shows %q", got)
	}

	// A key detected without an email keeps the generated name; a created subscription is the owner's.
	otherKey := strings.Repeat("cd", 32)
	if err := f.DetectSubscription(f.ctx, beta.ID, "codex", otherKey, "plus", ""); err != nil {
		t.Fatal(err)
	}
	generated := f.subscriptionByID(t, f.idOf(t, beta.ID, "codex"))
	if generated.Name != "Codex subscription 2" || generated.OwnerNamed || generated.Email != nil {
		t.Fatalf("subscription without an email = %+v", generated)
	}
	if got := f.shownFor(t, beta.ID, "codex"); got != "Codex subscription 2" {
		t.Fatalf("the machine shows %q", got)
	}
	created, err := f.CreateSubscription(f.ctx, "codex", "Work")
	if err != nil || !created.OwnerNamed || created.Name != "Work" {
		t.Fatalf("created = %+v, %v", created, err)
	}

	// An email arriving later for a generated name replaces it on display.
	if err := f.DetectSubscription(f.ctx, beta.ID, "codex", otherKey, "plus", "bob@example.com"); err != nil {
		t.Fatal(err)
	}
	if got := f.shownFor(t, beta.ID, "codex"); got != "bob@example.com" {
		t.Fatalf("the machine shows %q", got)
	}

	// A merge gives the target the source's email when it has none, and never its own name.
	thirdKey := strings.Repeat("ef", 32)
	if err := f.DetectSubscription(f.ctx, alpha.ID, "claude", thirdKey, "max", ""); err != nil {
		t.Fatal(err)
	}
	bare := f.idOf(t, alpha.ID, "claude")
	fourthKey := strings.Repeat("12", 32)
	if err := f.DetectSubscription(f.ctx, beta.ID, "claude", fourthKey, "max", "carol@example.com"); err != nil {
		t.Fatal(err)
	}
	withEmail := f.idOf(t, beta.ID, "claude")
	if err := f.MergeSubscriptions(f.ctx, withEmail, bare); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, bare); sub.Name != "carol@example.com" || sub.Email == nil || *sub.Email != "carol@example.com" || sub.OwnerNamed {
		t.Fatalf("merged into a generated name = %+v", sub)
	}
	work, err := f.CreateSubscription(f.ctx, "claude", "Work")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.MergeSubscriptions(f.ctx, bare, work.ID); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, work.ID); sub.Name != "Work" || sub.Email == nil || *sub.Email != "carol@example.com" {
		t.Fatalf("merged into an owner's name = %+v", sub)
	}
	// A target that has an email keeps it.
	if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", strings.Repeat("34", 32), "pro", "dave@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := f.MergeSubscriptions(f.ctx, f.idOf(t, alpha.ID, "codex"), id); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, id); *sub.Email != "alice.newest@example.com" {
		t.Fatalf("a merge replaced the target's email: %+v", sub)
	}

	// The store refuses what the protocol would: an email with no key, and one that is not an address.
	for _, tc := range []struct{ key, email string }{
		{"", "alice@example.com"},
		{key, "not an address"},
		{key, "alice@example.com\n"},
		{key, strings.Repeat("a", 250) + "@example.com"},
	} {
		if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", tc.key, "pro", tc.email); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("DetectSubscription(key %q, email %q) = %v, want invalid", tc.key, tc.email, err)
		}
	}
}

func TestClearingTheOwnersNameGoesBackToTheEmailOrAGeneratedName(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	beta := f.machine(t, "beta")

	// A detected subscription with an email shows the email again.
	if err := f.DetectSubscription(f.ctx, alpha.ID, "claude", strings.Repeat("ab", 32), "max", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	withEmail := f.idOf(t, alpha.ID, "claude")
	if err := f.RenameSubscription(f.ctx, withEmail, "Personal"); err != nil {
		t.Fatal(err)
	}
	if err := f.RenameSubscription(f.ctx, withEmail, " \t\n"); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, withEmail); sub.Name != "alice@example.com" || sub.OwnerNamed || sub.Email == nil {
		t.Fatalf("after clearing = %+v", sub)
	}
	if got := f.shownFor(t, alpha.ID, "claude"); got != "alice@example.com" {
		t.Fatalf("the machine shows %q", got)
	}
	// It follows the email again.
	if err := f.DetectSubscription(f.ctx, alpha.ID, "claude", strings.Repeat("ab", 32), "max", "alice.new@example.com"); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, withEmail); sub.Name != "alice.new@example.com" {
		t.Fatalf("after a new email = %+v", sub)
	}

	// A detected subscription with no email gets a generated name, not the owner's text.
	if err := f.DetectSubscription(f.ctx, beta.ID, "codex", strings.Repeat("cd", 32), "pro", ""); err != nil {
		t.Fatal(err)
	}
	bare := f.idOf(t, beta.ID, "codex")
	if err := f.RenameSubscription(f.ctx, bare, "Personal"); err != nil {
		t.Fatal(err)
	}
	if err := f.RenameSubscription(f.ctx, bare, ""); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, bare); sub.Name != "Codex subscription 1" || sub.OwnerNamed || sub.Email != nil {
		t.Fatalf("a detected subscription cleared = %+v", sub)
	}
	if got := f.shownFor(t, beta.ID, "codex"); got != "Codex subscription 1" {
		t.Fatalf("the machine shows %q", got)
	}

	// One the owner created has no detection: clearing it gives the next free generated name.
	created, err := f.CreateSubscription(f.ctx, "codex", "Work")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.RenameSubscription(f.ctx, created.ID, "  "); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, created.ID); sub.Name != "Codex subscription 2" || sub.OwnerNamed {
		t.Fatalf("a created subscription cleared = %+v", sub)
	}
	// Clearing a name the owner did not set changes nothing.
	if err := f.RenameSubscription(f.ctx, created.ID, ""); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, created.ID); sub.Name != "Codex subscription 2" || sub.OwnerNamed {
		t.Fatalf("clearing twice = %+v", sub)
	}
	// A name the owner typed in the generated form is still replaced by a name that no other subscription has.
	if err := f.RenameSubscription(f.ctx, created.ID, "Codex subscription 1"); err != nil {
		t.Fatal(err)
	}
	if err := f.RenameSubscription(f.ctx, created.ID, ""); err != nil {
		t.Fatal(err)
	}
	if sub := f.subscriptionByID(t, created.ID); sub.Name != "Codex subscription 2" || sub.OwnerNamed {
		t.Fatalf("a typed generated name cleared = %+v", sub)
	}

	// An unknown subscription is not found, and a bad name is refused whether or not it is empty after a trim.
	if err := f.RenameSubscription(f.ctx, "no-such-subscription", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("clearing an unknown subscription = %v", err)
	}
	if err := f.RenameSubscription(f.ctx, "no-such-subscription", "Personal"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("renaming an unknown subscription = %v", err)
	}
	for _, name := range []string{"two\nlines", "a\rb", "a\x00b", "\x00", strings.Repeat("x", 81)} {
		if err := f.RenameSubscription(f.ctx, created.ID, name); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("RenameSubscription(%q) = %v, want invalid", name, err)
		}
	}
	if sub := f.subscriptionByID(t, created.ID); sub.Name != "Codex subscription 2" {
		t.Errorf("a refused name changed the subscription: %+v", sub)
	}
}

func TestClaudeAccountSwitchAndEmailRepair(t *testing.T) {
	f := newFixture(t)
	alpha, beta := f.machine(t, "alpha"), f.machine(t, "beta")
	oldKey, newKey := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	detect := func(machine, key, email string) {
		t.Helper()
		if err := f.DetectSubscription(f.ctx, machine, "claude", key, "max", email); err != nil {
			t.Fatal(err)
		}
	}
	detect(alpha.ID, oldKey, "bob@example.com") // Previously mislabeled by stale metadata.
	detect(beta.ID, oldKey, "alice@example.com")
	oldID, err := f.ResolveSubscription(f.ctx, alpha.ID, "claude", oldKey, "max")
	if err != nil || oldID == nil {
		t.Fatal("old subscription missing", err)
	}
	lane := f.started(t, alpha.ID, "", 1)
	minute := f.ms() / 60000 * 60000
	if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: alpha.ID, Provider: "claude", LaneID: &lane.LaneID, MinuteAt: minute, InputTokens: 17, SubscriptionID: oldID}); err != nil {
		t.Fatal(err)
	}
	detect(alpha.ID, newKey, "bob@example.com")
	newID, err := f.ResolveSubscription(f.ctx, alpha.ID, "claude", newKey, "max")
	if err != nil || newID == nil || *newID == *oldID {
		t.Fatal("machine did not switch", err)
	}
	subs, err := f.ListSubscriptions(f.ctx)
	if err != nil || len(subs) != 2 {
		t.Fatal("expected two accounts", err)
	}
	for _, sub := range subs {
		want := "alice@example.com"
		if sub.ID == *newID {
			want = "bob@example.com"
		}
		if sub.Email == nil || *sub.Email != want || sub.Name != want {
			t.Fatalf("wrong label: %+v", sub)
		}
	}
	usage, err := f.SubscriptionUsage(f.ctx, store.SeriesQuery{From: minute, To: minute + 60000, StepMs: 60000})
	if err != nil || len(usage) != 1 || usage[0].SubscriptionID != *oldID || usage[0].Tokens != 17 {
		t.Fatalf("history changed: %+v %v", usage, err)
	}
	betaID, err := f.ResolveSubscription(f.ctx, beta.ID, "claude", oldKey, "max")
	if err != nil || betaID == nil || *betaID != *oldID {
		t.Fatal("other machine moved", err)
	}
}

// currentWindows is CurrentProviderWindows keyed by machine name, provider and window, each key once.
func (f *fixture) currentWindows(t *testing.T, names map[string]string) map[string]store.ProviderWindow {
	t.Helper()
	rows, err := f.CurrentProviderWindows(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]store.ProviderWindow{}
	for _, row := range rows {
		k := names[row.MachineID] + "/" + row.Provider + "/" + row.WindowName
		if _, dup := got[k]; dup {
			t.Fatalf("two readings of %s: %+v", k, rows)
		}
		got[k] = row
	}
	return got
}

// Readings of one account observed at the same instant by two machines, with different resets: every machine on
// the account gets the one of the lowest machine ID, every time, and neither is mixed with the other's columns.
// An unattributed reading at that instant stays its reporter's.
func TestCurrentProviderWindowsAtTheSameInstant(t *testing.T) {
	f := newFixture(t)
	alpha, beta, gamma := f.machine(t, "alpha"), f.machine(t, "beta"), f.machine(t, "gamma")
	account, err := f.CreateSubscription(f.ctx, "claude", "Shared login")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{alpha.ID, beta.ID} {
		if err := f.AssignSubscription(f.ctx, m, "claude", account.ID); err != nil {
			t.Fatal(err)
		}
	}
	at := f.ms()
	read := func(machine string, sub *string, pct float64, resets int64) {
		t.Helper()
		w := store.ProviderWindow{MachineID: machine, SubscriptionID: sub, Provider: "claude", WindowName: "weekly",
			UsedPct: pct, ResetsAt: &resets, Source: store.SourceStatusline, ObservedAt: at}
		if stored, err := f.RecordProviderWindow(f.ctx, w); err != nil || !stored {
			t.Fatalf("store reading: %t, %v", stored, err)
		}
	}
	read(alpha.ID, &account.ID, 40, at+3_600_000)
	read(beta.ID, &account.ID, 70, at+7_200_000)
	read(gamma.ID, nil, 90, at+10_800_000)
	first, want := alpha.ID, store.ProviderWindow{UsedPct: 40, ResetsAt: ptr(at + 3_600_000)}
	if beta.ID < alpha.ID {
		first, want = beta.ID, store.ProviderWindow{UsedPct: 70, ResetsAt: ptr(at + 7_200_000)}
	}
	names := map[string]string{alpha.ID: "alpha", beta.ID: "beta", gamma.ID: "gamma"}
	for range 3 {
		got := f.currentWindows(t, names)
		if len(got) != 3 {
			t.Fatalf("current windows = %+v, want alpha, beta and gamma's weekly", got)
		}
		for _, name := range []string{"alpha", "beta"} {
			w := got[name+"/claude/weekly"]
			if w.UsedPct != want.UsedPct || w.ResetsAt == nil || *w.ResetsAt != *want.ResetsAt || w.ObservedAt != at ||
				w.SubscriptionID == nil || *w.SubscriptionID != account.ID {
				t.Fatalf("%s's weekly = %+v, want the reading of %s (%v%%, resets %d)", name, w, names[first],
					want.UsedPct, *want.ResetsAt)
			}
		}
		if w := got["gamma/claude/weekly"]; w.UsedPct != 90 || w.ResetsAt == nil || *w.ResetsAt != at+10_800_000 ||
			w.SubscriptionID != nil {
			t.Fatalf("gamma's weekly = %+v, want its own unattributed reading", w)
		}
	}
}

// Interleaved readings of two providers, two accounts of one provider and an unattributed machine: each machine gets
// the newest reading of its own account per provider and window, never a newer one of another account, another
// provider or another machine's unattributed readings, and a machine on an account does not get its own
// unattributed readings of that provider.
func TestCurrentProviderWindowsKeepProvidersAndAccountsApart(t *testing.T) {
	f := newFixture(t)
	alpha, beta, gamma := f.machine(t, "alpha"), f.machine(t, "beta"), f.machine(t, "gamma")
	sub := func(provider, name string) string {
		t.Helper()
		s, err := f.CreateSubscription(f.ctx, provider, name)
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	claudeA, claudeB, codexA := sub("claude", "Login A"), sub("claude", "Login B"), sub("codex", "Login A")
	for _, a := range []struct{ machine, provider, sub string }{
		{alpha.ID, "claude", claudeA}, {beta.ID, "claude", claudeB}, {alpha.ID, "codex", codexA},
	} {
		if err := f.AssignSubscription(f.ctx, a.machine, a.provider, a.sub); err != nil {
			t.Fatal(err)
		}
	}
	start := f.ms()
	step := int64(0)
	read := func(machine, provider, window string, sub *string, pct float64) {
		t.Helper()
		step += 120_000 // apart enough that the one-per-minute rule keeps every reading
		source := store.SourceStatusline
		if provider == "codex" {
			source = store.SourceCodexTokenCount
		}
		w := store.ProviderWindow{MachineID: machine, SubscriptionID: sub, Provider: provider, WindowName: window,
			UsedPct: pct, Source: source, ObservedAt: start + step}
		if stored, err := f.RecordProviderWindow(f.ctx, w); err != nil || !stored {
			t.Fatalf("store reading: %t, %v", stored, err)
		}
	}
	read(alpha.ID, "claude", "weekly", &claudeA, 10)
	read(beta.ID, "claude", "weekly", &claudeB, 50)
	read(alpha.ID, "codex", "weekly", &codexA, 30)
	read(alpha.ID, "claude", "weekly", &claudeA, 11) // A's newest weekly
	read(gamma.ID, "claude", "weekly", nil, 99)      // gamma's, newer than every account's
	read(beta.ID, "claude", "five_hour", &claudeB, 5)
	read(beta.ID, "claude", "weekly", &claudeB, 51) // B's newest weekly
	read(alpha.ID, "codex", "weekly", nil, 77)      // alpha is on a codex account: not its codex weekly
	read(beta.ID, "codex", "weekly", nil, 66)       // beta is on none: its own
	read(alpha.ID, "codex", "weekly", &codexA, 31)  // the codex account's newest
	read(gamma.ID, "claude", "five_hour", nil, 1)
	got := f.currentWindows(t, map[string]string{alpha.ID: "alpha", beta.ID: "beta", gamma.ID: "gamma"})
	want := map[string]float64{
		"alpha/claude/weekly": 11, "alpha/codex/weekly": 31,
		"beta/claude/weekly": 51, "beta/claude/five_hour": 5, "beta/codex/weekly": 66,
		"gamma/claude/weekly": 99, "gamma/claude/five_hour": 1,
	}
	if len(got) != len(want) {
		t.Fatalf("current windows = %+v, want %v", got, want)
	}
	for k, pct := range want {
		if w, ok := got[k]; !ok || w.UsedPct != pct {
			t.Fatalf("%s = %+v, want %v%% (all: %+v)", k, w, pct, got)
		}
	}
}

// CurrentProviderWindows runs on every atc hosts, launch ceiling and role ranking: none of its statements may scan
// the window history, which keeps 400 days of readings (data-model.md). Checked on SQLite, whose plan does not
// depend on table statistics; on Postgres the per-group statements have constant anchors for the same reason.
func TestCurrentProviderWindowsSeekRatherThanScan(t *testing.T) {
	if storetest.Backend() != "sqlite" {
		t.Skip("plan shape is checked on SQLite")
	}
	type statement struct {
		query string
		args  []any
	}
	var sent []statement
	record := false
	clock := storetest.NewClock(t0)
	f := &fixture{
		Store: storetest.New(t, store.WithClock(clock.Now), store.WithQueryHook(func(_ context.Context, q string, args []any) {
			if record {
				sent = append(sent, statement{q, args})
			}
		})),
		clock: clock,
		ctx:   context.Background(),
	}
	alpha, beta := f.machine(t, "alpha"), f.machine(t, "beta")
	account, err := f.CreateSubscription(f.ctx, "claude", "Login")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.AssignSubscription(f.ctx, alpha.ID, "claude", account.ID); err != nil {
		t.Fatal(err)
	}
	for i, r := range []struct {
		machine string
		sub     *string
	}{{alpha.ID, &account.ID}, {beta.ID, nil}} {
		w := store.ProviderWindow{MachineID: r.machine, SubscriptionID: r.sub, Provider: "claude", WindowName: "weekly",
			UsedPct: 1, Source: store.SourceStatusline, ObservedAt: f.ms() + int64(i)}
		if _, err := f.RecordProviderWindow(f.ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	record = true
	if _, err := f.CurrentProviderWindows(f.ctx); err != nil {
		t.Fatal(err)
	}
	record = false
	if len(sent) < 3 {
		t.Fatalf("sent %d statements, want the group list and one per group", len(sent))
	}
	// Every step that reads provider_windows seeks one group's readings: the account's or the machine's index by its
	// group, or the primary key down to the instant. A search by provider and window alone walks a window's history.
	reads := regexp.MustCompile(`^(SCAN|SEARCH) (pw|r|t|provider_windows)\b`)
	byInstant := regexp.MustCompile(`USING (COVERING )?INDEX sqlite_autoindex_provider_windows_1 \(provider=\? AND window_name=\? AND observed_at=\?`)
	byAccount := regexp.MustCompile(`USING (COVERING )?INDEX provider_windows_subscription \(subscription_id=\? AND provider=\?`)
	byMachine := regexp.MustCompile(`USING (COVERING )?INDEX provider_windows_unattributed \(machine_id=\? AND provider=\?`)
	// A change in SQLite's plan wording would match no step at all and pass silently, so each group's index must be seen.
	seen := map[*regexp.Regexp]bool{}
	for _, s := range sent {
		plan, err := f.QueryPlan(f.ctx, s.query, s.args...)
		if err != nil {
			t.Fatal(err)
		}
		group := byAccount
		if strings.Contains(s.query, "subscription_id IS NULL") {
			group = byMachine
		}
		for _, step := range plan {
			if group.MatchString(step) {
				seen[group] = true
			}
			if reads.MatchString(step) && !byInstant.MatchString(step) && !group.MatchString(step) {
				t.Fatalf("a statement reads provider_windows beyond one group (%s):\n%s\n%s", step,
					strings.Join(plan, "\n"), s.query)
			}
		}
	}
	if !seen[byAccount] || !seen[byMachine] {
		t.Fatalf("plan steps seen: by account %v, by machine %v; want both (has the plan wording changed?)", seen[byAccount], seen[byMachine])
	}
}
