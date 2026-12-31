# CI14 Tests for spec'd refusals that nothing checks

Branch `ci/ci14-spec-refusal-tests`. Specs: console-api.md ("Clone here"), work.md ("`atc_progress`", "Owner routes"), coordinators.md ("Launch queue"), messaging.md ("Inbox").

## Scope

Tests only. Five refusals the specs describe had code and no test, so a regression would have passed CI:

- Clone here: `409 clone_in_progress` for the same repository and for a machine's third concurrent clone, and `400 invalid` for a machine that has not reported its home (`TestCloneHereConcurrencyRefusals`). No atcd serves the relay, so each clone stays open.
- Work item detail: `409 not_open` with no viewer and with a viewer whose relay atcd has not opened yet, and `409 machine_unreachable` when atcd holds the relay open and never answers (`TestWorkItemDetailRefusals`).
- `atc_progress`: another machine's lane and an unknown lane (`403`), an ended lane (`409 lane_ended`), an item outside the tracker's ID shape (`400`), the hourly limit (`429`, the 61st call), and the note's redaction (`TestProgressRefusals`, through `client.Progress`).
- Launch queue full: the 21st queued launch of a project is `400 limit_reached` from the owner's route and from a coordinator's (`TestLaunchQueueFullIsLimitReachedOverHTTP`).
- Inbox answer cap: a row with 51 messages in the refusal table of `TestAnAnswerToSeveralMessagesIsRefusedWhole`.

The clone test rig takes an open wait (`newRigWait`), and the machine helper has `beatWithoutHome`. No code or spec changed: every test agreed with the spec on its first run.

## Decisions

- The owner's queue test fills the machine's worker cap first, because the owner's launch bypasses the project's `max_workers`, so only the machine cap makes it queue.
- The item timeout test keeps the rig's 2-second open wait instead of a shorter one: the same wait bounds how long atcd has to dial the relay, so a shorter one would race the dial against the relay's expiry on a loaded machine.

## Tests

- Mutation, once per refusal: removing each refusal's code path (the same-repository check, the per-machine limit, the home check, `not_open` in the route and in the hub, the item timeout, the other-machine check, the ended-lane check, the limiter, the item shape, the redaction, the 400 override of the queue refusal, the inbox cap) fails the new test. A first mutation of the inbox cap survived because the test name pattern missed the test; rerun by the right name it fails.
- `go test -race` on the five packages touched or asserting on them (`console/checkouts`, `console/coordinators`, `console/messaging`, `console/work`, `protocol`) on SQLite, and the four console packages on Postgres.
- `make stress`: 20 runs in a row of each new or changed test under load with `-race` on two CPUs, all passed.

## Not done

Nothing. The queue-full refusal reaches the owner's route and a coordinator's; the store's `ErrQueueFull` tests already covered the store.
