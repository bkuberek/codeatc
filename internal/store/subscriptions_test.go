package store_test

import (
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestSubscriptionDetectionOverridesMergesAndHistoricalAttribution(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "UTC")
	alpha := f.machine(t, "alpha")
	beta := f.machine(t, "beta")
	key := strings.Repeat("ab", 32)
	otherKey := strings.Repeat("cd", 32)
	if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", key, "pro"); err != nil {
		t.Fatal(err)
	}
	if err := f.DetectSubscription(f.ctx, beta.ID, "codex", key, "pro"); err != nil {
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
	if err := f.DetectSubscription(f.ctx, beta.ID, "codex", otherKey, "plus"); err != nil {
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
	if err := f.DetectSubscription(f.ctx, alpha.ID, "codex", "", ""); err != nil {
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
	if err := f.DetectSubscription(f.ctx, alpha.ID, "claude", strings.Repeat("ab", 32), "max"); err != nil {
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
			if err := f.DetectSubscription(f.ctx, alpha.ID, provider, key, "pro"); err != nil {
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
			if err := f.DetectSubscription(f.ctx, alpha.ID, provider, "", ""); err != nil {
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
