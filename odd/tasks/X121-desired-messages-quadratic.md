# X121 Desired messages quadratic in held messages

Branch `fix/x121-desired-messages-quadratic`. Specs: messaging.md ("Guards").

## Scope

`store.DesiredMessages` decided the project hold of each queued message of a machine with a correlated `count(*)` of the project's messages of the last hour that rank before it, and only then sorted and kept 50. Its cost grew with the square of the messages queued in a project past its 300 an hour. The hold exists for loops, which keep storing held messages, so a few thousand of them on one machine made its desired-state read outlast `atcd`'s 15-second request timeout: the machine then got nothing from desired state, not its messages and not the owner's stop of the looping session.

The query now computes one cutoff per project of the machine's live sessions, in a materialized CTE: the `created_at` and `id` of the project's 301st message of the window (`LIMIT 1 OFFSET 300`, oldest first). A queued message passes the hold when its project has no such message or it ranks before it. That is the same set as before: the count of the project's window messages up to and including a message is at most 300 exactly when the message ranks before the 301st. Messages created before the window rank before any cutoff and pass, as before; a session with no project has no cutoff and passes, as before. The kill-switch hold, `at_worker` messages, ordering and the limit of 50 are unchanged.

The query reads nothing new and writes nothing, so no transaction or lock changes.

## Decisions

- A cutoff per project rather than walking the machine's messages and stopping at 50 eligible ones: one statement, the same on both backends, and the semantics map one to one onto the old condition. Written into messaging.md ("Guards", "Held means").
- `AS MATERIALIZED` keeps Postgres from inlining the CTE into the join and recomputing a project's cutoff per message; SQLite takes the same syntax.

## Tests

- `internal/console/messaging/q1msg_desired_load_test.go`, `TestQ1DesiredStateOfAMachineWithManyHeldMessagesAnswersInTime` (from the Q1 hunt): a machine's desired state with thousands of messages queued to a looping worker in a project past its limit, after the owner asks for a stop. See "Review fix" for its size and numbers.
- `internal/store/messages_routing_test.go`, `TestDesiredMessagesHoldStartsAfterTheProjectsLimitthMessage`: the project's 300th message of the hour is offered and the 301st is held, an `at_worker` message past the limit is offered, and another project on the same machine is not held. It passes against the old query too (same behaviour) and fails with the cutoff moved one message earlier.
- `go test -race` of `internal/store`, `internal/console` and its `coordinators`, `files`, `logins`, `messaging`, `requests`, `schedules`, `terminal` and `work` packages on SQLite and on Postgres 16, and of `internal/protocol/...`; `make stress` on the new and changed tests; lint; hygiene.

## Not done

Nothing.

## Review fix

The review found the query correct and the load test weak. The original test stored 2,500 messages with `CreateMessage` under `-race`, the only mode CI runs: on Postgres the old query answered in 886 ms there, so the test passed on the base, and on SQLite it failed by a hair (15.007 s) after 37 s of setup. The earlier note that Postgres timed out at 16,000 held only without `-race`, which CI never uses.

- The test now stores its messages with one `INSERT ... SELECT` over a recursive sequence (`RawExec`, the same text on both backends) and bumps the machine's desired revision itself, so setup is a fraction of a second on Postgres and about a second on SQLite under `-race`. The `-race` and non-`-race` sizes (and their build-tag helper files) are gone: one size, 4,000 messages spread over 47 minutes.
- Renamed to `TestQ1DesiredStateOfAMachineWithManyHeldMessagesAnswersInTime`: it asserts that desired state is answered, not that it times out.
- It stays in the required CI suite (no `-short`, not the soak).

Desired-state read of 4,000 messages (this machine; "timeout" is the 15 s request timeout, so the old query's real cost is higher):

| | Old query (main) | Branch |
|---|---|---|
| SQLite, `-race` | timeout (test 20.6 s) | 609 ms (test 5.9 s) |
| Postgres 16, `-race` | timeout (test 20.1 s) | 663 ms (test 6.8 s) |
| SQLite, no `-race` | 1.77 s | 43 ms |
| Postgres 16, no `-race` | 893 ms | 35 ms |

Under `-race` the old query already times out at 2,000 messages on both backends (1,500: Postgres times out, SQLite 11.5 s), so 4,000 is at least twice the smallest failing size on each. Without `-race` the old query passes at 4,000, which is why only the `-race` rows count for CI.

Stress gate for the load test (20 runs in a row, `-race`, two CPUs beside two busy loops): 75 s on SQLite and 89 s on Postgres 16, so about 4 s a run (the original CreateMessage setup took 1,946 s for 20 runs). `go test -race` of `internal/store` and `internal/console/...` passes on both backends.
