package store_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// A slot emptied by a learned label must be removed even when float cost sums
// leave noise (0.1+0.2-0.1-0.2 is not exactly 0 on SQLite).
func TestEmptiedSlotIsRemovedDespiteCostDrift(t *testing.T) {
	f := newFixture(t)
	alpha := f.machine(t, "alpha")
	lane := f.started(t, alpha.ID, "", 1)
	slot := f.ms() / 900000 * 900000
	for i, c := range []float64{0.1, 0.2} {
		cost := c
		if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: alpha.ID, Provider: "claude", ProviderSessionID: "s1",
			Model: "m", MinuteAt: slot + int64(i)*60000, InputTokens: 5, CostUSD: &cost}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 2 {
		if err := f.AddUsageMinute(f.ctx, store.UsageMinute{MachineID: alpha.ID, Provider: "claude", ProviderSessionID: "s1",
			Model: "m", MinuteAt: slot + int64(i)*60000, LaneID: &lane.LaneID}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := f.RawCount(f.ctx, "usage_slot", "lane_id = ''")
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d emptied slot rows remain under the old labels", n)
	}
}
