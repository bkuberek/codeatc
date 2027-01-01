package metrics

import (
	"context"
	"slices"

	"github.com/bkuberek/codeatc/internal/store"
)

// The budget guard's estimate of what a launch will take of a subscription window (coordinators.md, "Budget guard",
// The launch's own cost): the project's median spend per attempt times the window's points per dollar, both from the
// ledger's rows (metrics.md, "Spend per task"). Until launches carry tiers, every attempt counts as one tier.

// MedianAttemptCostUSD is the median API-equivalent estimate of the project's attempts in [from, to): the sessions on
// an item that the ledger counts as attempts, not reviews, with a priced estimate. ok is false with no such attempt.
func MedianAttemptCostUSD(ctx context.Context, q *store.Queries, projectID string, from, to int64) (float64, bool, error) {
	rows, err := q.LedgerSessions(ctx, store.LedgerFilter{From: from, To: to, ProjectID: projectID})
	if err != nil {
		return 0, false, err
	}
	costs := map[string]float64{}
	var order []string
	for _, row := range rows {
		if row.ForLane != nil || derefStr(row.IssueRef) == "" || reviewsItsIssue(row) || row.CostUSD == nil {
			continue
		}
		if _, ok := costs[row.LaneID]; !ok {
			order = append(order, row.LaneID)
		}
		costs[row.LaneID] += *row.CostUSD
	}
	if len(order) == 0 {
		return 0, false, nil
	}
	sorted := make([]float64, 0, len(order))
	for _, lane := range order {
		sorted = append(sorted, costs[lane])
	}
	slices.Sort(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return round6(sorted[mid]), true, nil
	}
	return round6((sorted[mid-1] + sorted[mid]) / 2), true, nil
}

// PointsPerUSD is one subscription window's points per estimated dollar in [from, to), measured as the Usage page's
// window points (windowRates): per reset period with two readings or more, the rise from its lowest to its highest
// reading, against the subscription's estimate over the same span. nil when nothing was measured.
func PointsPerUSD(ctx context.Context, q *store.Queries, subscriptionID, provider, window string, from, to int64) (*float64, error) {
	periods, err := q.WindowPeriods(ctx, provider, window, from, to)
	if err != nil {
		return nil, err
	}
	slots, err := q.SubscriptionSlotSpend(ctx, from, to)
	if err != nil {
		return nil, err
	}
	var mine []store.SlotSpend
	for _, s := range slots {
		if s.SubscriptionID == subscriptionID {
			mine = append(mine, s)
		}
	}
	var points, cost float64
	for _, period := range periods {
		if period.SubscriptionID != subscriptionID || period.Readings < 2 {
			continue
		}
		points += period.MaxUsedPct - period.MinUsedPct
		cost += slotSpend(mine, period.FirstAt, period.LastAt)
	}
	if cost <= 0 {
		return nil, nil
	}
	return ptr(round4(points / cost)), nil
}
