# X32 Sign-in events recorded twice

Branch `fix/x32-sign-in-events`. Specs: [console-api.md](../../docs/specs/console-api.md#subscriptions-and-provider-sign-in), [worker-protocol.md](../../docs/specs/worker-protocol.md#on-demand-relay-websocket), and [data-model.md](../../docs/specs/data-model.md#event-catalog).

## Scope

Fix the sign-in integration test's event collection. It starts two logins but asserted their combined events as started, finished, started, finished. The original test failed once in 100 Postgres runs under CPU load with the CI sequence: started, started, finished, finished.

The console is the sole writer of both provider login events. The start route writes once for an accepted login; the finish method's mutex and terminal-state guard admit one outcome despite result, exit, disconnect, and cancel paths. The daemon sends the outcome over the relay and never journals these events. The failure is a proven test bug: the combined history belongs to two distinct login IDs, not duplicate events for one login.

## Decisions

The terminal state lives in memory and becomes visible before the finished event's transaction begins. A new login can therefore append its started event before the previous login appends its finished event. The sign-in and event specs promise no state-to-journal barrier or cross-login ordering. The messaging module has no provider-login event consumer. The subscriptions dialog in `web/app/accounts.js` polls login state and directly refreshes subscriptions on completion; `web/app/machines.js` independently refreshes on provider events. Neither reads the journal after seeing a terminal state or requires its finished event to be present already. Product behavior is unchanged; console-api.md now makes the existing semantics explicit.

The test waits for both finished events and groups the journal by `data.login_id`, requiring exactly one started and one finished event for each ID, the correct method and provider, and the expected signed-in or canceled outcome. A query-hook barrier before the first finish transaction deterministically lets the second started event overtake it on Postgres. The test asserts this interleaving occurred. SQLite admits one writer before the hook, so the barrier is disabled there while the same per-login assertions run. Cleanup releases the barrier even after a failed assertion. Waits check a condition or channel; deadlines only bound failures.

## Tests

- Original test: 100 Postgres runs with `-race` under CPU load on CPU 0; one failure reproduced the CI ordering.
- Corrected test: Postgres stress gate passed 20 consecutive runs with `-race`, pinned to CPU 0 beside a busy loop.
- Corrected test: SQLite stress gate passed 20 consecutive runs with `-race`, pinned to CPU 1 beside a busy loop.
- Complete changed package: `go test -race ./internal/console/logins/` on SQLite and Postgres passed.
- Hygiene: `make hygiene` passed with the private denylist.
- Lint: `mise x golangci-lint@2.15.0 -- make lint`, zero issues.
- Web unit tests: `node --test web/app/*.test.js`, 330 passed.

## Not done

The full Go suites were stopped at the coordinator's request; CI runs them. No UI or product code changed, and no migration was needed. No browser screenshots apply.
