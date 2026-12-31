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

- `internal/console/messaging/q1msg_desired_load_test.go` (from the Q1 hunt, with its `q1msg_race_on_test.go` and `q1msg_race_off_test.go` build-tag helpers): a machine's desired state with many messages queued to a looping worker in a project past its limit, after the owner asks for a stop. The hunt sized it at 4,000 on a slower machine; it is now 16,000 without the race detector and 2,500 with it, which fail on the base: SQLite took 15 s and timed out at 16,000 (1.4 s at 4,000 and 4.2 s at 8,000), Postgres timed out at 16,000, and SQLite under `-race` timed out at 2,500. With the fix: 32 ms (SQLite), 46 ms (Postgres), 383 ms (SQLite, `-race`).
- `internal/store/messages_routing_test.go`, `TestDesiredMessagesHoldStartsAfterTheProjectsLimitthMessage`: the project's 300th message of the hour is offered and the 301st is held, an `at_worker` message past the limit is offered, and another project on the same machine is not held. It passes against the old query too (same behaviour) and fails with the cutoff moved one message earlier.
- `go test -race` of `internal/store`, `internal/console` and its `coordinators`, `files`, `logins`, `messaging`, `requests`, `schedules`, `terminal` and `work` packages on SQLite and on Postgres 16, and of `internal/protocol/...`; `make stress` on the new and changed tests; lint; hygiene.

## Not done

Nothing.
