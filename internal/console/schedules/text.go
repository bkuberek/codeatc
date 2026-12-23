package schedules

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TimingText is a cron expression in English words, for the UI and `atc schedule list` (schedules.md, "Owner
// routes"). A day of month and a day of week both restricted match either, as crontab reads them. An expression the
// formatter cannot read is given back as it is.
func TimingText(expr string) string {
	f := expand(expr)
	if len(f) != 5 {
		return expr
	}
	minute, okM := parseField(f[0], 0, 59, nil)
	hour, okH := parseField(f[1], 0, 23, nil)
	dom, okD := parseField(f[2], 1, 31, nil)
	month, okMo := parseField(f[3], 1, 12, monthNames)
	dow, okW := parseField(f[4], 0, 7, dayNames)
	if !okM || !okH || !okD || !okMo || !okW {
		return expr
	}
	text := timeOfDay(minute, hour)
	var days []string
	switch {
	case !dom.any && !dow.any:
		days = append(days, domText(dom)+" or on "+dow.describe(dayName, "day of the week"))
	case !dom.any:
		days = append(days, domText(dom))
	case !dow.any:
		days = append(days, dow.describe(dayName, "day of the week"))
	}
	if !month.any {
		days = append(days, "in "+month.describe(monthName, "month"))
	}
	if len(days) > 0 {
		text += ", " + strings.Join(days, ", ")
	}
	return text
}

// domText is the day-of-month field in words.
func domText(dom field) string {
	if dom.everyStep() {
		return fmt.Sprintf("on every %s day of the month", ordinal(dom.items[0].step))
	}
	return "on day " + dom.describe(ordinalNone, "day") + " of the month"
}

// timeOfDay is the minute and hour fields in words.
func timeOfDay(minute, hour field) string {
	switch {
	case minute.single() && hour.single():
		return "At " + clock(hour.items[0].from, minute.items[0].from)
	case minute.single() && hour.singles() && len(hour.items) <= 6:
		var times []string
		for _, h := range hour.items {
			times = append(times, clock(h.from, minute.items[0].from))
		}
		return "At " + joinAnd(times)
	case minute.any && hour.any:
		return "Every minute"
	case minute.single() && hour.any:
		if minute.items[0].from == 0 {
			return "Every hour"
		}
		return fmt.Sprintf("At minute %d of every hour", minute.items[0].from)
	case minute.everyStep() && hour.any:
		return fmt.Sprintf("Every %d minutes", minute.items[0].step)
	case hour.any:
		return "At minute " + minute.describe(ordinalNone, "minute") + " of every hour"
	case minute.single() && hour.everyStep():
		return fmt.Sprintf("At minute %d of every %s hour", minute.items[0].from, ordinal(hour.items[0].step))
	case minute.any:
		return "Every minute during hour " + hour.describe(ordinalNone, "hour")
	case minute.everyStep():
		return fmt.Sprintf("Every %d minutes during hour %s", minute.items[0].step, hour.describe(ordinalNone, "hour"))
	}
	return "At minute " + minute.describe(ordinalNone, "minute") + " of hour " + hour.describe(ordinalNone, "hour")
}

func clock(h, m int) string { return fmt.Sprintf("%02d:%02d", h, m) }

// item is one comma-separated part of a field: a value, a range, or a step over either or over the whole field.
type item struct {
	from, to, step int
	// all says the part is * or ?, stepped or not.
	all bool
}

// field is a parsed field: its parts, and whether it matches every value.
type field struct {
	items    []item
	any      bool
	min, max int
}

func (f field) single() bool {
	return len(f.items) == 1 && !f.items[0].all && f.items[0].from == f.items[0].to && f.items[0].step <= 1
}

func (f field) singles() bool {
	for _, it := range f.items {
		if it.all || it.from != it.to {
			return false
		}
	}
	return true
}

// everyStep says the field is */n.
func (f field) everyStep() bool {
	return len(f.items) == 1 && f.items[0].all && f.items[0].step > 1
}

var (
	monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
	dayNames   = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}
)

// parseField reads a field for words only: the library has checked it already.
func parseField(s string, lo, hi int, names map[string]int) (field, bool) {
	out := field{min: lo, max: hi}
	value := func(v string) (int, bool) {
		if n, ok := names[strings.ToLower(v)]; ok {
			return n, true
		}
		n, err := strconv.Atoi(v)
		return n, err == nil && n >= lo && n <= hi
	}
	for _, part := range strings.Split(s, ",") {
		var it item
		rng, stepText, stepped := strings.Cut(part, "/")
		if stepped {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return field{}, false
			}
			it.step = n
		}
		switch rng {
		case "*", "?":
			it.all, it.from, it.to = true, lo, hi
		default:
			a, b, isRange := strings.Cut(rng, "-")
			from, ok := value(a)
			if !ok {
				return field{}, false
			}
			it.from, it.to = from, from
			if isRange {
				if it.to, ok = value(b); !ok {
					return field{}, false
				}
			} else if stepped {
				it.to = hi
			}
		}
		out.items = append(out.items, it)
	}
	out.any = len(out.items) == 1 && out.items[0].all && out.items[0].step <= 1
	return out, true
}

// namer writes one value of a field.
type namer func(int) string

func ordinalNone(n int) string { return strconv.Itoa(n) }

func dayName(n int) string {
	return time.Weekday(n % 7).String()
}

func monthName(n int) string { return time.Month(n).String() }

// describe writes the field's parts: "1 and 15", "Monday through Friday", "every 2nd from 1 through 31".
func (f field) describe(name namer, unit string) string {
	var parts []string
	for _, it := range f.items {
		switch {
		case it.all && it.step > 1:
			parts = append(parts, "every "+ordinal(it.step)+" "+unit)
		case it.all:
			parts = append(parts, "every "+unit)
		case it.step > 1:
			parts = append(parts, fmt.Sprintf("every %s from %s through %s", ordinal(it.step), name(it.from), name(it.to)))
		case it.from == it.to:
			parts = append(parts, name(it.from))
		default:
			parts = append(parts, name(it.from)+" through "+name(it.to))
		}
	}
	return joinAnd(parts)
}

func ordinal(n int) string {
	suffix := "th"
	switch {
	case n%100 >= 11 && n%100 <= 13:
	case n%10 == 1:
		suffix = "st"
	case n%10 == 2:
		suffix = "nd"
	case n%10 == 3:
		suffix = "rd"
	}
	return strconv.Itoa(n) + suffix
}

func joinAnd(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}
