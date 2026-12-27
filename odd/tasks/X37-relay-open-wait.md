# X37 Relay delivery and bounded tracker startup

Branch `fix/x37-relay-open-wait`. Specs: console-api.md (Subscriptions and provider sign-in), worker-protocol.md (On-demand relay WebSocket), data-model.md and metrics.md (subscription attribution), work.md (The work relay).

## Root cause

The sign-in failure was not a desired-state polling interval. Relay creation bumps the machine's desired revision and pokes the console hub immediately. The watch handler reads the revision after subscribing to that hub, and the daemon's watch loop signals its separate desired-state reader. Heartbeats provide recovery rather than the normal delivery path.

The browser's account fixture could insert subscription keys before its disposable daemon first read desired state and initialized the subscription secret. Subsequent desired-state reads refused the missing secret, returning HTTP 500 quickly on every attempt. No relay could reach the daemon. A deterministic fixture regression reproduced the failure without starting a worker poll. Four store cases also reproduced keys committing before any secret: detection and usage attribution, both standalone and in an upload-style transaction.

The same ordering is accepted by the production event API: an authenticated upload dispatches `usage.subscription` to `DetectSubscription`, and usage session, window, and minute reports call `ResolveSubscription`. Neither route requires a previous desired-state read. Normal daemon detection learns the secret first, but that client behavior cannot enforce a server invariant. Sign-in only wakes detection. Migration 0040 adds email fields and updates display-name flags; it creates no subscription keys. Database copy preserves keys and secret in one destination transaction while both stores are exclusive.

In the loaded Postgres reproduction, desired-state reads that delivered a relay took 26–148 ms and relay dials took 3–60 ms. A regression with a one-hour watch poll and no further heartbeat opened a sign-in relay through the watch hint in 183 ms. Increasing the 10-second open limit would hide the symptom without repairing the persistent refusal.

## Changes

The store enforces the invariant: no subscription key is committed without the console's subscription secret. Detection and usage attribution initialize or validate the secret inside their existing write transaction before accepting a nonempty key. A desired-state read rechecks the secret if a first-key transaction committed between its initial lookup and its check for existing keys. Existing keys with a genuinely missing secret still require restoring the backup; no replacement secret is generated.

The account fixture regression retains the early report ordering to verify the server fix. Production and browser sign-in keep the existing 10-second relay-open limit.

The Work view uses a `work` relay even when its tracker is a file such as `lanes.md`; this is separate from the Files browser's `files` relay. The Files relay already bounds opening and individual answers. The Work hub lacked a deadline after its socket opened: a daemon that answered WebSocket pings but sent no tracker snapshot could leave the page reading forever. The console now requires a first snapshot or unscoped tracker error within 45 seconds after opening, matching its existing one-shot read allowance and allowing the daemon's 30-second read deadline plus transport margin. It closes a silent relay, publishes an actionable machine-unreachable error, clears the reading indicator, and uses its normal retry. Item answers and keepalive traffic do not satisfy that deadline. An unchanged tracker can remain silent after its first answer.

The subscription invariant and Work deadline are separate commits for independent review.

## Validation

The store ordering regression failed before the fix in all four cases. The account fixture regression failed before initialization was enforced. The watch-delivery test passed 20 consecutive runs with the race detector, on one loaded CPU, on SQLite and Postgres. The first-key ordering and concurrent desired-state read regressions each passed 20 consecutive runs with the race detector on one CPU beside a CPU loader, on both SQLite and Postgres. The existing missing-secret recovery guard remains covered.

The silent-open Work regression failed against the original relay implementation and passed with the deadline. Both that test and the first-answer silence regression passed 20 consecutive race-enabled runs on a loaded CPU, on SQLite and Postgres. A browser regression verifies that the visible failure replaces the reading indicator.

The complete `internal/console/logins` and `internal/console/work` packages passed with `-race` on SQLite and Postgres. All 330 `node --test web/app/*.test.js` tests passed. `mise x golangci-lint@2.15.0 -- make lint` reported zero issues, and `make hygiene` passed with the private denylist. The complete store package was selected once per backend in eight short batches to avoid the execution host's long-run limit: SQLite passed 267 tests and skipped 17 backend-specific tests; Postgres passed 281 and skipped three. Interrupted earlier attempts are not counted. The full browser package is delegated to CI; the targeted browser gates provide the local UI coverage.

## Missing-secret recovery coverage

Detection and usage attribution are tested with a previously unseen key after the existing secret is deleted, both standalone and inside an upload-style transaction. All four cases refuse the key, retain the original key, and leave the secret table empty. Each case passed 20 loaded race-enabled runs on SQLite and Postgres.

The data model now states the operational consequence: a nonempty-key upload in this state fails as a whole, so its machine cannot advance the event stream until the backup is restored. This fail-closed behavior is intentional. Metrics and sign-in documentation link to that authoritative invariant instead of repeating it.

## Refresh and deadline ownership

Refresh after a failed first answer now requests a new relay immediately and reports success when that read is requested, instead of returning false until the automatic retry. Starting the read cancels its pending retry timer. A regression sets the automatic retry an hour away, observes the bounded failure, posts Refresh, and receives the new snapshot through a new relay.

Only a live Work hub supplies the initial-answer deadline to the shared relay reader. Folder checks and one-shot tracker reads retain their own request deadlines; both succeed even with a one-nanosecond live-hub deadline in the regression configuration. The reader records that an initial answer was accepted, so a concurrently fired timer cannot relabel it as an initial-answer timeout.

The five Work regressions each passed 20 consecutive loaded race-enabled runs on SQLite and Postgres. The silent-tracker browser regression also completed a fresh 20-run gate on Postgres with Chrome stable. The complete Work package passed on both backends, and lint reported zero issues.
