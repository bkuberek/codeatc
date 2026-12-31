# X119 Pause and hands-off stop a coordinator launch in flight

Branch `fix/x119-switch-vs-inflight-launch`. Specs: coordinators.md ("Limits", "Kill switches").

## Scope

A coordinator's `atc_launch` and `atc_relaunch` checked the project's autonomy level, `paused` and hands-off once, before preparing the launch, and the transaction that stores the pending session or next generation checked only the limits. A pause or hands-off whose request returned between those two points let the launch through: the session was stored as pending in a paused project and sent to its machine. The queue already checked the switches in its transaction.

`launchLimits`, the check the launch transaction runs under the events lock for every coordinator-scoped launch (immediate launch, role launch, relaunch, and an owner's approval of a coordinator's request), now runs the autonomy and switch check first, against the project the transaction reads and hands-off read through the transaction's queries. Pause and hands-off take the same events lock, so either the switch commits first and the launch is refused (`409 paused`, or `403 forbidden` at `manual`), or the launch commits first and the switch ends it as a pending launch, as before. The first check stays, so a refusal still comes before any preparation work. Owner launches are unchanged: they are not coordinator-scoped.

## Decisions

- The check moves into the existing transaction rather than adding a lock, as the queue's `queueGate` does. `gate` and `switchedOff` now take the queries to read through (`gateWith`, `switchedOffWith`); their callers outside the transaction are unchanged.
- An owner's approval of a coordinator's launch or relaunch gets the same in-transaction check. coordinators.md already says approving "checks the switches and the limits again, as they are then", and pause and `manual` already refuse an approval before it is prepared, so this only closes the same window there.

## Tests

- `TestSwitchStopsCoordinatorLaunchInFlight` (`internal/console/coordinators`), the Q1 hunt's proof: a query hook parks an autonomous coordinator's launch or relaunch after its first check; the owner pauses the project or turns hands-off on; the launch then continues. Before the fix all three cases (launch/pause, launch/hands-off, relaunch/pause) stored a pending session that was in the machine's desired launches, on SQLite and on Postgres. After it, each is refused `409 paused`.
- `go test -race` of `internal/console/coordinators`, `internal/console/terminal`, `internal/console/schedules` and `internal/console/messaging` passed on SQLite and on Postgres.
- `scripts/stress.sh -run '^TestSwitchStopsCoordinatorLaunchInFlight$'`: 20 runs under `-race` and CPU load passed on SQLite and on Postgres.

## Not done

A supervised coordinator's approval request still checks the switches only before its transaction, so a pause or hands-off can race it and leave a pending approval. That approval starts nothing: approving it now checks the switches in the decision's transaction. Left to its own task.
