# C1 Stop idle workers

Branch `feat/stop-idle-workers`. Specs: coordinators.md ("Rules in the coordinator brief", "Idle-worker safeguard"), console-api.md ("Settings"), and data-model.md ("Idle-worker tracking").

## Scope

The coordinator brief requires an immediate next assignment or a stop after reviewing a finished worker's result. Waiting on review or CI that the worker will act on is unfinished work. Regenerated coordinator briefs cover every tracker and review policy.

A project setting, **Stop idle workers after**, defaults to 30 minutes, with 0 disabling the safeguard. The console warns the launching coordinator before requesting a graceful stop, retaining the worktree. Standing roles, coordinators, driven and observed sessions, pending deliveries and commands, paused projects, manual autonomy, and hands-off are excluded.

## Decisions

The safeguard trusts reported lane turn state, so it depends on accurate provider state rather than terminal silence. Tracking starts conservatively at the first eligible supervisor observation. Migration 0036 adds the setting and persistent watches for both database backends; database copies include the watches.

A five-minute grace period starts when the supervisor observes admission of the warning. The coordinator can answer in that thread to defer for another full idle interval. The notice supplies an explicit owner-addressed reply command because system notices have no implicit reply destination. This also preserves the coordinator's reason in the owner's inbox. Other senders cannot extend the deadline. Eligibility checks, warning creation, and stop requests share a serialized transaction; new work, generation changes, or loss of eligibility reset tracking.

## Tests

Focused store tests cover timeout boundaries, admission before grace, coordinator acknowledgement, unrelated replies, turn-state cancellation, exemptions, settings validation, owner launches, on-demand roles, generation changes, and persistence across store reopen. API tests cover defaults, explicit off, updates, owner reads, and agent reads. Browser tests cover desktop and phone settings persistence, disabling, and layout. Messaging tests verify the explicit acknowledgement route.

Validation:

- `go test ./...` passes on SQLite and Postgres, using temporary home directories and a disposable Postgres server with data in tmpfs. A terminal relay assertion failed once during a SQLite run; the unchanged full rerun passed.
- `go test -tags browser ./internal/integration/browser/` passes, including desktop and phone settings checks and screenshots.
- `node --test web/app/*.test.js` passes all 289 tests.
- `mise x golangci-lint@2.15.0 -- golangci-lint run` reports zero issues.

## Not done

Provider turn-state detection is a separate change. Migrations 0032–0035 belong to other integration branches; local empty placeholders support isolated validation and are excluded from the commit.

## Review: new work and conditional stops

Review branch `fix/c1-review`.

The review reproduced a new instruction being queued and admitted between supervisor checks while discovery still reported the preceding idle state. Work messages and commands now invalidate tracking transactionally, cancel only automatic stops, and require a later idle transition before rearming. Migration 0037 persists the invalidation and authorizing stop evidence. Automatic desired-state stops carry that evidence; the daemon checks current complete discovery and durable local work barriers immediately before signalling. Explicit owner stops keep their behavior.

The supplied admitted-work regression fails before this fix and passes afterward. Additional cases cover commands, fresh idle evidence, cancellation of pending automatic requests, and daemon rejection of active or locally invalidated turns.

## Review: retained worktrees

The real-tmux regression confirmed that an ordinary graceful stop removed a clean, pushed worktree. Idle stops now explicitly persist and propagate `keep_worktree` (migration 0038). The daemon records retention before signalling and honours it during immediate cleanup, startup sweeps, and daily sweeps, reporting reason `retained`. Explicit owner removal still works. The regression now verifies retention after stop and daemon restart, then verifies explicit removal. A capability gate prevents older daemons from receiving automatic stops whose guard or retention options they would ignore.

## Review: periodic supervision

The supplied regression reproduced that an overdue idle worker was never warned without another hub notification. Startup and periodic supervision now invoke the same idle-worker scanner as the debounced hub path. The regression passes with injected clock advancement and no later daemon snapshot. The store's serialized transaction and the hub debounce remain in place.

Review validation reproduced all three supplied regressions on the unchanged review base. They pass after the fixes on SQLite and Postgres. Full Go suites pass on both backends, using temporary home directories and a disposable tmpfs Postgres server. The full browser suite and all 296 JavaScript tests pass, and lint reports zero issues. Real-tmux tests cover final signal refusal, explicit owner stop, retained clean worktrees, restart sweeps, and explicit removal.
