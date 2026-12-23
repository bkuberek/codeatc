package metrics

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Limits of a query. The minute table keeps 30 days (data-model.md, "Retention"), so a longer range reads the daily
// table.
const (
	minuteTableDays = 30
	maxRangeDays    = 800
	defaultRange    = 24 * time.Hour
	// maxPoints is the most steps one series may have, so a request cannot ask for a million of them.
	maxPoints = 5000
	// targetPoints is how many steps a chart of an automatic step aims at.
	targetPoints = 800
	dayMs        = int64(24 * time.Hour / time.Millisecond)
)

// stepNames are the steps a query may name.
var stepNames = map[string]int64{"1m": store.StepMinute, "5m": store.Step5Min, "1h": store.StepHour, "1d": dayMs}

// window is the range of a query, [from, to) in epoch milliseconds.
type window struct{ from, to int64 }

// parseRange reads `range` (a number of minutes, hours or days: 30m, 6h, 7d) or `from` and `to` (epoch
// milliseconds), which win. The default is 24 hours.
func parseRange(q url.Values, now time.Time) (window, error) {
	to := now.UnixMilli()
	if v := q.Get("to"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return window{}, protocol.Invalid("to is epoch milliseconds")
		}
		to = n
	}
	from := to - defaultRange.Milliseconds()
	switch {
	case q.Get("from") != "":
		n, err := strconv.ParseInt(q.Get("from"), 10, 64)
		if err != nil || n < 0 {
			return window{}, protocol.Invalid("from is epoch milliseconds")
		}
		from = n
	case q.Get("range") != "":
		d, err := parseSpan(q.Get("range"))
		if err != nil {
			return window{}, err
		}
		from = to - d.Milliseconds()
	}
	if to <= from {
		return window{}, protocol.Invalid("the range is empty")
	}
	if to-from > maxRangeDays*dayMs {
		return window{}, protocol.Invalid("the range is at most %d days", maxRangeDays)
	}
	return window{from: from, to: to}, nil
}

// parseSpan reads 30m, 6h or 7d.
func parseSpan(text string) (time.Duration, error) {
	text = strings.TrimSpace(text)
	if len(text) < 2 {
		return 0, protocol.Invalid("range is a number and m, h or d, such as 6h")
	}
	n, err := strconv.Atoi(text[:len(text)-1])
	if err != nil || n <= 0 {
		return 0, protocol.Invalid("range is a number and m, h or d, such as 6h")
	}
	switch text[len(text)-1] {
	case 'm':
		return time.Duration(n) * time.Minute, nil
	case 'h':
		return time.Duration(n) * time.Hour, nil
	case 'd':
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return 0, protocol.Invalid("range is a number and m, h or d, such as 6h")
}

// chooseStep returns the step of a window: the one asked for, or the smallest that keeps the series at about
// 800 points. A range longer than the minute table is read at one day.
func chooseStep(w window, asked string, daily bool) (int64, error) {
	if daily {
		if asked != "" && asked != "auto" && asked != "1d" {
			return 0, protocol.Invalid("beyond %d days the step is 1d", minuteTableDays)
		}
		return dayMs, nil
	}
	if asked == "" || asked == "auto" {
		for _, step := range []int64{store.StepMinute, store.Step5Min, store.StepHour} {
			if (w.to-w.from)/step <= targetPoints {
				return step, nil
			}
		}
		return store.StepHour, nil
	}
	step, ok := stepNames[asked]
	if !ok || step == dayMs {
		return 0, protocol.Invalid("step is 1m, 5m, 1h or auto")
	}
	if (w.to-w.from)/step > maxPoints {
		return 0, protocol.Invalid("a range of this length has more than %d steps of %s", maxPoints, asked)
	}
	return step, nil
}

// alignWindow widens a window to whole steps, so the first and last step are whole.
func alignWindow(w window, step int64) window {
	return window{from: w.from / step * step, to: (w.to + step - 1) / step * step}
}

// intParam reads a positive integer parameter with a default and a cap.
func intParam(q url.Values, name string, def, most int) (int, error) {
	v := q.Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, protocol.Invalid("%s is a positive number", name)
	}
	return min(n, most), nil
}
