package journal_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

var t0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// clock is a settable clock.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func open(t *testing.T, options ...journal.Option) (*journal.Journal, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal.db")
	j, err := journal.Open(path, options...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.Close() })
	return j, path
}

func fact(occurredAt time.Time) journal.Entry {
	return journal.Entry{
		Type: protocol.EventSessionStopped, OccurredAt: occurredAt.UnixMilli(),
		LaneID: protocol.NewULID(), Generation: 1, Data: json.RawMessage(`{"mode":"graceful","end_reason":"stopped"}`),
	}
}

func rollup(minuteAt time.Time, padding int) journal.Entry {
	data, _ := json.Marshal(protocol.UsageMinute{
		MinuteAt: minuteAt.Truncate(time.Minute).UnixMilli(), Provider: protocol.ProviderClaude, Model: strings.Repeat("m", padding),
		InputTokens: 10,
	})
	return journal.Entry{Type: protocol.EventUsageMinute, OccurredAt: minuteAt.UnixMilli(), Data: data}
}

func mustAppend(t *testing.T, j *journal.Journal, e journal.Entry) protocol.Event {
	t.Helper()
	event, err := j.Append(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func pending(t *testing.T, j *journal.Journal, after int64) []protocol.Event {
	t.Helper()
	events, err := j.Pending(context.Background(), after, protocol.MaxBatchEvents, protocol.MaxBodyBytes)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func seqs(events []protocol.Event) []int64 {
	out := make([]int64, 0, len(events))
	for _, e := range events {
		out = append(out, e.Seq)
	}
	return out
}

func TestAppendNumbersEventsWithoutGaps(t *testing.T) {
	j, _ := open(t)
	for i := range 5 {
		event := mustAppend(t, j, fact(t0))
		if event.Seq != int64(i+1) {
			t.Fatalf("event %d got seq %d", i, event.Seq)
		}
		if !protocol.ValidULID(event.ID) {
			t.Fatalf("event %d has no ULID: %q", i, event.ID)
		}
	}
	got := pending(t, j, 2)
	if want := []int64{3, 4, 5}; !equal(seqs(got), want) {
		t.Fatalf("pending after 2 = %v, want %v", seqs(got), want)
	}
}

func equal(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestEventsSurviveReopenWithTheirSequence(t *testing.T) {
	j, path := open(t)
	first := mustAppend(t, j, fact(t0))
	second := mustAppend(t, j, fact(t0))
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got := pending(t, reopened, 0)
	if len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
		t.Fatalf("reopened journal holds %v", seqs(got))
	}
	if third := mustAppend(t, reopened, fact(t0)); third.Seq != 3 {
		t.Fatalf("the sequence went back to %d after a reopen", third.Seq)
	}
}

func TestEventKeepsItsEnvelopeAndNullLane(t *testing.T) {
	j, _ := open(t)
	mustAppend(t, j, rollup(t0, 1))
	got := pending(t, j, 0)[0]
	if got.LaneID != "" || got.Generation != 0 {
		t.Fatalf("an unlabeled rollup came back with lane %q generation %d", got.LaneID, got.Generation)
	}
	if err := got.ValidateUpload(); err != nil {
		t.Fatalf("a journaled rollup no longer validates for upload: %v", err)
	}
}

func TestFilePermissionsAreOwnerOnly(t *testing.T) {
	_, path := open(t)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode is %v, want 0600", info.Mode().Perm())
	}
}

func TestSeedNumbersAboveTheConsolesHighWater(t *testing.T) {
	j, _ := open(t)
	if err := j.Seed(context.Background(), 9311); err != nil {
		t.Fatal(err)
	}
	if event := mustAppend(t, j, fact(t0)); event.Seq != 9312 {
		t.Fatalf("first event after seeding is %d, want 9312", event.Seq)
	}
	// A mark below the journal's own sequence changes nothing.
	if err := j.Seed(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	if event := mustAppend(t, j, fact(t0)); event.Seq != 9313 {
		t.Fatalf("a lower seed moved the sequence to %d", event.Seq)
	}
}

func TestSeedRenumbersEventsOfAJournalThatNeverHadASession(t *testing.T) {
	j, _ := open(t)
	ctx := context.Background()
	// Discovery starts before the link does: three events are journaled before the first session opens.
	first := mustAppend(t, j, fact(t0))
	mustAppend(t, j, fact(t0))
	mustAppend(t, j, fact(t0))
	if err := j.Seed(ctx, 9311); err != nil {
		t.Fatal(err)
	}
	got := pending(t, j, 9311)
	if !equal(seqs(got), []int64{9312, 9313, 9314}) {
		t.Fatalf("the events were not renumbered above the console's mark: %v", seqs(got))
	}
	if got[0].ID != first.ID {
		t.Fatal("renumbering changed an ID")
	}
	if next := mustAppend(t, j, fact(t0)); next.Seq != 9315 {
		t.Fatalf("the next event is %d, want 9315", next.Seq)
	}
	// After a session has opened, the journal's numbers are the console's too, and a later seed moves nothing.
	if err := j.Seed(ctx, 9313); err != nil {
		t.Fatal(err)
	}
	if got := pending(t, j, 0); !equal(seqs(got), []int64{9312, 9313, 9314, 9315}) {
		t.Fatalf("a second seed renumbered events: %v", seqs(got))
	}
}

func TestSeedWithNothingToSkipRenumbersNothing(t *testing.T) {
	j, _ := open(t)
	mustAppend(t, j, fact(t0))
	if err := j.Seed(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if got := pending(t, j, 0); !equal(seqs(got), []int64{1}) {
		t.Fatalf("a console with no events moved event 1: %v", seqs(got))
	}
}

func TestPendingBoundsABatchByPayloadSize(t *testing.T) {
	j, _ := open(t)
	for range 4 {
		mustAppend(t, j, rollup(t0, 400))
	}
	got, err := j.Pending(context.Background(), 0, 500, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 1 || len(got) >= 4 {
		t.Fatalf("a 1000-byte bound returned %d of 4 events", len(got))
	}
	// The first event always comes, even when it is larger than the bound.
	got, err = j.Pending(context.Background(), 0, 500, 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("a tiny bound returned %d events (%v), want 1", len(got), err)
	}
}

func TestConfirmAndPrune(t *testing.T) {
	c := &clock{now: t0}
	j, _ := open(t, journal.WithClock(c.Now))
	for range 4 {
		mustAppend(t, j, fact(t0))
	}
	ctx := context.Background()
	if err := j.Confirm(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if stats, _ := j.Stats(ctx); stats.Pending != 1 || stats.LastSeq != 4 {
		t.Fatalf("stats after confirming 3 of 4: %+v", stats)
	}

	c.now = t0.Add(23 * time.Hour)
	if n, err := j.Prune(ctx); err != nil || n != 0 {
		t.Fatalf("pruned %d (%v) before the retention passed", n, err)
	}
	c.now = t0.Add(25 * time.Hour)
	if n, err := j.Prune(ctx); err != nil || n != 3 {
		t.Fatalf("pruned %d (%v) after the retention, want the 3 confirmed", n, err)
	}
	if got := pending(t, j, 0); !equal(seqs(got), []int64{4}) {
		t.Fatalf("after pruning the journal holds %v", seqs(got))
	}
	// Pruning never lowers the sequence.
	if event := mustAppend(t, j, fact(c.now)); event.Seq != 5 {
		t.Fatalf("next seq after pruning is %d", event.Seq)
	}
}

func TestConfirmTakesBackWhatTheConsoleNoLongerHolds(t *testing.T) {
	c := &clock{now: t0}
	j, _ := open(t, journal.WithClock(c.Now))
	for range 5 {
		mustAppend(t, j, fact(t0))
	}
	ctx := context.Background()
	if err := j.Confirm(ctx, 5); err != nil {
		t.Fatal(err)
	}
	// The console was restored from a backup and holds only 2.
	if err := j.Confirm(ctx, 2); err != nil {
		t.Fatal(err)
	}
	c.now = t0.Add(48 * time.Hour)
	if n, err := j.Prune(ctx); err != nil || n != 2 {
		t.Fatalf("pruned %d (%v), want only the 2 the console still holds", n, err)
	}
	if got := pending(t, j, 0); !equal(seqs(got), []int64{3, 4, 5}) {
		t.Fatalf("events the console lost were pruned: %v", seqs(got))
	}
}

func TestRollupCapReplacesOldRollupsWithMarkersThatKeepSeqAndID(t *testing.T) {
	c := &clock{now: t0}
	j, _ := open(t, journal.WithClock(c.Now), journal.WithRollupCap(7*24*time.Hour, 50<<20))
	ctx := context.Background()
	old := t0.Add(-8 * 24 * time.Hour).Truncate(time.Minute)
	oldRollup := mustAppend(t, j, rollup(old, 1))
	fresh := mustAppend(t, j, rollup(t0.Add(-time.Hour), 1))
	fact := mustAppend(t, j, fact(t0.Add(-9*24*time.Hour)))

	dropped, err := j.EnforceRollupCap(ctx)
	if err != nil || dropped != 1 {
		t.Fatalf("dropped %d (%v), want the one rollup older than 7 days", dropped, err)
	}
	got := pending(t, j, 0)
	if !equal(seqs(got), []int64{oldRollup.Seq, fresh.Seq, fact.Seq}) {
		t.Fatalf("the sequence has a gap: %v", seqs(got))
	}
	if got[0].ID != oldRollup.ID {
		t.Fatalf("the marker has ID %s, want the rollup's %s", got[0].ID, oldRollup.ID)
	}
	var minute protocol.UsageMinute
	if err := json.Unmarshal(got[0].Data, &minute); err != nil || !minute.Dropped || minute.MinuteAt != old.UnixMilli() {
		t.Fatalf("marker is %s (%v), want a dropped marker for minute %d", got[0].Data, err, old.UnixMilli())
	}
	if err := got[0].ValidateUpload(); err != nil {
		t.Fatalf("a marker does not validate for upload: %v", err)
	}
	if string(got[1].Data) != string(fresh.Data) {
		t.Fatal("a rollup inside the cap was touched")
	}
	if string(got[2].Data) != string(fact.Data) {
		t.Fatal("an event that is no rollup was dropped")
	}
	// A second pass finds nothing more.
	if dropped, err := j.EnforceRollupCap(ctx); err != nil || dropped != 0 {
		t.Fatalf("a second pass dropped %d (%v)", dropped, err)
	}
}

func TestRollupCapBySizeDropsTheOldestFirst(t *testing.T) {
	c := &clock{now: t0}
	// Each rollup is a few hundred bytes; keep room for about three of them.
	j, _ := open(t, journal.WithClock(c.Now), journal.WithRollupCap(7*24*time.Hour, 1200))
	ctx := context.Background()
	var all []protocol.Event
	for i := range 8 {
		all = append(all, mustAppend(t, j, rollup(t0.Add(time.Duration(i)*time.Minute), 150)))
	}
	dropped, err := j.EnforceRollupCap(ctx)
	if err != nil || dropped == 0 || dropped == len(all) {
		t.Fatalf("dropped %d of %d (%v)", dropped, len(all), err)
	}
	stats, err := j.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.RollupBytes > 1200 {
		t.Fatalf("rollups still hold %d bytes, cap is 1200", stats.RollupBytes)
	}
	got := pending(t, j, 0)
	if len(got) != len(all) {
		t.Fatalf("the cap lost events: %d of %d remain", len(got), len(all))
	}
	for i, e := range got {
		var minute protocol.UsageMinute
		_ = json.Unmarshal(e.Data, &minute)
		if wantDropped := i < dropped; minute.Dropped != wantDropped {
			t.Fatalf("event %d dropped=%v, want %v: the oldest go first", i, minute.Dropped, wantDropped)
		}
		if e.Seq != all[i].Seq || e.ID != all[i].ID {
			t.Fatalf("event %d lost its seq or ID", i)
		}
	}
}

func TestRollupCapNeverTouchesConfirmedRollupsOrOtherEvents(t *testing.T) {
	c := &clock{now: t0}
	j, _ := open(t, journal.WithClock(c.Now), journal.WithRollupCap(time.Hour, 1))
	ctx := context.Background()
	confirmed := mustAppend(t, j, rollup(t0.Add(-5*time.Hour), 1))
	if err := j.Confirm(ctx, confirmed.Seq); err != nil {
		t.Fatal(err)
	}
	f := mustAppend(t, j, fact(t0.Add(-5*time.Hour)))
	if dropped, err := j.EnforceRollupCap(ctx); err != nil || dropped != 0 {
		t.Fatalf("dropped %d (%v): only unconfirmed rollups may go", dropped, err)
	}
	got := pending(t, j, 0)
	if string(got[0].Data) != string(confirmed.Data) || string(got[1].Data) != string(f.Data) {
		t.Fatal("a confirmed rollup or a fact was replaced")
	}
}

func TestNeutralizeKeepsSeqAndIDAndLetsTheBatchValidate(t *testing.T) {
	j, _ := open(t)
	e := mustAppend(t, j, fact(t0))
	mustAppend(t, j, fact(t0))
	if err := j.Neutralize(context.Background(), e.Seq); err != nil {
		t.Fatal(err)
	}
	got := pending(t, j, 0)
	if got[0].Seq != e.Seq || got[0].ID != e.ID {
		t.Fatal("neutralizing changed the seq or ID")
	}
	if got[0].LaneID != "" || got[0].Generation != 0 {
		t.Fatalf("a marker keeps no lane: %q %d", got[0].LaneID, got[0].Generation)
	}
	if err := got[0].ValidateUpload(); err != nil {
		t.Fatalf("a neutralized event does not validate: %v", err)
	}
}

func TestFillGapWritesMarkersForWhatIsGone(t *testing.T) {
	j, _ := open(t)
	ctx := context.Background()
	if err := j.Seed(ctx, 10); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, j, fact(t0)) // seq 11
	if err := j.FillGap(ctx, 1, 10); err != nil {
		t.Fatal(err)
	}
	got := pending(t, j, 0)
	if len(got) != 11 {
		t.Fatalf("journal holds %d events, want 10 markers and 1 event", len(got))
	}
	ids := map[string]bool{}
	for i, e := range got {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
		if ids[e.ID] {
			t.Fatalf("duplicate ID %s", e.ID)
		}
		ids[e.ID] = true
		if err := e.ValidateUpload(); err != nil {
			t.Fatalf("event %d does not validate: %v", e.Seq, err)
		}
	}
	// Filling twice, or over events that exist, changes nothing.
	if err := j.FillGap(ctx, 8, 11); err != nil {
		t.Fatal(err)
	}
	if again := pending(t, j, 0); len(again) != 11 || again[10].Type != protocol.EventSessionStopped {
		t.Fatal("filling a range that holds an event replaced it")
	}
}

func TestAppliedKeepsTheFirstOutcome(t *testing.T) {
	j, path := open(t)
	ctx := context.Background()
	if _, ok, err := j.Applied(ctx, "launch:01"); err != nil || ok {
		t.Fatalf("a key nobody applied reads as applied: %v %v", ok, err)
	}
	if err := j.MarkApplied(ctx, "launch:01", "started"); err != nil {
		t.Fatal(err)
	}
	if err := j.MarkApplied(ctx, "launch:01", "failed"); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if outcome, ok, err := reopened.Applied(ctx, "launch:01"); err != nil || !ok || outcome != "started" {
		t.Fatalf("after a restart the outcome is %q %v %v, want the first one", outcome, ok, err)
	}
}

func TestOpenRefusesANewerJournal(t *testing.T) {
	_, path := open(t)
	// A newer atcd wrote version 99.
	other, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	setUserVersion(t, path, 99)
	if _, err := journal.Open(path); err == nil || !strings.Contains(err.Error(), "newer atcd") {
		t.Fatalf("opening a newer journal gave %v", err)
	}
}

func TestAppendRefusesAnEventWithNoData(t *testing.T) {
	j, _ := open(t)
	if _, err := j.Append(context.Background(), journal.Entry{Type: protocol.EventSessionStopped, OccurredAt: 1}); err == nil {
		t.Fatal("an event with no data was journaled")
	}
}

// An event its producer named is journaled once: appending it again, as a report kept on disk until it is journaled
// is after a crash, returns the first one with its number.
func TestAnEventWithAChosenIDIsJournaledOnce(t *testing.T) {
	j, _ := open(t)
	e := fact(t0)
	e.ID = protocol.NewULID()
	first := mustAppend(t, j, e)
	mustAppend(t, j, fact(t0))
	again := mustAppend(t, j, e)
	if first.ID != e.ID || again.ID != e.ID || again.Seq != first.Seq {
		t.Fatalf("first = %d %s, again = %d %s, want one event %s", first.Seq, first.ID, again.Seq, again.ID, e.ID)
	}
	if got := seqs(pending(t, j, 0)); !equal(got, []int64{1, 2}) {
		t.Fatalf("pending = %v, want the two events", got)
	}
}

// An event whose payload holds a null character is journaled with U+FFFD in its place, so the batch that carries
// it is never refused by the console (X126).
func TestAppendScrubsANullCharacterFromTheData(t *testing.T) {
	j, _ := open(t)
	e := fact(time.Now())
	e.Data = json.RawMessage(`{"mode":"gra\u0000ceful","end_reason":"a\\u0000b"}`)
	event := mustAppend(t, j, e)
	if got := string(event.Data); strings.Contains(got, `\u0000`) && !strings.Contains(got, `\\u0000`) || !strings.Contains(got, `gra\ufffdceful`) {
		t.Errorf("returned data %s", got)
	}
	for _, p := range pending(t, j, 0) {
		if got := string(p.Data); !strings.Contains(got, `gra\ufffdceful`) || !strings.Contains(got, `a\\u0000b`) {
			t.Errorf("stored data %s", got)
		}
	}
}
