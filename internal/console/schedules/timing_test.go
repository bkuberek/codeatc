package schedules

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestParseCronAcceptsTheDialect(t *testing.T) {
	loc := zone(t, "Europe/Paris")
	for _, expr := range []string{
		"30 22 * * 1-5", "*/15 * * * *", "0 9,17 * * MON-FRI", "0 0 1 jan,jul *", "0 22-2 * * *", "0 0 * * 7",
		"@hourly", "@daily", "@midnight", "@weekly", "@monthly", "@yearly", "@annually", "0 0 ? * *", "0 9 13 * 5",
	} {
		if _, err := ParseCron(expr, loc); err != nil {
			t.Errorf("ParseCron(%q) = %v, want accepted", expr, err)
		}
	}
}

func TestParseCronRefuses(t *testing.T) {
	loc := zone(t, "Europe/Paris")
	for expr, want := range map[string]string{
		"":                       "empty",
		"0 0 * * * *":            "five fields",
		"* * * *":                "five fields",
		"@every 1h":              "@every or @reboot",
		"@EVERY 5m":              "@every or @reboot",
		"@reboot":                "@every or @reboot",
		"TZ=UTC 0 0 * * *":       "no time zone",
		"CRON_TZ=UTC 0 0 * * *":  "no time zone",
		"@fortnightly":           "descriptors",
		"0 0 L * *":              "does not parse",
		"H * * * *":              "does not parse",
		"61 * * * *":             "does not parse",
		"0 0 30 2 *":             "never runs",
		strings.Repeat("1,", 65): "at most 128 bytes",
	} {
		_, err := ParseCron(expr, loc)
		var pe *protocol.Error
		if !errors.As(err, &pe) || pe.Code() != protocol.CodeInvalid || !strings.Contains(pe.Detail.Message, want) {
			t.Errorf("ParseCron(%q) = %v, want invalid naming %q", expr, err, want)
		}
	}
}

// slots lists the next n slots after start (a local wall time in loc), each as "01-02 15:04 MST".
func slots(t *testing.T, expr string, loc *time.Location, start string, n int) []string {
	t.Helper()
	tm, err := ParseCron(expr, loc)
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.ParseInLocation("2006-01-02T15:04", start, loc)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for range n {
		at = tm.Next(at)
		out = append(out, at.In(loc).Format("01-02 15:04 MST"))
	}
	return out
}

func TestNextAcrossDaylightSaving(t *testing.T) {
	cases := []struct {
		zone, expr, start string
		want              string
	}{
		// Spring forward: a slot in the gap runs at the same wall time an hour later, as the library computes it.
		{"Europe/Paris", "30 2 * * *", "2026-03-29T00:00", "03-29 03:30 CEST|03-30 02:30 CEST"},
		{"Europe/Paris", "0 2 * * *", "2026-03-29T00:00", "03-29 03:00 CEST|03-30 02:00 CEST"},
		{"Europe/Paris", "30 * * * *", "2026-03-29T01:00", "03-29 01:30 CET|03-29 03:30 CEST|03-29 04:30 CEST"},
		{"Europe/Paris", "@hourly", "2026-03-29T00:30", "03-29 01:00 CET|03-29 03:00 CEST|03-29 04:00 CEST"},
		{"America/New_York", "30 2 * * *", "2026-03-08T00:00", "03-08 03:30 EDT|03-09 02:30 EDT"},
		{"Europe/London", "30 1 * * *", "2026-03-29T00:00", "03-29 02:30 BST|03-30 01:30 BST"},
		// Fall back: an hour field of * follows real time and runs both occurrences.
		{"Europe/Paris", "30 * * * *", "2026-10-25T01:00", "10-25 01:30 CEST|10-25 02:30 CEST|10-25 02:30 CET|10-25 03:30 CET"},
		{"Europe/Paris", "@hourly", "2026-10-25T01:30", "10-25 02:00 CEST|10-25 02:00 CET|10-25 03:00 CET"},
		{"America/New_York", "0 * * * *", "2026-11-01T00:30", "11-01 01:00 EDT|11-01 01:00 EST|11-01 02:00 EST"},
		{"Europe/London", "15 * * * *", "2026-10-25T00:30", "10-25 01:15 BST|10-25 01:15 GMT|10-25 02:15 GMT"},
		// Any other hour field runs a repeated wall time once, at its first occurrence.
		{"Europe/Paris", "30 */1 * * *", "2026-10-25T01:00", "10-25 01:30 CEST|10-25 02:30 CEST|10-25 03:30 CET"},
		{"Europe/Paris", "0 0-23 * * *", "2026-10-25T01:30", "10-25 02:00 CEST|10-25 03:00 CET|10-25 04:00 CET"},
		{"Europe/Paris", "30 2 * * *", "2026-10-25T00:00", "10-25 02:30 CEST|10-26 02:30 CET"},
		{"Europe/Paris", "30 1,2,3 * * *", "2026-10-25T00:00", "10-25 01:30 CEST|10-25 02:30 CEST|10-25 03:30 CET"},
		{"Europe/Paris", "@daily", "2026-10-24T12:00", "10-25 00:00 CEST|10-26 00:00 CET"},
		{"America/New_York", "30 1 * * *", "2026-11-01T00:00", "11-01 01:30 EDT|11-02 01:30 EST"},
		{"America/New_York", "0 */1 * * *", "2026-11-01T00:30", "11-01 01:00 EDT|11-01 02:00 EST"},
		{"Europe/London", "30 1 * * *", "2026-10-25T00:00", "10-25 01:30 BST|10-26 01:30 GMT"},
		{"Europe/London", "@daily", "2026-10-24T12:00", "10-25 00:00 BST|10-26 00:00 GMT"},
		// A dense schedule keeps its future past the repeated hour: the console skips the whole repeated interval.
		{"America/New_York", "* */1 * * *", "2026-11-01T01:58", "11-01 01:59 EDT|11-01 02:00 EST|11-01 02:01 EST"},
		{"America/New_York", "*/5 1 * * *", "2026-11-01T01:50", "11-01 01:55 EDT|11-02 01:00 EST|11-02 01:05 EST"},
		{"America/New_York", "* 0-23 * * *", "2026-11-01T01:59", "11-01 02:00 EST|11-01 02:01 EST"},
		// Half-hour shifts (Lord Howe: +11 to +1030 at 02:00 on April 5, +1030 to +11 at 02:00 on October 4, 2026).
		{"Australia/Lord_Howe", "45 1 * * *", "2026-04-05T00:00", "04-05 01:45 +11|04-06 01:45 +1030"},
		{"Australia/Lord_Howe", "*/20 1 * * *", "2026-04-05T01:20", "04-05 01:40 +11|04-06 01:00 +1030|04-06 01:20 +1030"},
		{"Australia/Lord_Howe", "*/15 */1 * * *", "2026-04-05T01:20", "04-05 01:30 +11|04-05 01:45 +11|04-05 02:00 +1030|04-05 02:15 +1030"},
		{"Australia/Lord_Howe", "*/15 * * * *", "2026-04-05T01:20", "04-05 01:30 +11|04-05 01:45 +11|04-05 01:30 +1030|04-05 01:45 +1030|04-05 02:00 +1030"},
		// Spring forward by half an hour: a slot in the gap runs half an hour later.
		{"Australia/Lord_Howe", "15 2 * * *", "2026-10-04T00:00", "10-04 02:45 +11|10-05 02:15 +11"},
		{"Australia/Lord_Howe", "*/30 * * * *", "2026-10-04T01:00", "10-04 01:30 +1030|10-04 02:30 +11|10-04 03:00 +11"},
	}
	for _, c := range cases {
		want := strings.Split(c.want, "|")
		got := slots(t, c.expr, zone(t, c.zone), c.start, len(want))
		if strings.Join(got, "|") != c.want {
			t.Errorf("%s %q from %s:\n got %s\nwant %s", c.zone, c.expr, c.start, strings.Join(got, "|"), c.want)
		}
	}
}

func TestDayFieldsFollowClassicCron(t *testing.T) {
	// Day of month and day of week both restricted match either: the 13th, or any Friday.
	got := slots(t, "0 9 13 * 5", zone(t, "Europe/Paris"), "2027-08-01T00:00", 4)
	want := "08-06 09:00 CEST|08-13 09:00 CEST|08-20 09:00 CEST|08-27 09:00 CEST"
	if strings.Join(got, "|") != want {
		t.Errorf("0 9 13 * 5: got %s, want %s", strings.Join(got, "|"), want)
	}
	got = slots(t, "0 9 13 * 5", zone(t, "Europe/Paris"), "2027-09-01T00:00", 3)
	want = "09-03 09:00 CEST|09-10 09:00 CEST|09-13 09:00 CEST"
	if strings.Join(got, "|") != want {
		t.Errorf("0 9 13 * 5: got %s, want %s", strings.Join(got, "|"), want)
	}
}

func TestNextIsStrictlyAfter(t *testing.T) {
	loc := zone(t, "Europe/Paris")
	tm, _ := ParseCron("0 9 * * *", loc)
	at := time.Date(2027, 1, 5, 9, 0, 0, 0, loc)
	if got := tm.Next(at); !got.Equal(at.AddDate(0, 0, 1)) {
		t.Errorf("Next(09:00) = %v, want the next day", got)
	}
	if got := tm.Next(at.Add(-time.Millisecond)); !got.Equal(at) {
		t.Errorf("Next(08:59:59.999) = %v, want %v", got, at)
	}
}

func TestParseAt(t *testing.T) {
	paris := zone(t, "Europe/Paris")
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		in   string
		want time.Time
		err  string
	}{
		{in: "2026-12-24T09:00:00+01:00", want: time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)},
		{in: "2026-12-24T08:00Z", want: time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)},
		{in: "2026-12-24T09:00", want: time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)},
		{in: "2026-12-24T09:00:30", want: time.Date(2026, 12, 24, 8, 0, 30, 0, time.UTC)},
		// Twice-occurring: the first, in summer time.
		{in: "2027-10-31T02:30", want: time.Date(2027, 10, 31, 0, 30, 0, 0, time.UTC)},
		{in: "2027-03-28T02:30", err: "the clocks go from 02:00 to 03:00"},
		{in: "2026-12-21T12:59", err: "not in the future"},
		{in: "2026-12-21T13:00+01:00", err: "not in the future"},
		{in: "tomorrow", err: "RFC 3339"},
	}
	for _, c := range cases {
		got, err := ParseAt(c.in, paris, now)
		switch {
		case c.err != "":
			var pe *protocol.Error
			if !errors.As(err, &pe) || pe.Code() != protocol.CodeInvalid || !strings.Contains(pe.Detail.Message, c.err) {
				t.Errorf("ParseAt(%q) = %v, %v; want invalid naming %q", c.in, got, err, c.err)
			}
		case err != nil || !got.Equal(c.want):
			t.Errorf("ParseAt(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}
}

func TestOnceTiming(t *testing.T) {
	at := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	o := onceTiming{at: at}
	if got := o.Next(at.Add(-time.Second)); !got.Equal(at) {
		t.Errorf("Next before = %v", got)
	}
	if got := o.Next(at); !got.IsZero() {
		t.Errorf("Next at = %v, want none", got)
	}
}

func TestTimingText(t *testing.T) {
	for expr, want := range map[string]string{
		"30 22 * * 1-5":      "At 22:30, Monday through Friday",
		"0 9 * * *":          "At 09:00",
		"0 9,17 * * *":       "At 09:00 and 17:00",
		"*/15 * * * *":       "Every 15 minutes",
		"* * * * *":          "Every minute",
		"0 * * * *":          "Every hour",
		"@hourly":            "Every hour",
		"@daily":             "At 00:00",
		"@weekly":            "At 00:00, Sunday",
		"@monthly":           "At 00:00, on day 1 of the month",
		"@yearly":            "At 00:00, on day 1 of the month, in January",
		"30 * * * *":         "At minute 30 of every hour",
		"0 9 13 * 5":         "At 09:00, on day 13 of the month or on Friday",
		"0 9 1,15 * *":       "At 09:00, on day 1 and 15 of the month",
		"0 9 * jan,jul MON":  "At 09:00, Monday, in January and July",
		"0 8 * * SAT,SUN":    "At 08:00, Saturday and Sunday",
		"0 0 * * 7":          "At 00:00, Sunday",
		"0 0 */2 * *":        "At 00:00, on every 2nd day of the month",
		"*/10 9-17 * * 1-5":  "Every 10 minutes during hour 9 through 17, Monday through Friday",
		"5 */2 * * *":        "At minute 5 of every 2nd hour",
		"0 22-2 * * *":       "At minute 0 of hour 22 through 2",
		"0 0 1 3-5 *":        "At 00:00, on day 1 of the month, in March through May",
		"0,30 * * * *":       "At minute 0 and 30 of every hour",
		"* 9 * * *":          "Every minute during hour 9",
		"0 9 * * 1-5/2":      "At 09:00, every 2nd from Monday through Friday",
		"not a cron at all!": "not a cron at all!",
	} {
		if got := TimingText(expr); got != want {
			t.Errorf("TimingText(%q) = %q, want %q", expr, got, want)
		}
	}
}

func TestParseAtHalfHourShifts(t *testing.T) {
	lordHowe := zone(t, "Australia/Lord_Howe")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first := time.Date(2026, 4, 4, 14, 45, 0, 0, time.UTC)
	if wallTime(first.In(lordHowe)) != wallTime(first.Add(30*time.Minute).In(lordHowe)) {
		t.Fatal("control: 01:45 on April 5 does not occur twice in Lord Howe")
	}
	// Twice-occurring across a half-hour fall-back: the first occurrence, in summer time.
	if got, err := ParseAt("2026-04-05T01:45", lordHowe, now); err != nil || !got.Equal(first) {
		t.Errorf("ParseAt(01:45) = %v, %v; want %v", got, err, first)
	}
	// Just outside the repeated half hour: one occurrence each.
	if got, err := ParseAt("2026-04-05T01:29", lordHowe, now); err != nil || !got.Equal(time.Date(2026, 4, 4, 14, 29, 0, 0, time.UTC)) {
		t.Errorf("ParseAt(01:29) = %v, %v", got, err)
	}
	if got, err := ParseAt("2026-04-05T02:00", lordHowe, now); err != nil || !got.Equal(time.Date(2026, 4, 4, 15, 30, 0, 0, time.UTC)) {
		t.Errorf("ParseAt(02:00) = %v, %v", got, err)
	}
	// A half-hour spring-forward gap is refused, naming it.
	if _, err := ParseAt("2026-10-04T02:15", lordHowe, now); err == nil || !strings.Contains(err.Error(), "the clocks go from 02:00 to 02:30") {
		t.Errorf("ParseAt(02:15 in the gap) = %v; want the gap named", err)
	}
	// One-hour fall-back in New York: the first, in EDT.
	ny := zone(t, "America/New_York")
	if got, err := ParseAt("2026-11-01T01:30", ny, now); err != nil || !got.Equal(time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)) {
		t.Errorf("ParseAt(NY 01:30) = %v, %v", got, err)
	}
}

func TestDenseCronHasANextSlotAfterEveryMinuteOfFallBack(t *testing.T) {
	for _, c := range []struct{ zone, from string }{
		{"America/New_York", "2026-11-01T04:00:00Z"},
		{"Australia/Lord_Howe", "2026-04-04T14:00:00Z"},
	} {
		loc := zone(t, c.zone)
		from, _ := time.Parse(time.RFC3339, c.from)
		for _, expr := range []string{"* */1 * * *", "*/5 1 * * *", "* 0-23 * * *", "* 1 * * *", "*/15 1,2 * * *"} {
			tm, err := ParseCron(expr, loc)
			if err != nil {
				t.Fatal(err)
			}
			for at := from; at.Before(from.Add(4 * time.Hour)); at = at.Add(time.Minute) {
				next := tm.Next(at)
				if next.IsZero() || !next.After(at) || next.Sub(at) > 25*time.Hour {
					t.Errorf("%s %q after %s: next %v", c.zone, expr, at.In(loc).Format("15:04 MST"), next)
					break
				}
				if repeatsWallTime(next) {
					t.Errorf("%s %q after %s: next %s repeats a wall time", c.zone, expr, at.Format(time.RFC3339), next.In(loc).Format("15:04 MST"))
					break
				}
			}
		}
	}
}
