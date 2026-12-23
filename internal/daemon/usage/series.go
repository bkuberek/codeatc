package usage

import (
	"time"

	"github.com/bkuberek/codeatc/internal/otel"
)

// maxSeries bounds the cumulative series that are remembered; the least recently seen go first.
const (
	maxSeries     = 20000
	seriesIdleTTL = 2 * time.Hour
)

type seriesState struct {
	sum   float64
	count int64
	seen  time.Time
}

// seriesTracker turns the points of cumulative series into increases (metrics.md, "Local OTLP receiver",
// "Temporality"). A delta point is its own increase. For a cumulative series it remembers the last value per
// series and adds only the increase; a lower value means the CLI restarted, and the new value counts whole, as
// does the first value of a series nothing remembers. It is not safe for concurrent use: the collector's lock
// covers it.
type seriesTracker struct {
	last map[string]seriesState
}

func newSeriesTracker() *seriesTracker { return &seriesTracker{last: map[string]seriesState{}} }

// increase returns what a point adds: its value (a histogram's sum) and, for a histogram, its count.
func (t *seriesTracker) increase(rec otel.Record, now time.Time) (sum float64, count int64) {
	var value float64
	if rec.Value != nil {
		value = *rec.Value
	}
	if rec.Temporality != otel.Cumulative {
		return value, rec.Count
	}
	key := rec.SeriesKey()
	prev, known := t.last[key]
	t.last[key] = seriesState{sum: value, count: rec.Count, seen: now}
	if !known || value < prev.sum || rec.Count < prev.count {
		return value, rec.Count
	}
	return value - prev.sum, rec.Count - prev.count
}

// prune forgets the series that were idle for long, and the oldest ones beyond the bound.
func (t *seriesTracker) prune(now time.Time) {
	for key, state := range t.last {
		if now.Sub(state.seen) > seriesIdleTTL {
			delete(t.last, key)
		}
	}
	for len(t.last) > maxSeries {
		var oldestKey string
		var oldest time.Time
		for key, state := range t.last {
			if oldestKey == "" || state.seen.Before(oldest) {
				oldestKey, oldest = key, state.seen
			}
		}
		delete(t.last, oldestKey)
	}
}
