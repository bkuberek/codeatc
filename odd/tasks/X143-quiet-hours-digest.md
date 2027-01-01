# X143 Quiet-hour digests

Branch `fix/x143-quiet-hours-digest`. Spec: [notifications.md](../../docs/specs/notifications.md), "Batching and quiet hours."

## Scope

Combine quiet-held arrivals of the same destination, project, and kind into one digest, including arrivals claimed in separate dispatch passes before a worker restart. Previously each claim's durable batch ID kept its jobs separate, producing a minute-paced backlog at quiet-hour end.

## Decisions

Ignore existing claim batch IDs when grouping jobs that have neither an attempt nor a prepared payload. The delivery claim assigns their common batch ID before sending. This also handles held jobs created before the fix without a migration. Prepared payloads and attempted batches retain their delivery identity and cannot absorb new arrivals. Existing attention checks and destination pacing still apply.

## Tests

`TestQuietEndCombinesHeldArrivals` fails against the unchanged base worker in all four cases: separate arrivals, a read source, a prepared payload, and an attempted batch. The fixed worker passes the whole notification package with `-race` on SQLite and Postgres. The regression reconstructs the worker, advances an injected clock to the exact quiet-hour end, checks read suppression and frozen delivery identity, and verifies that no pending jobs remain.

The regression passes 20 consecutive runs under CPU load with `-race` on each backend. `mise x golangci-lint@2.15.0 -- make lint` and post-commit `make hygiene` pass. No browser or UI changes are involved.
