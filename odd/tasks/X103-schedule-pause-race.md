# X103 A paused schedule keeps firing after a racing timing edit; a resume uses a stale timing

Branch `fix/x103-schedule-pause-race`. Specs: schedules.md ("Firing", "Tests"), data-model.md ("Schedules").

## Scope

Two owner routes computed `next_run_at` from a schedule they read without a lock, and the store wrote that value as given.

1. `PATCH /v1/schedules/{schedule}` with a new timing decided from its unlocked read whether the schedule was paused. A pause that committed between the read and `UpdateSchedule` (from another tab, or from the console when it archives a project, revokes a machine or deletes a lane) left the row paused with a `next_run_at`. That breaks "a paused schedule has no `next_run_at`": the timer fired it at every slot while every page showed it paused.
2. `POST /v1/schedules/{schedule}/resume` computed the next slot from the timing and the zone it read before `SetSchedulePaused` locked the row. A timing edit, or a change of `time_zone`, that committed in between left the schedule on the old timing's slot or the old zone's, so it fired once at a time its stored cron does not name.

Both now compute the next run inside the transaction. `store.UpdateSchedule` and `store.SetSchedulePaused` take a `store.NextRun` function and call it with the row they lock and the `time_zone` row they read in the same transaction. An edit that meets a paused row writes no next run; a resume that meets an edited timing or zone starts on that timing in that zone. The schedules module's `nextAfter(now)` supplies the function.

## Decisions

- The zone is read from `console_settings` inside the transaction, not from the store's memory copy: a settings change updates the memory copy after its commit, and the schedule's transaction can take the events lock in between. Before the console settles a zone there is no row, and the memory copy's default applies.
- `now` stays the request's clock, read before the transaction. The routes' window was never about `now`, and keeping it there keeps the module's injected clock the only time source.
- The Q4 finding also suggested that `fireSchedule` skip a locked row that is paused. No writer can now leave a paused row with a next run, and no route can build one to test the guard, so it is left out.

## Tests

Each test commits a change between a route's read and its write, from the module's clock, which the routes read in that window. All three failed on `origin/main`.

- `TestTimingEditRacingAPauseLeavesItPaused`: a pause inside a cron edit leaves the schedule paused, with the edited cron and no next run; resumed, it runs on the edited cron. Before: paused with a next run.
- `TestResumeRacingATimingEditUsesTheEditedTiming`: a resume around a cron edit starts on the edited cron's slot. Before: the old cron's.
- `TestResumeRacingAZoneChangeUsesTheNewZone`: a resume around a change of `time_zone` starts at 09:00 in the new zone. Before: 09:00 in the old zone.

The stress gate passed for all three (20 runs each, `-race`, two loaded CPUs) on SQLite and Postgres. `internal/store` and `internal/console/schedules` pass on both backends.

## Review fix

The review found that rows the old race had already written (`paused = true` with a `next_run_at`) would still fire after the upgrade, because `fireSchedule` checked only `next_run_at`. No migration: the guard is in `fireSchedule`. In the transaction that locks the row, a paused row has its `next_run_at` cleared (`Queries.ClearPausedScheduleNext`) and nothing fires; the transaction commits. The Decisions entry that left this guard out no longer holds: the writers are fixed, but rows written before the fix remain.

`TestPausedRowWithADueNextRunDoesNotFire` inserts the bad row directly, fires it when due, and asserts no run was written and `next_run_at` is cleared and the schedule still paused. It failed before the guard. `schedules.md`, "Firing", step 1 says so.
