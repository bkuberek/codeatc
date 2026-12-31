package schedules

import (
	"time"

	cron "github.com/netresearch/go-cron"
)

// This file is the only one that names the cron library (schedules.md, "Timing"): its parser and Schedule.Next,
// never its runner. A swap of the library, or a vendored copy if the fork stops being maintained, touches only this
// file.

// libParser is the dialect: five fields, month and weekday names, the descriptors, and the classic rule that a
// day of month and a day of week both restricted match either (DowOrDom), as crontab reads them.
var libParser = cron.MustNewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor | cron.DowOrDom)

// libSchedule is a parsed expression as the library gives it.
type libSchedule struct{ s cron.Schedule }

// parseLib parses an expression that has passed the console's own refusals (no @every, @reboot or zone prefix).
func parseLib(expr string) (libSchedule, error) {
	s, err := libParser.Parse(expr)
	if err != nil {
		return libSchedule{}, err
	}
	return libSchedule{s: s}, nil
}

// next is the library's first slot strictly after t, in t's location, or the zero time when there is none. In a
// spring-forward gap it runs the slot at the same wall time moved forward by the gap; after a fall-back it returns both
// occurrences, which cronTiming narrows.
func (l libSchedule) next(t time.Time) time.Time { return l.s.Next(t) }
