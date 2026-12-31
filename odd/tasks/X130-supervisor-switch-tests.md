# X130 Supervisor and role switch checks: tests and X119 test follow-ups

Branch `fix/x130-supervisor-switch-tests`, stacked on `fix/x118-supervisor-stale-reads` and `fix/x119-switch-vs-inflight-launch`. Specs: coordinators.md ("Limits", "Kill switches"). Product behaviour follows the existing coordinator spec; deployment.md ("Reliable tests") now states the hook cleanup and bounded-wait requirements.

## Scope

The X119 review found that the supervisor's coordinator restart and a role failover read pause and hands-off before the transaction that stores the launch. X118 closed that window in the code (the restart, the standing-role restart and the failover recheck the project inside their transactions, and its tests cover them). What was left were the review's test nits on X119's in-flight test. This task changes tests only.

## Decisions

- The in-flight test (`TestSwitchStopsCoordinatorLaunchInFlight`) fails at once, with a message, when the request finishes without reaching the hooked query or the test is cancelled, instead of blocking until `go test`'s timeout when a refactor drops the query.
- Review follow-up: both hooks have idempotent cleanup registered after rig creation, so failed assertions disarm and release parked queries before server/store shutdown. Entry notification closes a channel without blocking. Hook release, handshake, completion and HTTP requests have local five-second deadlines; approval transport/body errors return through the buffered result channel to the test goroutine.
- It now requires the refusal (`409 paused`) and no live session besides the coordinator, instead of also accepting a stored launch that was not live.
- It also covers the role launch path (`atc_launch` with a role) for pause and hands-off.
- A new `TestSwitchStopsApprovalInFlight` parks the owner's approval of a supervised coordinator's launch (a worker and a role) between its reads and the decision, flips pause or hands-off, and requires a refusal and no stored session. Pause and hands-off cancel pending approvals in their own transaction, and so does lowering the level to `manual`, so the approval's own state already protects this path; the test pins that, and the in-transaction check of the launch gate is the second line.

## Tests

- Before X119's fix (`lab.go` and `limits.go` from `origin/main`): all five cases of `TestSwitchStopsCoordinatorLaunchInFlight`, including the two new role cases, fail. `TestSwitchStopsApprovalInFlight` passes there too: the canceled approval alone refuses it, so it is a regression pin, not a test of a new fix.
- With the hooked query renamed, both tests fail at once with "without reaching the hooked query", where before they blocked.
- Review failure injections in a disposable source copy: unknown pause route reports `switch = 404` and exits without blocked server cleanup; a pre-hook stall reports `timed out waiting for the hooked checkout query`; approval response and HTTP transport errors after release report `approval request failed after query release`. All fail locally before the 30-second package guard.
- `go test -race ./internal/console/coordinators/` on SQLite and Postgres, `scripts/stress.sh` of both tests, lint and `make hygiene`: see the report.

## Not done

Nothing in the supervisor or role-failover code changed here; X118 owns it.
