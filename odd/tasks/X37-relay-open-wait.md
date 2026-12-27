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

The subscription invariant and Work deadline are separate commits for independent review.

## Validation

The store ordering regression failed before the fix in all four cases. The account fixture regression failed before initialization was enforced. The watch-delivery test passed 20 consecutive runs with the race detector, on one loaded CPU, on SQLite and Postgres. The first-key ordering and concurrent desired-state read regressions each passed 20 consecutive runs with the race detector on one CPU beside a CPU loader, on both SQLite and Postgres. The existing missing-secret recovery guard remains covered.
