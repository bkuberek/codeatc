# G29 Spread launches across machines

Branch `feat/spread-launches`. Specs: coordinators.md ("Tools", "Work cycle", "Automatic placement", "Launch queue", "Rules in the coordinator brief"), data-model.md ("Settings", the cost table), console-api.md ("Settings", Sessions radar "Runways").

## Scope

Coordinators named every worker's machine themselves and nothing steered them, so most workers ran on one machine while the others ran a session each. This task:

- places a worker launch that names no machine, or `auto` (`atc launch --machine auto`, MCP `machine: "auto"`), on the project's allowed machine with the fewest workers against its cap, then the most free memory, then away from the console's own machine, then by name; machines that would refuse the launch are skipped;
- says in the launch answer (`placement`, printed by `atc launch`) which machine it chose, the runners-up, and the machines skipped with their reason;
- adds the `auto_placement` runtime setting, on by default, with a checkbox in Settings → Console; off, a launch without a machine is refused as before. An explicit machine always wins;
- gives each machine in `atc_hosts` (and `GET /v1/hosts`) `cap_counted`, `fair_share` and `over_fair_share`; `atc hosts` adds a line for a machine over its share, and the Sessions radar draws such a machine's runway in Beacon and names it "over fair share";
- tells the coordinator brief's work cycle to launch with machine `auto` unless the task needs a particular machine, while the setting is on.

The owner's launch form, schedules and relaunches name their machine and are unchanged. Role launches keep their own machine rule; `auto` with a role means no machine.

## Decisions

- **No migration.** The setting is a row of `console_settings`, which takes new keys without a schema change, so the 0055 slot the plan held for this task is unused.
- **The console's own machine** is the machine `default_coordinator_machine` resolves to: the console records no other notion of the machine it runs on, and that is where coordinators start (in a local install, the only machine).
- **Load is a ratio, compared exactly** (`a.workers × b.cap` against `b.workers × a.cap`), so a machine with a larger cap takes proportionally more workers and no float rounding decides a tie.
- **Candidates pass the launch's own validation** on each machine (the terminal's `Prepare`, as the role chooser does), so a machine without the repository's checkout or with an option it refuses is skipped rather than chosen and then refused.
- **The owner's placed launch** only considers machines marked for workers, although an owner's launch that names an unmarked machine still goes there: an unmarked machine (a laptop) should not receive work nobody asked it to take.
- **Queued launches are placed once**, when accepted, and wait on that machine. When no machine qualifies, the request is refused, as a role's automatic choice is; queueing on a named machine still waits.
- **Fair share** is the pool's cap-counted sessions in proportion to each machine's cap, the pool being the reachable machines marked for workers. A machine is flagged only at least one session over its share, so rounding never flags one. Go (`fairShares`) and the radar (`LabRadar.fairShares`) compute it the same way.
- **The brief stays inside one message.** The adopted brief splits into parts above 8 KiB, and the test brief sat just under that; the new step 3 replaces the old one instead of adding a rule, keeping it in one part.

## Tests

- `go test -race` of `cmd/atc`, `internal/protocol`, `internal/store`, `internal/console`, `internal/console/coordinators`, `internal/daemon` and `internal/integration` on SQLite, and of `internal/store`, `internal/console` and `internal/console/coordinators` on Postgres 16 in tmpfs: pass.
- New: `TestAutomaticPlacement` (spreading in turn over caps 6, 3 and 2, `auto`, mixed caps, free memory breaking a tie, memory pressure, a full machine, a provider signed in on some machines only, allowed and unmarked machines, the subscription ceiling, an explicit machine, no machine left, the setting off), `TestAutomaticPlacementOfTheOwnerQueueAndApprovals`, `TestHostsShowFairShares`, `TestBriefLaunchesWithMachineAuto`, `TestPlacementAndFairShareText`, and the radar's fair-share test in `web/app/radar.test.js`.
- `node --test web/app/*.test.js`: pass.
- Browser tests of the radar (`-run 'TestRadar|TestTheSessionsRadar|TestTheRadar|TestARadar|TestNestedSessionsListAndRadar'`) and of the Settings page (`TestTheUnreadCountShowsOnTheTabAndIcon`, `TestWorktreeRootsInBrowser`, `TestTheVersionShowsInTheApp`, `TestUsageDisplayZone…`, `TestConsoleIconActions`, `TestTheMachinesListInABrowser`): pass. No browser test was added or changed.
- `golangci-lint run`: 0 issues. `make hygiene`: pass.

## Not done

- Placing a queued launch again when its machine stays blocked while another frees up: an entry keeps the machine it was placed on.
- The owner's launch form in the browser still asks for a machine; it could offer "Automatic" later.

## Review fixes

A Claude review asked for one MUST and four SHOULD changes. All five are fixed in one new commit; the earlier commit is unchanged.

- **A refusal of the launch itself is no longer a 429.** With two or more allowed machines, a refusal that does not depend on the machine (an unknown folder, a directory without `mode: directory`) was collected for each machine and answered `429 limit_reached`, which tells a coordinator to wait for capacity that never helps. When no machine is skipped for a limit, placement now answers the first machine's refusal as it is (`404` for an unknown folder), as a launch on a named machine would. New case in `TestAutomaticPlacement`: an unknown folder with two allowed machines.
- **A lost race is placed again once.** Placement counts outside the launch's transaction, so two coordinator launches at once can both choose the same machine and the second be refused its last place while another machine has room. A coordinator's placed launch refused `limit_reached` at create time (or by the supervised limit check) is now placed once more without that machine (`placeAndLaunch`); when no other machine can take it, the first refusal stands. The owner's `atc launch` is not held to the limits when it is made, so it is placed once. `TestAutomaticPlacementRetriesARaceLost` fills the first machine between placement and create, through a test-only hook (`WithPlaced`).
- **`auto` and `any` are reserved machine names.** A machine named `auto` could no longer be reached by name. No new machine takes either word: `POST /v1/join-tokens`, the store's join grant, `atcd join --name`, `atcd setup --name` and `atc-tower setup --machine` refuse it with a message that says why. A machine that already has one keeps it (no row is rewritten) and is reached by its ID. The machine table has no rename, so no rename path needed the check.
- **The setting off is documented as it is.** With `auto_placement` off, the refusal now comes after the project's own checks (a paused or hands-off project answers that first), and `--machine auto` gets `400 invalid` where it got `404`. Both are kept and the spec says so.
- **The adoption test no longer depends on the brief's size.** `TestAdoptAnObservedSessionAsCoordinator` sends a short fixed brief, so brief growth cannot split it, and `TestSplitBrief` tests the splitting itself: each part with its heading fits a message body, parts start at a section where one fits, and together they carry the whole brief.

### Found while fixing

- A brief at the most an adoption takes (`maxAdoptBriefBytes`, eight parts' worth) can split into nine parts, because a cut at a section leaves part of a message unused. Nothing limits the number of parts, so nothing breaks, but "at most eight messages" in the comment is not a guarantee. Left as it is; `TestSplitBrief` does not check the count for that case.

### Tests

- `go test -race` of `internal/console/coordinators`, `internal/protocol`, `internal/store`, `internal/daemon`, `internal/console`, `cmd/atcd`, `cmd/atc-tower`, `cmd/atc` and `internal/integration` on SQLite, and of `internal/console/coordinators`, `internal/store` and `internal/console` on Postgres 16 in tmpfs: pass.
- The unknown-folder case fails without the fix (`429 limit_reached`), and the race test fails without the second placement.
- Stress gate (`scripts/stress.sh`, 20 runs with `-race` under CPU load) of `TestAutomaticPlacement`, `TestAutomaticPlacementRetriesARaceLost`, `TestSplitBrief` and `TestAdoptAnObservedSessionAsCoordinator`: 80 runs pass.
- `golangci-lint run`: 0 issues. `make hygiene`: pass. No web change.
