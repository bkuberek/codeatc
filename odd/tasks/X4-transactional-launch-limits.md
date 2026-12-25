# X4 Transactional launch limits

Branch `feat/limits-head`. Specs: coordinators.md ("Limits"), terminal.md ("Owner override"), roles.md ("Limits").

## Scope

Move the final launch safety and policy checks under the store's serialized write lock. Live launches, relaunches, and approval decisions use transaction queries for machine, project, and role limits. Schedules retain their existing transaction gates. The queue runner now reads machine counts on its transaction too.

## Decisions

Launch preparation carries an internal check into session creation or relaunch. The check reads current machine, project, and role settings and counts before writing a pending generation. This keeps terminal safety policy and coordinator policy in their modules while sharing the store's existing transaction boundary. An idempotent launch retry returns its session before checking capacity. Owner exemptions and explicit overrides remain; override metadata is recalculated in the transaction. Supervised requests still check limits before asking for approval and check again when approved.

## Tests

- Targeted Go tests for store, terminal, coordinators, and schedules pass on SQLite and Postgres; Postgres uses a disposable server with its data in tmpfs.
- Race tests prepare competing launches before either writes, then check project, machine, hourly, role, owner-role, and browser caps. Exactly one request takes the last slot, and an accepted retry succeeds at capacity.
- Concurrent live and queued launches, and live launches against relaunches and schedule transactions, keep one live worker. An approval refused at capacity stays pending.
- `golangci-lint run` passes.

## Not done

No migration is needed. Full repository checks run after the remaining tasks on this branch.
