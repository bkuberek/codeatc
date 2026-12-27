package store

import (
	"context"
	"fmt"
	"strings"
)

// SubscriptionUsage is the selected range's attribution; an empty ID means unattributed.
type SubscriptionUsage struct {
	SubscriptionID string   `db:"subscription_id" json:"subscription_id"`
	Provider       string   `db:"provider" json:"provider"`
	Tokens         int64    `db:"tokens" json:"tokens"`
	CostUSD        *float64 `db:"cost_usd" json:"cost_usd"`
	Sessions       int64    `db:"sessions" json:"sessions"`
}

// SubscriptionUsage sums retained UTC slots and original-zone legacy days once.
func (q *Queries) SubscriptionUsage(ctx context.Context, f SeriesQuery) ([]SubscriptionUsage, error) {
	where, args, err := f.where()
	if err != nil {
		return nil, err
	}
	// Expose the shared minute filter names over slot coverage, including unknown labels.
	live := "SELECT *,from_ms AS minute_at,nullif(project_id,'') AS project_label,nullif(lane_id,'') AS lane_label FROM usage_slot"
	where = strings.ReplaceAll(where, "project_id", "project_label")
	where = strings.ReplaceAll(where, "lane_id", "lane_label")
	legacyWhere := strings.ReplaceAll(where, "minute_at", "from_ms")
	legacyWhere = strings.ReplaceAll(legacyWhere, "project_label", "nullif(project_id,'')")
	legacyWhere = strings.ReplaceAll(legacyWhere, "lane_label", "nullif(lane_id,'')")
	historical := ""
	if f.Project == "" && f.LaneID == "" && f.Model == "" {
		historical = ` UNION ALL SELECT '',provider,'',input_tokens+output_tokens+cache_read_tokens+cache_creation_tokens,cost_estimate_usd
  FROM (SELECT ud.*,ld.from_ms,row_number() OVER(PARTITION BY machine_id,provider,ud.day,model ORDER BY CASE WHEN source='rollup' THEN 0 ELSE 1 END) AS rn
   FROM usage_daily ud JOIN usage_legacy_day ld ON ld.day=ud.day
   WHERE NOT EXISTS(SELECT 1 FROM usage_subscription_daily sd WHERE sd.machine_id=ud.machine_id AND sd.provider=ud.provider AND sd.day=ud.day)) old` + legacyWhere + " AND rn=1"
	}
	sql := `SELECT subscription_id,provider,sum(tokens)::bigint AS tokens,sum(cost_usd)::float8 AS cost_usd,
 count(DISTINCT nullif(lane_id,''))::bigint AS sessions FROM (
 SELECT coalesce(subscription_id,'') AS subscription_id,provider,lane_id,
 input_tokens+output_tokens+cache_read_tokens+cache_creation_tokens AS tokens,cost_usd FROM (` + live + `) live` + where + `
 UNION ALL SELECT subscription_id,provider,lane_id,tokens,cost_usd FROM (
 SELECT d.*,ld.from_ms AS minute_at,'unknown' AS model FROM usage_subscription_daily d JOIN usage_legacy_day ld ON ld.day=d.day
 ) legacy` + strings.ReplaceAll(legacyWhere, "from_ms", "minute_at") + historical + `
 ) u GROUP BY subscription_id,provider ORDER BY provider,subscription_id`
	out, err := queryAll[SubscriptionUsage](ctx, q.db, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("store: subscription usage: %w", err)
	}
	return out, nil
}
