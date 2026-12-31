package schedules

import (
	"fmt"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// maxCronBytes is the longest cron expression a schedule takes.
const maxCronBytes = 128

// Timing is when a schedule runs: a cron expression evaluated in the console's time zone, or one instant.
type Timing interface {
	// Next is the first slot strictly after after, or the zero time when there is none.
	Next(after time.Time) time.Time
}

// cronTiming is a cron expression in a zone, with the console's daylight-saving rules over the library's.
type cronTiming struct {
	lib libSchedule
	loc *time.Location
	// hourStar is true when the hour field is literally *: the schedule follows real time in a fall-back interval.
	hourStar bool
}

// ParseCron checks an expression against the dialect (schedules.md, "Timing") and returns its timing in loc. A
// refusal is protocol.Invalid, which names what is wrong and never repeats more than the expression.
func ParseCron(expr string, loc *time.Location) (Timing, error) {
	expr = strings.TrimSpace(expr)
	lower := strings.ToLower(expr)
	switch {
	case expr == "":
		return nil, protocol.Invalid("cron is empty")
	case len(expr) > maxCronBytes:
		return nil, protocol.Invalid("cron is at most %d bytes", maxCronBytes)
	case strings.HasPrefix(lower, "@every"), strings.HasPrefix(lower, "@reboot"):
		return nil, protocol.Invalid("cron cannot be @every or @reboot: a schedule runs at times of day, which a restart does not move")
	case strings.HasPrefix(expr, "TZ="), strings.HasPrefix(expr, "CRON_TZ="):
		return nil, protocol.Invalid("cron takes no time zone: every schedule runs in the console's (Settings)")
	case !strings.HasPrefix(expr, "@") && len(strings.Fields(expr)) != 5:
		return nil, protocol.Invalid("cron has five fields: minute, hour, day of month, month and day of week")
	}
	if strings.HasPrefix(expr, "@") && !knownDescriptor(lower) {
		return nil, protocol.Invalid("cron's descriptors are @hourly, @daily, @midnight, @weekly, @monthly, @yearly and @annually")
	}
	lib, err := parseLib(expr)
	if err != nil {
		return nil, protocol.Invalid("cron %q does not parse: %s", expr, err)
	}
	t := cronTiming{lib: lib, loc: loc, hourStar: hourField(expr) == "*"}
	if t.Next(time.Now()).IsZero() {
		return nil, protocol.Invalid("cron %q never runs", expr)
	}
	return t, nil
}

// descriptors are the expansions of the descriptors the dialect allows.
var descriptors = map[string]string{
	"@hourly": "0 * * * *", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@weekly": "0 0 * * 0",
	"@monthly": "0 0 1 * *", "@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *",
}

func knownDescriptor(lower string) bool {
	_, ok := descriptors[lower]
	return ok
}

// expand is the five fields of an expression, a descriptor as its expansion.
func expand(expr string) []string {
	expr = strings.TrimSpace(expr)
	if e, ok := descriptors[strings.ToLower(expr)]; ok {
		expr = e
	}
	return strings.Fields(expr)
}

func hourField(expr string) string {
	if f := expand(expr); len(f) == 5 {
		return f[1]
	}
	return ""
}

// Next is the library's next slot, except that after a fall-back a schedule whose hour field is not literally * runs
// a repeated wall time once, at its first occurrence: a candidate in the repeated interval, whatever its length (an
// hour, or half an hour in Australia/Lord_Howe), is a second occurrence, so the search resumes at the interval's end.
// Each pass either returns or moves past one offset change, and the library gives up after a bounded span, so the
// loop ends; a schedule with slots after the interval never loses them to it.
func (c cronTiming) Next(after time.Time) time.Time {
	t := after.In(c.loc)
	for {
		n := c.lib.next(t)
		if n.IsZero() || c.hourStar {
			return n
		}
		end, repeated := repeatEnd(n)
		if !repeated {
			return n
		}
		t = end.Add(-time.Nanosecond).In(c.loc)
	}
}

// repeatEnd says t is the second occurrence of its wall time, after a fall-back, and answers the end of the repeated
// interval: the first instant whose wall time did not occur before. The interval starts at the offset change and is
// as long as the offset went back.
func repeatEnd(t time.Time) (time.Time, bool) {
	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return time.Time{}, false
	}
	_, off := t.Zone()
	_, before := start.Add(-time.Nanosecond).Zone()
	back := time.Duration(before-off) * time.Second
	if back <= 0 || !t.Before(start.Add(back)) {
		return time.Time{}, false
	}
	return start.Add(back), true
}

// repeatsWallTime says t's wall time occurred earlier too: t is a second occurrence after a fall-back.
func repeatsWallTime(t time.Time) bool {
	_, repeated := repeatEnd(t)
	return repeated
}

// firstOccurrence is the earlier instant of t's wall time when t is its second occurrence, and t otherwise.
func firstOccurrence(t time.Time) time.Time {
	start, _ := t.ZoneBounds()
	if end, repeated := repeatEnd(t); repeated {
		return t.Add(-end.Sub(start))
	}
	return t
}

func wallTime(t time.Time) [6]int {
	y, mo, d := t.Date()
	h, mi, s := t.Clock()
	return [6]int{y, int(mo), d, h, mi, s}
}

// onceTiming is a schedule that runs at one instant.
type onceTiming struct{ at time.Time }

func (o onceTiming) Next(after time.Time) time.Time {
	if o.at.After(after) {
		return o.at
	}
	return time.Time{}
}

// The forms of `at`: RFC 3339 with an offset, seconds optional, or a local date and time read in the zone.
var (
	atWithOffset = []string{"2006-01-02T15:04:05Z07:00", "2006-01-02T15:04Z07:00"}
	atLocal      = []string{"2006-01-02T15:04:05", "2006-01-02T15:04"}
)

// ParseAt reads `at` into an instant (schedules.md, "Timing", Once). A local time inside a spring-forward gap is
// refused, naming the gap; one that occurs twice takes its first occurrence; a time not after now is refused.
func ParseAt(s string, loc *time.Location, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	at, err := parseAtInstant(s, loc)
	if err != nil {
		return time.Time{}, err
	}
	if !at.After(now) {
		return time.Time{}, protocol.Invalid("at %s is not in the future", at.In(loc).Format("2006-01-02 15:04 MST"))
	}
	return at, nil
}

func parseAtInstant(s string, loc *time.Location) (time.Time, error) {
	for _, layout := range atWithOffset {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	for _, layout := range atLocal {
		wall, err := time.Parse(layout, s)
		if err != nil {
			continue
		}
		return localInstant(wall, loc)
	}
	return time.Time{}, protocol.Invalid("at is an RFC 3339 time with an offset, or a local date and time such as 2026-12-24T09:00")
}

// localInstant is the instant of a wall time (given in UTC fields) in loc: the first when it occurs twice, and a
// refusal when it falls in a gap.
func localInstant(wall time.Time, loc *time.Location) (time.Time, error) {
	want := wallTime(wall)
	t := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, loc)
	if wallTime(t) != want {
		return time.Time{}, protocol.Invalid("at %s does not exist in %s: %s", wall.Format("2006-01-02T15:04"), loc, gapText(t, loc))
	}
	// time.Date may pick either occurrence of a repeated wall time (it picks the second in Australia/Lord_Howe).
	return firstOccurrence(t), nil
}

// gapText names the spring-forward gap around t: "the clocks go from 02:00 to 03:00".
func gapText(t time.Time, loc *time.Location) string {
	lo, hi := t.Add(-3*time.Hour), t.Add(3*time.Hour)
	_, offLo := lo.In(loc).Zone()
	for hi.Sub(lo) > time.Minute {
		mid := lo.Add(hi.Sub(lo) / 2)
		if _, off := mid.In(loc).Zone(); off == offLo {
			lo = mid
		} else {
			hi = mid
		}
	}
	change := hi.Truncate(time.Minute)
	_, after := change.In(loc).Zone()
	before := change.In(time.FixedZone("", offLo))
	return fmt.Sprintf("the clocks go from %s to %s", before.Format("15:04"), change.In(time.FixedZone("", after)).Format("15:04"))
}
