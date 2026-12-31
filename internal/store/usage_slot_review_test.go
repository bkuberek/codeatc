package store_test

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestUsageSlotCutoverIgnoresStrayOldMinute(t *testing.T) {
	f := beforeUsageSlots(t)
	f.zone(t, "America/New_York")
	f.clock.Set(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	for _, day := range []string{"2026-11-01", "2026-11-05", "2026-11-10"} {
		if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: "alpha", Provider: "claude", Model: "example", Day: day, Source: store.SourceRollup, InputTokens: 1000}); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []struct {
		day    string
		tokens int
	}{{"2026-10-01", 999}, {"2026-12-01", 1205}} {
		at, _ := time.Parse(time.DateOnly, u.day)
		if err := f.RawExec(f.ctx, `INSERT INTO usage_minute(machine_id,provider,model,minute_at,input_tokens) VALUES('alpha','claude','example',$1,$2)`, at.UnixMilli(), u.tokens); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
	var tokens int64
	for _, r := range rows {
		tokens += r.InputTokens
	}
	info, e := f.UsageSlotMigration(f.ctx)
	want := store.DayStart(f.clock.Now().Add(-30*24*time.Hour-time.Millisecond), "America/New_York")
	if err != nil || e != nil || tokens != 4205 || info == nil || info.CutoverAt != want || info.LegacyDays != 3 {
		t.Fatalf("tokens=%d cutover=%+v errors=%v/%v", tokens, info, err, e)
	}
}

// These are the pre-slot rollup's VALUES day ranges and sum() projection. Run
// before migration so the comparison exercises the actual backfill, not ingestion.
func TestUsageSlotBackfillMatchesOriginalDailyRollup(t *testing.T) {
	for _, c := range []struct{ zone, day string }{
		{"America/New_York", "2026-03-08"}, {"America/New_York", "2026-11-01"},
		{"Europe/Berlin", "2026-03-29"}, {"Asia/Kathmandu", "2026-12-01"},
		{"Australia/Lord_Howe", "2026-10-04"}, {"Pacific/Chatham", "2026-09-27"}, {"Asia/Beirut", "2026-10-25"},
	} {
		t.Run(c.zone+"/"+c.day, func(t *testing.T) {
			f := beforeUsageSlots(t)
			f.zone(t, c.zone)
			loc, _ := time.LoadLocation(c.zone)
			start, _ := time.ParseInLocation(time.DateOnly, c.day, loc)
			start = start.AddDate(0, 0, -1)
			end := start.AddDate(0, 0, 3)
			f.clock.Set(end.AddDate(0, 0, 1))
			if err := f.InTx(f.ctx, func(ctx context.Context, tx *store.Tx) error {
				for at := start; at.Before(end); at = at.Add(7 * time.Minute) {
					if err := tx.RawExec(ctx, `INSERT INTO usage_minute(machine_id,provider,model,minute_at,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,cost_usd) VALUES('alpha','claude','example',$1,1,2,3,4,0.25)`, at.UnixMilli()); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
				if err := f.RawExec(f.ctx, `WITH days(day,from_ms,to_ms) AS (VALUES($1::date,$2::bigint,$3::bigint))
INSERT INTO usage_daily(machine_id,provider,day,model,source,input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,cost_estimate_usd,updated_at)
SELECT u.machine_id,u.provider,d.day,u.model,'rollup',sum(u.input_tokens),sum(u.output_tokens),sum(u.cache_read_tokens),sum(u.cache_creation_tokens),sum(u.cost_usd),1
FROM usage_minute u JOIN days d ON u.minute_at>=d.from_ms AND u.minute_at<d.to_ms GROUP BY 1,2,3,4`, day.Format(time.DateOnly), day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli()); err != nil {
					t.Fatal(err)
				}
			}
			type totals struct {
				input, output, read, creation int64
				cost                          float64
			}
			want := map[string]totals{}
			for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
				var v totals
				if err := f.RawQueryRow(f.ctx, `SELECT input_tokens,output_tokens,cache_read_tokens,cache_creation_tokens,cost_estimate_usd FROM usage_daily WHERE day=$1::date`, day.Format(time.DateOnly)).Scan(&v.input, &v.output, &v.read, &v.creation, &v.cost); err != nil {
					t.Fatal(err)
				}
				want[day.Format(time.DateOnly)] = v
			}
			if err := f.Migrate(f.ctx); err != nil {
				t.Fatal(err)
			}
			rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]totals{}
			for _, r := range rows {
				if r.CostEstimateUSD == nil {
					t.Fatal("cost lost")
				}
				got[r.Day] = totals{r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheCreationTokens, *r.CostEstimateUSD}
			}
			if !maps.Equal(got, want) {
				t.Fatalf("backfill=%v old rollup=%v", got, want)
			}
		})
	}
}

func TestUsageSlotLabelsFollowStoredMinuteImmediately(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "UTC")
	u := store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: t0.UnixMilli() / 60000 * 60000, InputTokens: 10}
	for _, project := range []*string{nil, new("example"), new("other")} {
		u.ProjectID = project
		if err := f.AddUsageMinute(f.ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	var tokens int64
	if err := f.RawQueryRow(f.ctx, `SELECT sum(input_tokens) FROM usage_slot WHERE project_id='example'`).Scan(&tokens); err != nil || tokens != 30 {
		t.Fatalf("stored project tokens=%d,%v", tokens, err)
	}
	for _, project := range []string{"", "other"} {
		if err := f.RawQueryRow(f.ctx, `SELECT coalesce(sum(input_tokens),0) FROM usage_slot WHERE project_id=$1`, project).Scan(&tokens); err != nil || tokens != 0 {
			t.Fatalf("project %q tokens=%d,%v", project, tokens, err)
		}
	}
}

func TestCcusageOnlyHistoryRemainsInStatsAndSubscriptions(t *testing.T) {
	f := newFixture(t)
	f.zone(t, "UTC")
	if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: "alpha", Provider: "claude", Model: "example", Day: "2026-10-01", Source: store.SourceCcusage, InputTokens: 999, CcusageVersion: new("20")}); err != nil {
		t.Fatal(err)
	}
	rows, err := f.StatsMachineDays(f.ctx, "alpha", "2026-10-01", "2026-10-02")
	if err != nil || sumTokens(rows) != 999 {
		t.Fatalf("stats=%v,%v", rows, err)
	}
	start, _ := time.Parse(time.DateOnly, "2026-10-01")
	subs, err := f.SubscriptionUsage(f.ctx, store.SeriesQuery{From: start.UnixMilli(), To: start.AddDate(0, 0, 1).UnixMilli(), StepMs: store.StepSlot})
	if err != nil || len(subs) != 1 || subs[0].Tokens != 999 || subs[0].SubscriptionID != "" {
		t.Fatalf("subscriptions=%v,%v", subs, err)
	}
	if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: "alpha", Provider: "claude", MinuteAt: start.AddDate(0, 0, 1).UnixMilli(), InputTokens: 7}); err != nil {
		t.Fatal(err)
	}
	if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: "alpha", Provider: "claude", Model: "example", Day: "2026-10-03", Source: store.SourceCcusage, InputTokens: 9001, CcusageVersion: new("20")}); err != nil {
		t.Fatal(err)
	}
	stats, err := f.StatsMachineDays(f.ctx, "alpha", "2026-10-01", "2026-10-04")
	if err != nil || sumTokens(stats) != 1006 {
		t.Fatalf("post-telemetry gap filled by ccusage: %v,%v", stats, err)
	}
	subs, err = f.SubscriptionUsage(f.ctx, store.SeriesQuery{From: start.UnixMilli(), To: start.AddDate(0, 0, 3).UnixMilli(), StepMs: store.StepSlot})
	if err != nil || len(subs) != 1 || subs[0].Tokens != 1006 {
		t.Fatalf("post-telemetry subscription gap: %v,%v", subs, err)
	}

	t.Run("legacy rollup wins across models", func(t *testing.T) {
		f := beforeUsageSlots(t)
		f.zone(t, "UTC")
		for _, row := range []store.UsageDaily{
			{MachineID: "alpha", Provider: "claude", Model: "example", Day: "2026-11-01", Source: store.SourceRollup, InputTokens: 100},
			{MachineID: "alpha", Provider: "claude", Model: "all", Day: "2026-11-01", Source: store.SourceCcusage, InputTokens: 9001, CcusageVersion: new("20")},
		} {
			if err := f.UpsertUsageDaily(f.ctx, row); err != nil {
				t.Fatal(err)
			}
		}
		live, _ := time.Parse(time.DateOnly, "2026-12-01")
		if err := f.RawExec(f.ctx, `INSERT INTO usage_minute(machine_id,provider,model,minute_at,input_tokens) VALUES('alpha','claude','example',$1,7)`, live.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if err := f.Migrate(f.ctx); err != nil {
			t.Fatal(err)
		}
		from, _ := time.Parse(time.DateOnly, "2026-11-01")
		rows, err := f.SubscriptionUsage(f.ctx, store.SeriesQuery{From: from.UnixMilli(), To: live.AddDate(0, 0, 1).UnixMilli(), StepMs: store.StepSlot})
		if err != nil || len(rows) != 1 || rows[0].Tokens != 107 {
			t.Fatalf("legacy sources double counted: %v,%v", rows, err)
		}
	})

	t.Run("ccusage-only upgrade accepts current telemetry", func(t *testing.T) {
		f := beforeUsageSlots(t)
		f.zone(t, "UTC")
		future := f.clock.Now().AddDate(0, 0, 1).Format(time.DateOnly)
		if err := f.UpsertUsageDaily(f.ctx, store.UsageDaily{MachineID: "alpha", Provider: "claude", Model: "example", Day: future, Source: store.SourceCcusage, InputTokens: 9001, CcusageVersion: new("20")}); err != nil {
			t.Fatal(err)
		}
		if err := f.Migrate(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: "alpha", Provider: "claude", MinuteAt: f.ms() / 60000 * 60000, InputTokens: 10}); err != nil {
			t.Fatal(err)
		}
		rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{Source: store.SourceRollup})
		if err != nil || len(rows) != 1 || rows[0].InputTokens != 10 {
			t.Fatalf("ccusage-only cutover hid new telemetry: %v,%v", rows, err)
		}
	})

}

func TestDisplayDayStartsAtFirstInstantAfterSkippedMidnight(t *testing.T) {
	for _, c := range []struct{ zone, day string }{{"America/Santiago", "2026-09-06"}, {"America/Havana", "2026-03-08"}} {
		t.Run(fmt.Sprint(c.zone), func(t *testing.T) {
			f := newFixture(t)
			f.zone(t, c.zone)
			loc, _ := time.LoadLocation(c.zone)
			noon, _ := time.ParseInLocation("2006-01-02 15:04", c.day+" 12:00", loc)
			start := store.DayStart(noon, c.zone)
			if time.UnixMilli(start).In(loc).Format(time.DateOnly) != c.day || time.UnixMilli(start-1).In(loc).Format(time.DateOnly) == c.day {
				t.Fatal("not the first instant of date")
			}
			if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: "alpha", Provider: "claude", MinuteAt: start, InputTokens: 7}); err != nil {
				t.Fatal(err)
			}
			rows, err := f.ListUsageDaily(f.ctx, store.UsageDailyFilter{FromDay: c.day, ToDay: c.day})
			if err != nil || len(rows) != 1 || rows[0].FromMs != start || rows[0].InputTokens != 7 {
				t.Fatalf("days=%v,%v", rows, err)
			}
		})
	}
}

func TestExpiringSlotRepairAllowsWritesAndSerializesSameDay(t *testing.T) {
	storetest.RequirePostgres(t, "it verifies independent advisory lock scopes")
	f := beforeUsageSlots(t)
	f.zone(t, "UTC")
	at := store.DayStart(t0.AddDate(0, 0, -29), "UTC")
	if err := f.RawExec(f.ctx, `INSERT INTO usage_minute(machine_id,provider,model,minute_at,input_tokens) VALUES('alpha','claude','example',$1,10)`, at); err != nil {
		t.Fatal(err)
	}
	if err := f.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(t0.AddDate(0, 0, 2))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	repairing, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	s, err := store.Open(ctx, f.DatabaseURL(), store.WithClock(f.clock.Now), store.WithQueryHook(func(ctx context.Context, sql string, _ []any) {
		if strings.Contains(sql, "FROM usage_minute WHERE minute_at >= $1 AND minute_at < $3") {
			close(repairing)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	repaired := make(chan error, 1)
	go func() { _, err := s.RollupUsageDaily(ctx); repaired <- err }()
	select {
	case <-repairing:
	case <-ctx.Done():
		t.Fatal("repair did not reach its day batch")
	}
	// These both require the global events lock, while repair holds only its day lock.
	if err := f.SetSetting(ctx, store.SettingDefaultWorkerCap, 3, owner); err != nil {
		t.Fatal("owner write blocked by repair:", err)
	}
	if err := f.AddUsageMinute(ctx, store.UsageMinute{MachineID: "alpha", Provider: "claude", MinuteAt: t0.UnixMilli(), InputTokens: 1}); err != nil {
		t.Fatal("current upload blocked by repair:", err)
	}
	attempting := make(chan struct{})
	writer, err := store.Open(ctx, f.DatabaseURL(), store.WithQueryHook(func(_ context.Context, sql string, _ []any) {
		if strings.Contains(sql, "pg_advisory_xact_lock(7843") {
			close(attempting)
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	written := make(chan error, 1)
	go func() {
		written <- writer.AddUsageMinute(ctx, store.UsageMinute{MachineID: "alpha", Provider: "claude", Model: "example", MinuteAt: at, InputTokens: 7})
	}()
	select {
	case <-attempting:
	case <-ctx.Done():
		t.Fatal("same-day writer did not reach its lock")
	}
	unblock()
	if err := <-repaired; err != nil {
		t.Fatal(err)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	var tokens int64
	if err := f.RawQueryRow(ctx, `SELECT sum(input_tokens) FROM usage_slot WHERE slot_at=$1`, at).Scan(&tokens); err != nil || tokens != 17 {
		t.Fatalf("repair lost concurrent delta: %d,%v", tokens, err)
	}
}
