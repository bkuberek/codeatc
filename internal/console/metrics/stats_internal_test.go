package metrics

import (
	"errors"
	"strconv"
	"testing"
	"time"
)

// The cache keeps 64 answers: the 65th drops the oldest. A refusal is not kept, and an answer older than a minute
// is computed again.
func TestTheStatsCacheKeepsSixtyFourAnswersForAMinute(t *testing.T) {
	now := time.Date(2026, 12, 13, 15, 0, 0, 0, time.UTC)
	c := newStatsCache(func() time.Time { return now })
	runs := map[string]int{}
	get := func(key string) {
		t.Helper()
		if _, err := c.get(key, func() (any, error) { runs[key]++; return key, nil }); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 65 {
		get(strconv.Itoa(i))
	}
	get("1")
	get("0")
	if runs["0"] != 2 || runs["1"] != 1 {
		t.Fatalf("runs = %v: the 65th answer must drop the oldest only", runs)
	}
	refused := 0
	for range 2 {
		if _, err := c.get("bad", func() (any, error) { refused++; return nil, errors.New("no") }); err == nil {
			t.Fatal("a refusal was answered")
		}
	}
	if refused != 2 {
		t.Fatalf("a refusal was kept: %d runs", refused)
	}
	now = now.Add(59 * time.Second)
	get("64")
	now = now.Add(2 * time.Second)
	get("64")
	if runs["64"] != 2 {
		t.Fatalf("runs of an answer older than a minute = %d", runs["64"])
	}
}

// A daily range starts at a midnight of the zone, moved by days and not by 24 hours, so a week holding the end of
// daylight saving time has one day of 25 hours, and a 24-hour range starts on a UTC hour.
func TestStatsRangesKeepTheZonesDays(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	now := time.Date(2026, 10, 28, 9, 30, 0, 0, paris) // the 25th had 25 hours
	w, err := parseStatsRange("7d", now, "Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 10, 22, 0, 0, 0, 0, paris).UnixMilli(); w.From != want || w.StepMs != dayMs || w.Step != "1d" {
		t.Fatalf("7d = %+v, want from %d", w, want)
	}
	if got, want := w.dayOf(time.Date(2026, 10, 25, 23, 59, 0, 0, paris).UnixMilli()), time.Date(2026, 10, 25, 0, 0, 0, 0, paris).UnixMilli(); got != want {
		t.Fatalf("the day of a 25-hour day's last minute = %d, want %d", got, want)
	}
	if d, ok := w.dayStart("2026-10-26"); !ok || d-time.Date(2026, 10, 25, 0, 0, 0, 0, paris).UnixMilli() != 25*time.Hour.Milliseconds() {
		t.Fatalf("the 26th starts %d", d)
	}
	month, _ := parseStatsRange("30d", now, "Europe/Paris")
	if want := time.Date(2026, 9, 29, 0, 0, 0, 0, paris).UnixMilli(); month.From != want {
		t.Fatalf("30d from = %d, want %d", month.From, want)
	}
	day, _ := parseStatsRange("24h", now, "Europe/Paris")
	if want := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC).UnixMilli(); day.From != want || day.StepMs != time.Hour.Milliseconds() {
		t.Fatalf("24h = %+v, want from %d", day, want)
	}
	if _, err := parseStatsRange("6h", now, "Europe/Paris"); err == nil {
		t.Fatal("6h was taken")
	}
	if w, _ := parseStatsRange("", now, "Europe/Paris"); w.Range != "7d" {
		t.Fatalf("the default = %s", w.Range)
	}
}
