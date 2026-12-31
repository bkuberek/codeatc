# X140 Cron schedules at a daylight-saving fall-back

Branch `fix/x140-cron-dst-fall-back`. Spec: schedules.md ("Timing", "Daylight saving" and "Once"; "Tests").

## Scope

Two defects in `internal/console/schedules/timing.go`, both at a fall-back:

- A dense cron whose hour field is not literally `*` (`* */1 * * *`, `*/5 1 * * *`, `* 0-23 * * *`) lost its next run. After the first occurrence of 01:59 in America/New_York on November 1, 2026, the library's next candidates were the minutes of the repeated hour; the console skipped them one at a time, gave up after four, and answered "no next slot". The firing then stored `next_run_at = NULL` on an active schedule, which the timer never looks at again.
- Repeat detection and the once-schedule's choice of occurrence both looked exactly one hour back. In Australia/Lord_Howe, whose clocks go back half an hour (02:00 to 01:30 on April 5, 2026), `45 1 * * *` ran 01:45 twice, and `at 2026-04-05T01:45` took the second occurrence, half an hour late, because `time.Date` picks the second occurrence there.

## Decisions

- The repeated interval comes from the zone's actual offset change (`time.Time.ZoneBounds`): it starts at the change and is as long as the offset went back. A candidate inside it is a second occurrence. `Next` then resumes the library's search at the interval's end instead of stepping candidate by candidate, so it needs no iteration bound and never answers "none" because of suppressed slots. Each pass either returns or moves past one offset change.
- A once-schedule's local time resolves to its first occurrence from the same interval, whichever occurrence `time.Date` returned.
- The spring-forward behaviour is unchanged: a slot in a gap runs at its wall time moved forward by the gap, as the library computes it. The spec said "one hour later", which a half-hour gap contradicts; it now says "moved forward by the gap", with the Lord Howe example (`15 2 * * *` runs at 02:45).

## Tests

- `TestNextAcrossDaylightSaving` gained dense New York cases and Lord Howe half-hour cases for both transitions, `*`-hour and fixed-hour. `TestDenseCronHasANextSlotAfterEveryMinuteOfFallBack` checks every minute around both fall-backs: a next slot exists, is within a day, and never repeats a wall time. `TestParseAtHalfHourShifts` covers a twice-occurring time and the half-hour gap in Lord Howe and a twice-occurring time in New York. `TestFiringAtFallBackKeepsADenseScheduleRunning` and `TestOnceScheduleAtHalfHourFallBackTakesTheFirstOccurrence` run through the store and the firing.
- All five failed on the base commit and pass with the fix. `go test -race ./internal/console/schedules/` passed on SQLite and on Postgres.

## Not done

Nothing.
