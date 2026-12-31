package store_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestUTCSlotsKeepDisplayDaysAcrossDSTAndFractionalOffsets(t *testing.T) {
	for _, c := range []struct {
		zone, day string
		hours     int
	}{
		{"America/New_York", "2026-03-08", 23}, {"America/New_York", "2026-11-01", 25},
		{"Europe/Berlin", "2026-03-29", 23}, {"Europe/Berlin", "2026-10-25", 25},
		{"Asia/Kolkata", "2026-12-10", 24}, {"Asia/Kathmandu", "2026-12-10", 24},
	} {
		t.Run(c.zone+"/"+c.day, func(t *testing.T) {
			f := newFixture(t)
			f.zone(t, c.zone)
			loc, _ := time.LoadLocation(c.zone)
			start, _ := time.ParseInLocation(time.DateOnly, c.day, loc)
			end := start.AddDate(0, 0, 1)
			if end.Sub(start) != time.Duration(c.hours)*time.Hour {
				t.Fatal("incorrect day fixture")
			}
			var minutes []store.UsageMinute
			for at := start; at.Before(end); at = at.Add(15 * time.Minute) {
				minutes = append(minutes, store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: at.UnixMilli(), InputTokens: 1, ReasoningTokens: 2})
			}
			minutes = append(minutes, store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: start.Add(-time.Minute).UnixMilli(), InputTokens: 1000}, store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: end.UnixMilli(), InputTokens: 2000})
			if err := f.SeedUsageMinutes(f.ctx, minutes); err != nil {
				t.Fatal(err)
			}
			rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{FromDay: c.day, ToDay: c.day, Source: store.SourceRollup})
			if err != nil || len(rows) != 1 || rows[0].InputTokens != int64(c.hours*4) || rows[0].FromMs != start.UnixMilli() || rows[0].ToMs != end.UnixMilli() {
				t.Fatalf("display day = %+v, %v", rows, err)
			}
			for _, zone := range []string{"UTC", "Asia/Kathmandu", c.zone, "America/New_York", c.zone} {
				f.zone(t, zone)
				all, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
				var tokens int64
				for _, r := range all {
					tokens += r.InputTokens
				}
				if err != nil || tokens != int64(c.hours*4+3000) {
					t.Fatalf("zone %s changes total: %d, %v", zone, tokens, err)
				}
			}
		})
	}
}

func beforeUsageSlots(t *testing.T) *fixture {
	t.Helper()
	clock := storetest.NewClock(t0)
	st := storetest.OpenUnmigrated(t, store.WithClock(clock.Now))
	migrations, err := store.EmbeddedMigrations()
	if strings.HasPrefix(st.DatabaseURL(), "sqlite:") {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range migrations {
		if m.Version() == 43 {
			if err := st.MigrateWith(t.Context(), migrations[:i]); err != nil {
				t.Fatal(err)
			}
			return &fixture{Store: st, clock: clock, ctx: t.Context()}
		}
	}
	t.Fatal("missing migration 0043")
	return nil
}

func TestUsageSlotMigrationBackfillsExactlyAndKeepsLegacyCoverage(t *testing.T) {
	f := beforeUsageSlots(t)
	f.zone(t, "Asia/Kathmandu")
	loc, _ := time.LoadLocation("Asia/Kathmandu")
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)
	for i := range 3 {
		if err := f.RawExec(f.ctx, `INSERT INTO usage_minute(machine_id,provider,provider_session_id,model,minute_at,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,reasoning_tokens,cost_usd)
 VALUES('alpha','claude','example','example',$1,$2,$3,$4,$5,$6,$7)`, start.Add(time.Duration(i)*time.Minute).UnixMilli(), 10*(i+1), 20*(i+1), 30*(i+1), 40*(i+1), 5*(i+1), float64(i+1)/10); err != nil {
			t.Fatal(err)
		}
	}
	for _, day := range []string{"2026-11-30", "2026-12-01"} {
		if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: "alpha", Provider: "claude", Model: "example", Day: day, Source: store.SourceRollup, InputTokens: 60, OutputTokens: 120, CacheReadTokens: 180, CacheCreationTokens: 240, CostEstimateUSD: new(0.6)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		info, err := f.UsageSlotMigration(f.ctx)
		if err != nil || info == nil || info.CutoverAt != start.UnixMilli() || info.LegacyDays != 1 || info.TimeZone != "Asia/Kathmandu" {
			t.Fatalf("cutover = %+v, %v", info, err)
		}
		rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
		if err != nil || len(rows) != 2 {
			t.Fatalf("days = %+v, %v", rows, err)
		}
		if !rows[0].Legacy || rows[0].TimeZone != "Asia/Kathmandu" || rows[0].FromMs != start.AddDate(0, 0, -1).UnixMilli() || rows[0].ToMs != start.UnixMilli() {
			t.Fatalf("legacy coverage = %+v", rows[0])
		}
		r := rows[1]
		if r.Legacy || r.InputTokens != 60 || r.OutputTokens != 120 || r.CacheReadTokens != 180 || r.CacheCreationTokens != 240 || r.CostEstimateUSD == nil || !approx(*r.CostEstimateUSD, 0.6) {
			t.Fatalf("backfill changed totals: %+v", r)
		}
		var reasoning int64
		if err := f.RawQueryRow(f.ctx, "SELECT sum(reasoning_tokens) FROM usage_slot").Scan(&reasoning); err != nil || reasoning != 30 {
			t.Fatalf("reasoning = %d, %v", reasoning, err)
		}
		if err := f.Migrate(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.zone(t, "America/New_York")
	rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
	var legacy int
	for _, r := range rows {
		if r.Legacy {
			legacy++
			if r.Day != "2026-11-30" || r.TimeZone != "Asia/Kathmandu" || r.ToMs != start.UnixMilli() {
				t.Fatalf("legacy was regrouped: %+v", r)
			}
		}
	}
	if err != nil || legacy != 1 {
		t.Fatalf("legacy after zone change = %d, %v", legacy, err)
	}
}

func TestUsageSlotMigrationRecordsPartialFirstSlot(t *testing.T) {
	f := beforeUsageSlots(t)
	f.zone(t, "Asia/Kathmandu")
	loc, _ := time.LoadLocation("Asia/Kathmandu")
	start := time.Date(1900, 1, 1, 0, 0, 0, 0, loc)
	f.clock.Set(start.AddDate(0, 0, 2))
	// This historical offset includes seconds and does not align with a UTC slot.
	minute := start.UnixMilli() / 60000 * 60000
	if minute < start.UnixMilli() {
		minute += 60000
	}
	if err := f.RawExec(f.ctx, `INSERT INTO usage_minute(machine_id,provider,model,minute_at,input_tokens) VALUES('alpha','claude','example',$1,7)`, minute); err != nil {
		t.Fatal(err)
	}
	if err := f.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	var slot, from, to, tokens int64
	if err := f.RawQueryRow(f.ctx, "SELECT slot_at,from_ms,to_ms,input_tokens FROM usage_slot").Scan(&slot, &from, &to, &tokens); err != nil {
		t.Fatal(err)
	}
	if slot%store.StepSlot != 0 || from != start.UnixMilli() || from <= slot || to != slot+store.StepSlot || tokens != 7 {
		t.Fatalf("partial coverage: slot=%d from=%d to=%d tokens=%d", slot, from, to, tokens)
	}
}

func TestUTCSlotsSurviveWholeUTCDayMinuteRetentionAndLateUsage(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "Asia/Kathmandu")
	cutoff, err := store.UsageMinuteCutoff(f.clock.Now(), "Asia/Kathmandu")
	if err != nil || cutoff%(24*time.Hour).Milliseconds() != 0 {
		t.Fatalf("UTC cutoff = %d, %v", cutoff, err)
	}
	for _, at := range []int64{cutoff - 60000, cutoff, cutoff + 60000} {
		if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: at, InputTokens: 10}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.RunRetention(f.ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, "usage_minute", ""); n != 2 {
		t.Fatalf("raw minutes = %d", n)
	}
	if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: cutoff - 60000, InputTokens: 5}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := f.RunRetention(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	var total int64
	if err := f.RawQueryRow(f.ctx, "SELECT sum(input_tokens) FROM usage_slot").Scan(&total); err != nil || total != 35 {
		t.Fatalf("retained slots = %d tokens, %v", total, err)
	}
	f.clock.Set(f.clock.Now().AddDate(5, 0, 0))
	if _, err := f.RunRetention(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.RawQueryRow(f.ctx, "SELECT sum(input_tokens) FROM usage_slot").Scan(&total); err != nil || total != 35 {
		t.Fatalf("indefinite slots = %d, %v", total, err)
	}
}

func TestSlotAndMinuteWritesRollbackTogether(t *testing.T) {
	f := newFixture(t)
	err := f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.AddUsageMinute(ctx, store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: t0.UnixMilli(), InputTokens: 10}); err != nil {
			return err
		}
		return context.Canceled
	})
	if err == nil || f.count(t, "usage_slot", "") != 0 || f.count(t, "usage_minute", "") != 0 {
		t.Fatalf("partial usage transaction: %v", err)
	}
}

func TestSlotSubscriptionsKeepLegacyAndMergedAttributionAcrossZones(t *testing.T) {
	f := beforeUsageSlots(t)
	f.zone(t, "Europe/Berlin")
	a, err := f.CreateSubscription(f.ctx, "claude", "Example alpha")
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.CreateSubscription(f.ctx, "claude", "Example beta")
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("Europe/Berlin")
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)
	if err := f.RawExec(f.ctx, `INSERT INTO usage_subscription_daily(machine_id,provider,day,subscription_id,project_id,lane_id,from_ms,to_ms,tokens,cost_usd)
 VALUES('alpha','claude','2026-11-30',$1,'example','legacy-lane',$2,$3,11,NULL)`, a.ID, start.AddDate(0, 0, -1).UnixMilli(), start.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{a.ID, b.ID} {
		if err := f.RawExec(f.ctx, `INSERT INTO usage_minute(machine_id,provider,provider_session_id,model,minute_at,subscription_id,subscription_bucket,input_tokens,project_id)
 VALUES('alpha','claude','example','example',$1,$2,$2,$3,'example')`, start.Add(time.Duration(i)*time.Minute).UnixMilli(), id, (i+1)*10); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	query := store.SeriesQuery{From: start.AddDate(0, 0, -2).UnixMilli(), To: start.AddDate(0, 0, 1).UnixMilli(), StepMs: store.StepSlot, Project: "example"}
	check := func(wantA, wantB int64) {
		t.Helper()
		rows, err := f.SubscriptionUsage(f.ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]int64{}
		for _, r := range rows {
			got[r.SubscriptionID] = r.Tokens
		}
		if got[a.ID] != wantA || got[b.ID] != wantB {
			t.Fatalf("subscription totals = %v, want %d/%d", got, wantA, wantB)
		}
	}
	check(21, 20)
	for _, zone := range []string{"Asia/Kathmandu", "America/New_York", "Europe/Berlin"} {
		f.zone(t, zone)
		check(21, 20)
	}
	if err := f.MergeSubscriptions(f.ctx, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	check(0, 41)
	f.clock.Set(start.AddDate(0, 2, 0))
	if _, err := f.RunRetention(f.ctx); err != nil {
		t.Fatal(err)
	}
	check(0, 41)
}

func TestUsageSlotMigrationRollsBackSchemaAndRetries(t *testing.T) {
	f := beforeUsageSlots(t)
	f.zone(t, "UTC")
	if err := f.RawExec(f.ctx, `INSERT INTO usage_minute(machine_id,provider,model,minute_at,input_tokens) VALUES('alpha','claude','example',$1,5)`, t0.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := f.RawExec(f.ctx, `UPDATE console_settings SET value=$1::jsonb WHERE key='time_zone'`, `"Invalid/Example"`); err != nil {
		t.Fatal(err)
	}
	if err := f.Migrate(f.ctx); err == nil {
		t.Fatal("migration accepted an invalid stored zone")
	}
	if version, err := f.SchemaVersion(f.ctx); err != nil || version != 42 {
		t.Fatalf("failed migration version = %d, %v", version, err)
	}
	if slices.Contains(tableNames(t, f.Store), "usage_slot") {
		t.Fatal("failed migration left its schema behind")
	}
	if err := f.RawExec(f.ctx, `UPDATE console_settings SET value=$1::jsonb WHERE key='time_zone'`, `"UTC"`); err != nil {
		t.Fatal(err)
	}
	if err := f.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	var tokens int64
	if err := f.RawQueryRow(f.ctx, "SELECT sum(input_tokens) FROM usage_slot").Scan(&tokens); err != nil || tokens != 5 {
		t.Fatalf("retry = %d tokens, %v", tokens, err)
	}
}

func TestUsageSlotMigrationKeepsHistoryWithoutMinutes(t *testing.T) {
	f := beforeUsageSlots(t)
	f.zone(t, "Europe/Berlin")
	if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: "alpha", Provider: "claude", Model: "example", Day: "2026-11-30", Source: store.SourceRollup, InputTokens: 7}); err != nil {
		t.Fatal(err)
	}
	if err := f.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	info, err := f.UsageSlotMigration(f.ctx)
	if err != nil || info == nil || info.LegacyDays != 1 {
		t.Fatalf("history-only migration = %+v, %v", info, err)
	}
	f.zone(t, "Asia/Kathmandu")
	rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
	if err != nil || len(rows) != 1 || !rows[0].Legacy || rows[0].TimeZone != "Europe/Berlin" || rows[0].InputTokens != 7 {
		t.Fatalf("history-only days = %+v, %v", rows, err)
	}
}
