---
status: landed
---
# D3 Demo CI fixes

Branch `feat/demo`. Specs: demo.md ("History", "Tests").

## Scope

Two failures of the pull request's CI. The demo's start-and-stop test was not ready within three minutes on either backend, and `TestSendToEachAddress` in the schedules module failed once on Postgres with "the schedule's next run moved".

## Decisions

- **The demo was slow, not stuck.** CI runs the suite with the race detector (`make test`). The demo's console runs on SQLite through a pure-Go driver, whose every memory access the race detector instruments. Writing the 30 days of usage history took about 60 seconds on a fast 32-core machine, as one `AddUsageMinute` upsert a row (a read, then the upsert, for some twenty-four thousand rows), against under two seconds without the race detector. A 4-core runner that runs three other packages at the same time went past three minutes. Nothing was missing on the runner: the test passed in an `ubuntu:24.04` container with the CI's packages and four CPUs.
- **The history is written in batches of 20 rows a statement** through a new store method, `SeedUsageMinutes`, which only the demo calls. It inserts new rows and adds to none, so a key that is already there fails the call. Under the race detector 20 was fastest: one row a statement took 19 seconds, 20 rows 9, 200 rows 17 and 1000 rows 71, as the SQL rewrite and SQLite's parse grow faster than the statement. With the daily rollup the history now takes about 14 seconds there.
- **A machine works on each of its projects once.** The history gave a machine a project's mix once for each of the project's repositories it holds, so two rows could share a key. Each machine now has each of its projects once.
- **The demo reports its start.** `Options.Progress` is called with each step; the test keeps the steps with their times and, when the demo is not ready, fails with them and the step it was still waiting for. The wait for the machines names those that did not connect.
- **The schedules flake was the test's race, not the store's.** The rig's timer never fired on its own, but a change pokes the timer loop, which reads the earliest next run and compares it with the store's clock. A test that set the fake clock to a schedule's next run before the loop read let the loop fire the schedule while the test fired it too; the store rightly refused the second firing. The rig now gives the loop a timer store with no runs, so only the tests fire, as they always meant to. The loop itself is tested on its own in `timer_test.go`.

## Tests

The demo's test under the race detector, in an `ubuntu:24.04` container with four CPUs and the CI's setup, and the whole suite there with `go test -race ./...`. The schedules race was shown by widening its window in the rig (a poke and a sleep between the test's read of the schedule and its firing): the test then failed at `actions_test.go:96` with the CI's message every time, and passed with the fix. `go test -p 4 ./...` on SQLite and on a Postgres 16 in a container; `golangci-lint run ./...` (2.15); `make hygiene` with the private denylist.

## Not done

- Nothing measured how the other packages' tests behave under the race detector on a 4-core runner; only the two failures were looked at.
