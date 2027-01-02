# G54-P4 Project summary read

Branch `feat/0017-p4-summary`. Specs: console-api.md (Project summary read), work.md (Scheduled summaries), demo.md (Project summary reads), data-model.md (Settings).

## Scope

Adds the owner-only `GET /v1/projects?with=summary` read with live session counts by role and state, requests and conversation threads waiting on the owner, pending launch approvals, held launches, stored work summaries and seven days of estimated spend by provider. The ordinary list stays compatible. The summary cache lasts sixty seconds; current project membership and archive filtering remain outside it.

Work summaries refresh on the first connected browser and every ten minutes while a browser remains connected. One schedule serves all browsers, with one bounded batch in flight. The owner can disable or reset the default-on setting in Settings; explicit refresh remains available.

## Decisions

Spend uses the stats routes' retained usage sources and console time zone. Unknown prices stay null. Provider splits are objects keyed by provider ID. The summary includes the stored work row so the card list can use one response. Reconnection does not reset the shared cadence. The demo uses its existing real synthetic tracker readers and usage records for the new read and schedule.

## Tests

The API and schedule regression tests were run on the clean base: the summary was absent and the new setting was rejected. Coverage includes empty and archived projects, role/state counts, owner counts, retained usage, cache expiry, settings validation and reset, browser connections and cadence across reconnects. Browser coverage saves and reloads the setting on desktop and phone in light and dark.

- Full `go test -race` packages: store, console, coordinators and work, on SQLite and Postgres.
- `node --test web/app/*.test.js`, lint and hygiene with the configured private denylist.
- Settings browser checks at desk and phone sizes in light and dark, on headless Chromium and Chrome stable, plus the existing global Settings and Work browser flows.
- Twenty loaded repetitions with `-race` of every added or changed test on both backends, including Chrome stable for the browser tests. The query and settings checks also pass through `make stress`.

A shared temporary filesystem's per-user quota caused SQLite I/O failures and a browser process crash during integration checks. Fresh runs using a task-owned short directory on a disk-backed temporary filesystem passed, without changing a timeout or product code. The silent-tracker browser fixture now explicitly selects a live relay because scheduled once reads can appear first.

## Not done

The Projects card list belongs to the parallel list slice. It was absent from the base, so its switch to the combined read is left to that slice. No prototype code is merged.

## Review corrections

Queued scheduled reads now recheck browser presence and the setting at slot admission and relay reservation. Turning either off drops unstarted reads. The live Work hub shares admission with scheduled reads, excludes new scheduled reads and preempts an existing scheduled relay before starting its own reader. Regression tests exercise both queue transitions and both live-reader transitions using real tracker relays and batch-completion conditions.

Waiting counts use grouped queries for all projects, and only owner-waiting threads need project membership joins. Query-plan coverage seeds 100 projects and 100,000 retained session messages on both backends. SQLite statistics sampling is bounded for this fixture. Repeated SQLite checks use independent database files copied from one fully populated template, avoiding repeated bulk index construction while preserving the complete schema and dataset.

The summary cache also keys the latest committed event revision. This conservatively invalidates the shared batch on any event, including request, approval, message, launch-queue and session changes; usage-only changes retain the minute expiry. An owner-answer regression reads one request before answering and zero immediately afterward, without advancing the clock. Session-state coverage now expects immediate invalidation.

Review validation reran the complete store, console, coordinators and work packages with `-race` on SQLite and Postgres 16, the Settings and Work browser flows on both backends, all web unit tests, lint and hygiene. Mutation probes remove the queue guards and live exclusion independently: the tests fail with five admitted reads instead of four, and one scheduled read beside the live reader.
