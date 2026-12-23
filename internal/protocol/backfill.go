package protocol

import (
	"errors"
	"fmt"
	"time"
)

// PatternUsageBackfill is the route of the ccusage backfill (metrics.md, "Backfill with ccusage"). Like the
// event upload it carries the machine's Bearer credential and no epoch: a one-shot `atcd backfill` has no session.
const PatternUsageBackfill = "POST /v1/machines/{id}/usage/daily"

// MaxBackfillRows is the most daily rows one request holds, so a request stays under MaxBodyBytes.
const MaxBackfillRows = 1000

// BackfillModelAll is the model of a day whose ccusage output has no per-model figures.
const BackfillModelAll = "all"

// UsageDailyRow is one day of one provider's use of one model, as ccusage reports it. Day is a calendar date,
// YYYY-MM-DD, in the machine's own time zone, because that is how ccusage cuts its days. CostEstimateUSD is
// ccusage's own API-equivalent estimate, absent when ccusage gave none.
type UsageDailyRow struct {
	Provider            string   `json:"provider"`
	Day                 string   `json:"day"`
	Model               string   `json:"model"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CostEstimateUSD     *float64 `json:"cost_estimate_usd,omitempty"`
}

// Validate checks one row.
func (r UsageDailyRow) Validate() error {
	switch {
	case !ValidProvider(r.Provider):
		return errors.New("provider is claude or codex")
	case !validDay(r.Day):
		return errors.New("day is a date, YYYY-MM-DD")
	case r.Model == "" || len(r.Model) > 200:
		return errors.New("model is 1 to 200 characters")
	case r.InputTokens < 0 || r.OutputTokens < 0 || r.CacheReadTokens < 0 || r.CacheCreationTokens < 0:
		return errors.New("token counters are not negative")
	case r.CostEstimateUSD != nil && *r.CostEstimateUSD < 0:
		return errors.New("cost_estimate_usd is not negative")
	}
	return nil
}

func validDay(day string) bool {
	parsed, err := time.Parse(time.DateOnly, day)
	return err == nil && parsed.Format(time.DateOnly) == day
}

// UsageBackfill is the body of the backfill request: the rows of one ccusage run. Rerunning is safe, because the
// console upserts each row by its key.
type UsageBackfill struct {
	CcusageVersion string          `json:"ccusage_version"`
	Daily          []UsageDailyRow `json:"daily"`
}

// Validate checks the version and every row, naming the first row that fails.
func (b UsageBackfill) Validate() error {
	if b.CcusageVersion == "" || len(b.CcusageVersion) > 64 {
		return errors.New("ccusage_version is 1 to 64 characters")
	}
	if len(b.Daily) > MaxBackfillRows {
		return fmt.Errorf("a request holds at most %d daily rows", MaxBackfillRows)
	}
	for i, row := range b.Daily {
		if err := row.Validate(); err != nil {
			return fmt.Errorf("daily[%d]: %w", i, err)
		}
	}
	return nil
}

// UsageBackfillReply says how many rows the console wrote.
type UsageBackfillReply struct {
	Written int `json:"written"`
}
