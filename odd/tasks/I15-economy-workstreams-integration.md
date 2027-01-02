# I15 Economy and workstreams integration

Branch `feat/i15c-workstreams`, the last of three stacked branches (`feat/i15a-economy` on main, `feat/i15b-economy` on it, then this one) that carry this integration. It began as `feat/i15-economy-workstreams`, from main at `e5838427`; [I15a](./I15a-economy.md) says why it was split. Specs: [proposal 0011](../../docs/proposals/0011-economy.md), [proposal 0012](../../docs/proposals/0012-workstreams.md), data-model.md, coordinators.md, messaging.md, roles.md, console-api.md, metrics.md.

## Scope

This task merges the economy slices (E2, E1, E4, E3a, E3b, E5 and E6), the workstreams slices (W2, W3a, W3b and W4a) and the fix X86 onto main. They go one at a time, each in a merge commit, in this order: E2, W2, E1, E4, E3a, E3b, E5, E6, W3a, W3b, W4a, X86. Each merge built and passed `go test -race` on its touched packages on SQLite and Postgres 16, and passed `node --test web/app`, before the next one began. Conflicts keep both sides. This task adds no feature of its own. It fixes only what the merges broke.

## Migration numbering

Main ends at 0055 (`0055_workstreams`), and its next number, 0056, belongs to another change. The new migrations take the numbers from 0057, in the same order in both dialect directories. No migration already on main changed.

| Number | Migration | Slice | Stacked branch | Number on its slice branch |
| --- | --- | --- | --- | --- |
| 0057 | `0057_quiet_coordinator` | E2 | `feat/i15a-economy` | 0056 |
| 0058 | `0058_tier_reason` | E1 | `feat/i15a-economy` | 0058 |
| 0059 | `0059_escalated_from` | E3a | `feat/i15b-economy` | 0060 |
| 0060 | `0060_session_lead` | W4a | `feat/i15c-workstreams` | 0054 |
| 0061 | `0061_subscription_plan_observed` | X86 | `feat/i15c-workstreams` | 0060 |

W2, E4, E3b, E5, E6, W3a and W3b add no migration. The task expected one for W2, but W2 has none. data-model.md names each new number, and so do the tests that name a number. `workstreams_test.go` gains `columnsAfterStreams`, the columns of 0057 to 0059, which the old-schema workstreams migration test adds and drops beside `streamColumns`. `checkouts_test.go`'s `laterProjectColumns` names the new numbers.

## Resolutions

- **E2 and main (messages).** `DesiredMessages` keeps three things: main's cut CTE, E2's digest filter (`digest_class IS NULL`), and the hold of a project switch.
- **Store columns.** The session column list, its scan, `UpdateSession`, the discover insert and `CreateLaunch` carry every slice's columns: W2's `stream_id`, E1's `tier`/`tier_reason`, E3a's `escalated_from_lane_id` and W4a's `lead`. The placeholders were renumbered.
- **Project settings.** The project row and its view keep main's stream settings and E2's `economy` with its defaults.
- **E4's budget guard and main's automatic placement.** `checkCeiling` takes the guard launch. A held machine is skipped during placement, because a guard hold unwraps to `limit_reached`. `launch_queue.go` places the launch first, then checks the fixed options for a non-owner. `queueBlocks` keeps main's early return for the owner, who is bound only by the role's `max_sessions` and not by the guard.
- **Limits signature.** The limit checks now have the signature `checkLimitsWith(ctx, q, p, role, lead, machine, provider, stream, launch)`: W4a's lead, W3a's stream and E4's guard launch. `launchLimits` gets the slug, provider, issue, stream and lead. The terminal's `SetLaunchLimits` type follows.
- **E1 and E3b role launches.** `roleRequest` runs its steps in this order:
  1. main's headroom provider;
  2. E3b's review sizing;
  3. the binding checks;
  4. the request with its stream;
  5. E1's tier resolution.
- **Briefs.** The template keeps everything from every slice, and the goldens were regenerated. Every changed golden line comes from E2's no-poll rule or E1's wording.
  - E1's roles line and main's Streams section are both kept.
  - Step 3 of the work cycle keeps main's automatic placement after W3b's stream scope line.
  - The Limits list keeps E4's budget guard beside W3b's stream cap.
  - W4a's Leads part and its rule follow W3b's standing stream coordinators.
- **E5.** `TestCompactionCandidates` queues the coordinator's pending command with the role the coordinator has now. Main's `QueueCommand` checks that role.
- **E6 (a criss-cross merge).** E6 had re-merged E1 to E5 on its own.
  - Files that E6's own commits never touched keep this branch's resolutions.
  - `projects.js` and `console-api.md` are E6's file with main's own diff since the economy base merged in, then W2's.
  - The console settings keep `auto_placement` beside E6's defaults for new projects.
  - The Settings page keeps main's unsaved-form drafts beside E6's hold of the Defaults for new projects panel.
- **W3a messaging.** `resolveCoordinator` keeps W3a's stream routing. It also keeps main's rule that the named coordinator's send to its own `coordinator:<project>` is to itself, even when other coordinators are live. The ask route reads the asker's stream through the ask's transaction, as main's route reads everything else.
- **W3b supervisor (a fix).** Main's restart guard `stillRestarts` read again only the project's coordinator and the roles. The supervisor's restart of an ended stream coordinator therefore always came back superseded, and was skipped without a word: `TestAStreamCoordinatorStartsRestartsAndIsReleased` failed on the merge. The fix:
  - `restartEndedCoordinator` takes the spec it restarts.
  - The guard locks the stream with the new `store.LockStream`, and checks that its lead is still `standing` and that `standing_leads_allowed` is still on.
  - W3b's transactions take main's `InTx` context, so a read inside one goes through the transaction.
  - The notice to a released stream coordinator is a confirmation for E2's digest, as an adoption's release is.
- **W3b and W4a leads.** A stream takes the lead `none`, `standing` (W3b) or `on_demand` (W4a). This holds in the store's check, the Settings dialog's options and its badges.
  - The tests from either slice that refused the other's lead "before W3" or "before W4" now refuse an unknown lead.
  - The coordinators.md sentence that said `on_demand` waits for W4 now points to Leads.
  - Main had split the coordinator's launch into placement and `coordinatorLaunchOn`. That function takes W4a's lead.
- **W4a schema type (a fix).** `TestTheSchemasOfBothBackendsMatch` runs only on Postgres, and it failed on `sessions.lead`. The test's type classes lacked `smallint`, which SQLite's runner already maps as an integer.
- **X86.** `applyUsage` resolves the subscription at the event's time (`ResolveSubscriptionAt`). It keeps main's rule that a key atcd tagged for another provider leaves the row unattributed.

## Decisions

The coordinator settled the two questions the merges left open.

- **Guard and automatic placement.** With E4's guard on and machine `auto`, placement skips the machines the guard holds. When it holds every machine, the launch is refused `429 limit_reached`, not queued, whatever its `queue` says. This is the rule for any placement that finds no machine. The behaviour is kept as built. coordinators.md now says it under "Budget guard" and in the candidates of "Automatic placement". `TestTheBudgetGuardRefusesAnAutoPlacementWhenItHoldsEveryMachine` covers it: an `auto` launch with and without `queue` is refused, and the same launch on the named machine is queued.
- **Self-send to a stream's own address.** Main's named-coordinator rule now covers a stream's address too. When the stream names the sender as its coordinator, the sender's message to `coordinator:<project>/<stream>` is to itself and `invalid`, however many of the stream's coordinators are live. A stream coordinator the stream does not name still reaches the project's coordinator, as W3a specifies. messaging.md says so. `TestAStreamsCoordinatorAnswersItsStreamsAddress` checks the named sender alone and beside a second stream coordinator, and that the second one reaches it.

## Review fixes

After `36d6fe1e`:

- Main merged in (a merge, not a rebase) with no conflict. Main still ends at `0055_workstreams`, so the numbers 0056 to 0060 stand unchanged.
- `make lint` (golangci-lint 2.15.0, with and without the browser tag) finds no issue.
- The two decisions above, with their spec text and tests.

After the second review (2 MUST, 1 SHOULD, 2 NIT), at `123ab4cd`:

- **A lead the budget guard holds is refused, not queued.** The guard queued any launch it held, a lead included, and the queue then started it as a plain worker with the lead's prompt. A lead is launched now or not at all, so a held lead is now refused `429 limit_reached` with the hold's facts, as a relaunch is. coordinators.md says so under "Paths that queue nothing". `TestTheBudgetGuardRefusesAHeldLead` failed before the fix.
- **A standing stream coordinator starts at the coordinator tier.** It took `coordinator_model` and `coordinator_effort` as they were, empty by default, and so ran the CLI's default model with no tier recorded. It now starts as the project's coordinator does: the `coordinator` tier's model and effort, with the effort dropped on an `atcd` that lacks `launch_effort`, and the tier recorded. A restart keeps its last generation's settings, as the project coordinator's restart does. coordinators.md says so under "Streams". `TestAStreamCoordinatorStartsAtTheCoordinatorTier` failed before the fix.
- The role form's tier help names the panel "Settings, Models and tiers" (and "..., Reviews"), not "Economy". The comments that named the old panel follow.
- A project Settings checkbox keeps its label on one line, with its help below it, indented under the label. On the phone, "Allow on-demand leads" had wrapped one word a line beside its help. `TestStreamSettingsShowLeads` now checks the layout on the desk and on the phone in light and dark.
- messaging.md now says what the resolver does when a stream's coordinator sends to its own stream's address. The message goes to the coordinator the stream names when that is another session. Failing that, it goes to the stream's only other live coordinator, and failing that, to the project's. With several others live and none named, the address is `ambiguous`. The code is unchanged.

## Tests

All runs used Go 1.26.12 under a temporary HOME, and Postgres 16 with its data directory in tmpfs.

- **After each merge:** `go build ./...`, `go vet` (with and without the browser tag), `go test -race` on the touched packages on SQLite and on Postgres, and `node --test web/app/*.test.js`. The last Node run passed 559 tests.
- **Final run on both backends:** `go test -race -count=1` on `internal/store/...`, `internal/console/...`, `internal/daemon/work/...` and `internal/integration`, all passing. On SQLite the run also covered `internal/protocol` and `cmd/...`.
- **Browser tests:** `go test -tags browser` with `-run` matching Work, Settings, Stream, Economy, Radar, Tier, Preset, BudgetGuard, Escalation, Role, Lead, ReviewSizing, Subscriptions and IdleWorker. 87 top-level tests passed. Two failed:
  - `TestTheWorkViewInABrowser` counted 12 panels in a project's Settings. Main (with Streams) and E2 (with Economy) each expect 12, so the merged form has 13. The test now expects 13 and passes.
  - `TestRadarOnAndroidViewports` fails when `ATC_BROWSER_SHOTS` is set, at `e5838427` too. It passes without shots. This failure predates the merges.
- **Stress gate:** `scripts/stress.sh` ran 20 times each, with `-race`, on one CPU beside a busy loop. Every test passed:
  - the stream coordinator lifecycle, stream routes and stream briefs;
  - the Leads brief;
  - `TestCompactionCandidates`, the stream checks and the workstreams migration;
  - the three concurrent launch-limit tests;
  - `TestTheWorkViewInABrowser`.
- **After the review fixes and main's merge:**
  - `go test -race -count=1` on `internal/store/...`, `internal/console/...`, `internal/daemon/work/...` and `internal/integration` passed on SQLite and on Postgres 16: 26 packages each.
  - `node --test web/app/*.test.js` passed 565 tests.
  - The browser tests matching Work, Settings, Stream, Economy, Lead, BudgetGuard, Tier, Preset, Escalation and ReviewSizing passed: 40 top-level tests.
  - `make lint` and `make hygiene` passed.
  - The stress gate passed 20 runs each for the two changed tests.
- **The two fixes' tests:** `TestAStreamCoordinatorStartsRestartsAndIsReleased` failed on the W3b merge before the `stillRestarts` fix and passes after it. `TestTheSchemasOfBothBackendsMatch` failed on Postgres after the W4a merge until `smallint` was added to the type classes.
- **After the second review's fixes:**
  - `go test -race -count=1` on `internal/console/...` and `internal/integration` passed on SQLite and on Postgres 16.
  - `node --test web/app/*.test.js` passed 565 tests.
  - The browser tests matching Stream, Setting, Economy, Lead, BudgetGuard and Tier passed: 26 top-level tests, on headless Chromium.
  - `make lint` found 0 issues.
  - The stress gate passed 20 runs each for the three new or changed tests.

## Split into stacked branches

The stress gate plans a pull request's changed tests in at most eight chunks per backend, and this integration as one branch needs fifteen. It is now three stacked branches, in the slices' order: E2 and E1; then E4, E3a, E3b, E5 and E6; then W2, W3a, W3b, W4a and X86. [I15a](./I15a-economy.md) has the chunks each selects. This branch's tree is the integration's with main merged in and the migrations renumbered; the two earlier branches are that tree with the later slices' merges reverted.

- **Main merged in again.** Three files conflicted, and each keeps both sides. console-api.md keeps W2's Streams sector mode beside main's rim labels. `radar.js` exports main's zoom placement and W2's `streamSectors`. `sessions.js` keeps W2's stream sectors and sub-line beside main's compaction mark, and main's legend groups keep their open state when the sector mode changes.
- **Renumbering.** The migrations moved up one, 0056 to 0060 becoming 0057 to 0061, with every reference in data-model.md, roles.md, the store's comments and the schema tests. Their SQL is unchanged.
- **X166 on main.** Main's 0056 (the worker cap ceiling) came in through the two earlier branches. Here its stream cap meets W3 and W4a's leads, and both are kept: a stream's `max_workers` checks the `project_worker_cap_max` setting while its `lead` takes `none`, `standing` or `on_demand`; a new stream checks the ceiling before the standing lead; the stream form has the ceiling's help beside the Lead select, and a stream card its cap badge beside the lead badges. W2 and X166 had each declared the same `rig.stream` test helper, and the package keeps W2's. X166's 0056 migration test also adds and drops `sessions.lead` (0060), which the store reads.
- **Tests on this branch.** `node --test web/app/*.test.js` passed 598 tests. `go test -race` on Postgres passed every package but the three that fail the same way on main on the test machine (`internal/console/terminal`, `internal/integration`, `internal/daemon/work/files`). The migration tests and `internal/console/coordinators` passed on SQLite and Postgres after the two test fixes above.

## Not done

- No new feature.
