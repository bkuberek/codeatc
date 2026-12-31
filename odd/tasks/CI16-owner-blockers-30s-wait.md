# CI16 Owner blockers test waits 30 seconds

Branch `ci/ci16-owner-blockers-wait`. Specs: work.md ("Sessions on an item", "Database cost").

## Scope

`TestOwnerBlockersOnTheWorkPage` took 30.3 seconds in each of its four subtests, about 121 seconds in all, on both backends. Timing each step of one subtest showed that 29.5 of the 30.3 seconds went to one wait: a second owner request asked while the radar is open, and the test waiting for its row to show Answer.

The cause is in the product. The Work stream reads a project's sessions and requests again after a change the console commits, at most once every `SessionsEvery` (5 seconds; the browser tests set 1 second). A change that arrived inside that interval was dropped rather than deferred: the stream skipped the read and nothing read it later, so the view kept the old requests until an unrelated change woke the stream. In the test nothing else changed, and the next wake came from the messaging module's release loop, whose first look runs after `messaging.DefaultReleaseEvery` (30 seconds) and pokes the console because a machine has a queued message. With the release loop set to 3 seconds the same subtest took 3.4 seconds, which named the timer.

In production the same drop meant that an owner request, a session's start or end, or any other change committed within 5 seconds of the view's last read did not show until some later change.

The fix:

- `internal/console/work`: the stream reads a change inside the interval when the interval ends. `hub.readAfter` reads for a change at a given time: nothing when a read began at or after it (that read saw the change), else the time left in the interval, which the stream waits out on a timer and then reads. Several changes inside one interval cost one read at its end. A forced read (`hub.loadSessions`, when a view opens and after `atc_progress`) is unchanged.
- The test asks its requests through the route `atcd` forwards `atc ask --item` to (`POST /v1/machines/{id}/requests`) rather than writing them to the store, so the console tells the open pages as it does for a real ask.
- work.md says a change inside the 5 seconds is read at their end.

## Decisions

- The deferral lives in each stream's loop, keyed on the time of the change, rather than in a hub-wide timer that pokes the console: a poke wakes every stream of every page, and with two viewers each would defer again and poke again every interval. A stream whose timer fires after another viewer's read has nothing to read.

## Tests

- New `TestAChangeInsideTheReadIntervalShowsAtItsEnd` (`internal/console/work`): a request stored and announced within the interval after the view opened shows without any later change. It failed before the fix (timed out after 5 seconds) and passes after.
- `TestOwnerBlockersOnTheWorkPage`, headless shell, before and after:

| Backend | Before (each subtest) | Before (total) | After (each subtest) | After (total) |
|---|---|---|---|---|
| SQLite | 30.27–30.52 s | 121.5 s | 1.80–2.21 s | 7.8 s |
| Postgres | 30.4 s (CI) | 122.4 s (CI) | 1.89–2.26 s | 8.4 s |

- `go test -race ./internal/console/work/` on SQLite and Postgres.
- Stress gate (`scripts/stress.sh`, 20 runs, `-race`, two loaded CPUs) for both tests on SQLite and Postgres: the unit test passed 20 of 20 on both backends; the browser test passed 20 of 20 on SQLite and 98 of 100 on Postgres (20, 20 and 40 runs, one failure in each of the first two). Both failures came before the changed path: once the page never finished booting, once it showed no items after its reload, the "tracker holds no item" flake recorded for this test before this change. The test before this change passed 20 of 20 on Postgres in 2,508 seconds, against 221 to 492 seconds for these runs.
- The Work view's other browser tests: the Work, owner, radar, sheet, folders and project-settings tests that use the same world (28 tests) pass.

## Not done

- Chrome stable was not available locally; the headless shell ran the browser tests, and CI runs them in Chrome stable.
- The rare first-load flake of this test (the page boots without items) is left to its own task.
