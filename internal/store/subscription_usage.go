package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const rollupSubscriptionDaily = `
INSERT INTO usage_subscription_daily(machine_id,provider,day,subscription_id,project_id,lane_id,from_ms,to_ms,tokens,cost_usd)
SELECT u.machine_id,u.provider,d.day,coalesce(u.subscription_id,''),coalesce(u.project_id,''),coalesce(u.lane_id,''),min(d.from_ms),max(d.to_ms),
 sum(u.input_tokens+u.output_tokens+u.cache_read_tokens+u.cache_creation_tokens),sum(u.cost_usd)
FROM usage_minute u JOIN days d ON u.minute_at>=d.from_ms AND u.minute_at<d.to_ms
WHERE $1::bigint > 0 GROUP BY 1,2,3,4,5,6
ON CONFLICT(machine_id,provider,day,subscription_id,project_id,lane_id) DO UPDATE SET tokens=EXCLUDED.tokens,cost_usd=EXCLUDED.cost_usd`

// SubscriptionUsage is the selected range's attribution; an empty ID means unattributed.
type SubscriptionUsage struct {
	SubscriptionID string   `db:"subscription_id" json:"subscription_id"`
	Provider       string   `db:"provider" json:"provider"`
	Tokens         int64    `db:"tokens" json:"tokens"`
	CostUSD        *float64 `db:"cost_usd" json:"cost_usd"`
	Sessions       int64    `db:"sessions" json:"sessions"`
}

// SubscriptionUsage sums live minutes and retained daily rows without counting a day twice.
func (q *Queries) SubscriptionUsage(ctx context.Context, f SeriesQuery) ([]SubscriptionUsage, error) {
	where, args, err := f.where()
	if err != nil {
		return nil, err
	}
	zone, err := q.storedTimeZone(ctx)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, err
	}
	day := func(t int64) string { return time.UnixMilli(t).In(loc).Format("2006-01-02") }
	cutoff, err := usageMinuteCutoff(q.now(), zone)
	if err != nil {
		return nil, err
	}
	args = append(args, cutoff)
	cutoffArg := "$" + strconv.Itoa(len(args))
	where += ` AND NOT EXISTS(SELECT 1 FROM usage_subscription_daily sd WHERE sd.machine_id=live.machine_id AND sd.provider=live.provider
 AND sd.subscription_id=coalesce(live.subscription_id,'') AND sd.project_id=coalesce(live.project_id,'') AND sd.lane_id=coalesce(live.lane_id,'')
 AND live.minute_at>=sd.from_ms AND live.minute_at<sd.to_ms AND sd.to_ms<=` + cutoffArg + `)`
	var parts []string
	add := func(cond string, v any) {
		args = append(args, v)
		parts = append(parts, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	add("day >= ?", day(f.From))
	add("day < ?", day(f.To))
	parts = append(parts, `(d.to_ms<=`+cutoffArg+` OR NOT EXISTS (SELECT 1 FROM usage_minute live WHERE live.machine_id=d.machine_id AND live.provider=d.provider
 AND coalesce(live.subscription_id,'')=d.subscription_id AND coalesce(live.project_id,'')=d.project_id AND coalesce(live.lane_id,'')=d.lane_id
 AND live.minute_at>=d.from_ms AND live.minute_at<d.to_ms))`)
	if f.MachineID != "" {
		add("machine_id = ?", f.MachineID)
	}
	if f.Provider != "" {
		add("provider = ?", f.Provider)
	}
	if f.LaneID != "" {
		add("lane_id = ?", f.LaneID)
	}
	if f.Project != "" {
		p := f.Project
		if p == UnassignedProject {
			p = ""
		}
		add("project_id = ?", p)
	}
	historical := ""
	if f.Project == "" && f.LaneID == "" {
		var old []string
		oldAdd := func(cond string, v any) {
			args = append(args, v)
			old = append(old, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
		}
		oldAdd("day >= ?", day(f.From))
		oldAdd("day < ?", day(min(f.To, cutoff)))
		if f.MachineID != "" {
			oldAdd("machine_id = ?", f.MachineID)
		}
		if f.Provider != "" {
			oldAdd("provider = ?", f.Provider)
		}
		historical = ` UNION ALL SELECT '',provider,'',input_tokens+output_tokens+cache_read_tokens+cache_creation_tokens,cost_estimate_usd
   FROM (SELECT ud.*,row_number() OVER(PARTITION BY machine_id,provider,day,model ORDER BY CASE WHEN source='rollup' THEN 0 ELSE 1 END) AS rn
   FROM usage_daily ud WHERE ` + strings.Join(old, " AND ") + `
   AND NOT EXISTS(SELECT 1 FROM usage_subscription_daily sd WHERE sd.machine_id=ud.machine_id AND sd.provider=ud.provider AND sd.day=ud.day)) old WHERE rn=1`
	}
	sql := `SELECT subscription_id,provider,sum(tokens)::bigint AS tokens,sum(cost_usd)::float8 AS cost_usd,
 count(DISTINCT nullif(lane_id,''))::bigint AS sessions FROM (
 SELECT coalesce(subscription_id,'') AS subscription_id,provider,lane_id,
 input_tokens+output_tokens+cache_read_tokens+cache_creation_tokens AS tokens,cost_usd FROM usage_minute live` + where + `
 UNION ALL SELECT subscription_id,provider,lane_id,tokens,cost_usd FROM usage_subscription_daily d WHERE ` + strings.Join(parts, " AND ") + historical + `
 ) u GROUP BY subscription_id,provider ORDER BY provider,subscription_id`
	out, err := queryAll[SubscriptionUsage](ctx, q.db, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("store: subscription usage: %w", err)
	}
	return out, nil
}
