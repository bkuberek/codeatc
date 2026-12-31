# X124 Role queue and queued approvals

Branch `fix/x124-role-queue-approvals`. Specs: coordinators.md ("Launch queue", "Autonomy"), roles.md ("atc_launch {role}").

## Scope

Three defects of the launch queue found by the Q1 messaging and coordinators hunt (items 10, 15 and 16):

1. The owner's queued start of an on-demand role at its `max_sessions` answered `429 limit_reached` instead of `202` queued.
2. Approving an expired queued approval answered `409 approval_closed` but left the approval pending.
3. A role launch that waited in the queue, or went through a supervised approval of a queued launch, started without its `for_lane`.

## Causes and decisions

1. `queueBlocks` returned only the machine's blocks for an owner request, so it never reported the role's `max_sessions`, and `CreateLaunch` then refused inside the transaction. The runner treated the same refusal as an internal error: the entry stayed queued with no reasons and set no hold. `queueBlocks` now counts the role's live sessions for the owner too, inside the same transaction, and reports a `limit_reached` block. The owner remains bound by no other project limit. The block sets no project hold: see the review fix below.
2. `submitQueue` ran `DecideApproval` inside its own transaction and returned its `ErrApprovalExpired`, which rolled back the expiry `DecideApproval` had written. The callback now keeps that error and returns nil, so the expiry commits, and `submitQueue` returns the error after the transaction. The approve handler's existing `settleNotices` call then answers the inbox message and tells the coordinator at once. The kept error is reset at the start of each attempt of the transaction.
3. `terminal.LaunchRequest.ServedLaneID` is `json:"-"` so that no request body can set it, and the queue entry and the approval store the launch as JSON, so the served lane was dropped. `queueRequest` now carries it in its own `served_lane_id` field, set where the request is built, and `prepareQueued` sets it back on the launch. Entries stored before this change have no such field and start without `for_lane`, as before.

## Tests

The hunt's proof tests, `launch_queue_ownerrole_test.go` and `launch_queue_queuedrole_test.go`, failed on `origin/main` with the reported errors and pass now. The owner test also runs the queue: the entry stays queued with its reasons while the role is full, and starts once the role's session ends.

- `go test -race ./internal/console/coordinators/` passed on SQLite and on Postgres 16 in a tmpfs container.
- The stress gate (`scripts/stress.sh -c 0`, 20 runs of each new test with `-race` beside a busy loop) passed: 60 runs.
- `golangci-lint run` reported no issues; `make hygiene` passed after the commit.

## Review fix

A review asked for one change that blocks and two that do not.

- **An owner entry set a project hold.** Item 1's `limit_reached` block made `holdForQueueBlocks` report a project hold, and the runner applied it from the owner's entry, so every younger coordinator entry of the project waited until a session of the role ended or the owner's entry expired. The owner is bound by no project limit and a coordinator's worker is not limited by the owner's role. The runner now sets a project hold only from a coordinator-session entry; coordinators.md ("Launch queue") says so. `TestOwnerRoleFullEntryDoesNotHoldCoordinatorEntries` queues an owner's second `auditor` start, then a coordinator's worker on `max_workers`, ends the first worker, and expects the worker to start; it fails without the change.
- **The supervised approval path had no `for_lane` test.** `TestSupervisedApprovedRoleLaunchKeepsForLane` approves a supervised queued role launch and checks the started session's `for_lane`, with the role free and with it full at the approve. It fails when `prepareQueued` stops restoring the served lane.
- **Test names.** The tests and files lost the hunt's `TestQ1` and `q1launch_` prefixes.
