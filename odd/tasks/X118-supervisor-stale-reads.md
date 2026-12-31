# X118 The supervisor restarts from a stale project row, and overlapping starts launch two coordinators

Branch `fix/x118-supervisor-stale-reads`. Specs: coordinators.md ("How the console applies this": Start, Restart), roles.md ("Standing and on demand").

## Scope

Two bugs, both decisions taken on rows read before the transaction that acted on them.

**The supervisor restarted a standing session from a stale read.** Each pass reads the projects, the standing roles and the hands-off switch once, then looks after each project in turn. Nothing read them again when the restart was stored: the relaunch's transaction checked only that the lane was managed and ended, and the machine's limits. If the owner changed something between the read and the restart, the console restarted the session anyway:

- after the owner adopted another session as coordinator, the old lane came back with role `coordinator`, so the project had two live coordinators, both able to launch, stop and command workers;
- after the owner released the coordinator, the released lane came back with role `worker` and the coordinator's prompt, though the console starts no coordinator a project lacks;
- after the owner paused the project or turned hands-off on, the coordinator was restarted anyway;
- a standing role had the same defect through the same loop (`superviseStanding`): a role session the owner released was relaunched.

**Two overlapping coordinator starts launched two coordinators.** `POST /v1/projects/{project}/coordinator` read the project outside any transaction, checked that its coordinator did not run, then stored the launch and `coordinator_lane_id` without reading the project again. A second start that committed in between (a double click, or a schedule's `coordinator` action at the same moment) was overwritten in `coordinator_lane_id` but kept running with role `coordinator`, and requests waiting on it were escalated.

The fix moves each check into the transaction that stores the launch or the relaunch:

- `terminal.RelaunchRequest` takes an optional `Guard`, run first in the relaunch's own `Check`, inside the transaction that stores the next generation.
- The supervisor's restart of a coordinator, and of a standing role (relaunched on its machine, or launched on another by a `choose` failover), passes a guard (`stillRestarts`). It reads the role (`LockRole`), the project (`LockProject`) and hands-off again. It skips the restart quietly, with `errSuperseded` mapped to no error, when the project is removed, paused or at `manual`, when hands-off is on, or when the coordinator or role no longer names that lane as one the console launched. A role that was deleted or made on demand is skipped too. The next pass decides again.
- The owner's and a schedule's start check the same way (`stillCoordinator`): in `launchCoordinator`'s save, and as the guard of a restart of the ended lane. The start is refused (`400 invalid`) when the project then names a live coordinator ("the coordinator of … is running"), or another coordinator than the one the start read ("… changed while it was being started: try again").
- The store gets `LockProject` and `LockRole`, exported forms of its existing `FOR UPDATE` reads.

Behavior outside the races is unchanged: the tests of the package pass as they were.

## Decisions

- **Check in the transaction that already writes, rather than wrap the whole start in one.** A first version ran the whole start in one `InTx`. Postgres timed out with six concurrent starts: every write transaction takes the events lock first (data-model.md), and the start's reads through the store went to other pool connections while the transaction held its connection and the lock, so the pool ran dry. The checks now run inside the short transactions that already store the launch or relaunch, as the hunt's fix suggested. No transaction does more work, and no new lock is added: the rows are read `FOR UPDATE` within the existing events-lock ordering.
- **A superseded supervisor restart says nothing.** The owner caused the change, and the next pass acts on what is there now: an adopted coordinator is left to its rules, and a released or paused one is not restarted. So no notice, no warning and no log line.
- **A start that finds a different, ended coordinator is refused, not overwritten.** The overlap is narrow and a retry reads the project afresh. Refusing never leaves two coordinators, and needs no new rule for an ended lane the start did not read.

## Tests

The hunt's proof tests are in `internal/console/coordinators/supervisor_stale_test.go` (owner replaced, released, paused meanwhile) and `start_overlap_test.go` (overlapping starts). Their helpers are renamed so other hunt fixes can copy theirs beside them. `export_test.go` gains `SuperviseRead`, which runs one project's supervisor step with the rows as a pass read them. New tests:

- hands-off turned on meanwhile;
- a standing role released meanwhile;
- an unchanged ended coordinator is still restarted (a control);
- six concurrent starts from the same stale read launch exactly one coordinator, and the others are refused as running.

On origin/main all four proof tests fail on SQLite and on Postgres, and so do the three new race tests. With the fix all pass on both.

- `go test -race` of `internal/console/coordinators`, `internal/console/terminal`, `internal/console/schedules` and `internal/store`, on SQLite and on Postgres 16 in tmpfs; `internal/console/work`, `internal/console/checkouts`, `internal/console/files` and `internal/integration` on SQLite: all pass.
- `scripts/stress.sh` on the eight new tests: 20 runs each under `-race` on two CPUs beside two busy loops, 160 of 160 on SQLite and 160 of 160 on Postgres.
- `golangci-lint` 2.15.0: no issues.

## Not done

- **The role a replaced launched coordinator keeps.** The hunt also suggests that adoption give the earlier role back to a *launched* coordinator it replaces, not only to an adopted one. With this fix such a lane is never restarted by the console, so it stays ended with role `coordinator`. It comes back as a coordinator only if the owner relaunches that lane by hand (`POST /v1/sessions/{lane}/relaunch`). That is a product decision left to its own task.
- **Launches already in flight.** The hands-off switch is read again in the restart's transaction but not locked: a `console_settings` row that does not exist yet cannot be held. That leaves no gap, because the events lock orders the switch's write transaction and the restart's. Pause and hands-off for a launch already stored before the switch are the hunt's item 3, a separate task.

## Review fix

A review found that a start was refused forever when the project named a lane whose session was gone. Retention deletes ended sessions after 400 days and `projects.coordinator_lane_id` has no foreign key, so `currentCoordinator` found no session, the start passed an empty `expected` lane, and `stillCoordinator` compared it with the lane the row still named: every owner or schedule start got "changed while it was being started: try again". On `origin/main` the same start launches.

The start now compares with what it read on the project row (`expected := deref(p.CoordinatorLaneID)`), and resets it to empty when the adopted-ended branch clears the coordinator, because the transaction path does not reload the project. `laneOf` had no other use and is removed. The Start text in coordinators.md still reads correctly.

New test `TestStartLaunchesWhenTheProjectNamesADeletedLane` sets `coordinator_lane_id` to a lane with no session, then starts: it fails on the branch before the fix and launches after.
