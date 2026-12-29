# P7 Configurable worktree roots

Branch `fix/worktree-root`. Specs: terminal.md (Worktrees, Launch options), files.md (Roots, the resolver, Configurable worktree roots), data-model.md (Checkout paths), console-api.md, worker-protocol.md, coordinators.md, folders.md (Paths), metrics.md (Project resolution) and work.md.

## Scope

Add a console default and a nullable machine override for worktree placement, with owner controls in Settings and on the machine page. Resolve the root centrally and send it to the daemon for disk sampling, usage attribution and the Files view. Launch replies expose the actual worktree path to the CLI and MCP.

A security review of the first version asked for five changes, which this task also makes: a root may not overlap a machine's checkouts, folders or home; persisted lane worktrees belong to the project the launch named; the Files view matches worktrees by real path; the daemon is told explicitly when a machine has no root; and the specs describe configurable roots everywhere they named the fixed one.

## Decisions

The default remains `~/development/.worktrees`. Clean absolute paths and home-relative paths are accepted. New launches use the effective setting; existing lanes keep their paths. After a root change, the current project's root and individual persisted old lane paths are allowed. Old project roots and unrecorded siblings grant no access. Files checks both its path resolver and direct Git-metadata worktree requests; coordinator extra directories are checked after symlink resolution on the daemon.

Migration 0045 adds the machine override on SQLite and Postgres. Historical migration fixtures temporarily add the new column while the current store seeds their old schema, then remove it before migration.

A resolved root is refused when it is a place no launch may name, holds the home, or is, holds or lies inside the checkout of any live project's repository on the machine (its own path, else the project path) or a folder path there. Otherwise a coordinator could name another project's checkout below its project's directory, and new worktrees could land inside a checkout. The owner's routes refuse such a root on every machine that would take it: the machine's own root, the default on each machine that inherits it, and the default a machine would inherit when its override is cleared. The console also checks the rule each time it uses a root, rather than refusing later home, checkout or folder changes: a root that such a change makes refused stops applying, the machine view shows no effective root, and a worktree launch says why. The owner's setting is never rewritten.

Persisted lane worktrees are read from the launch item the console stored: the lane belongs to the project its `launch_spec` names, and its path is the item's `worktree.path` once `atcd` reported it there. No migration is needed. Discovery may report a managed lane in another project that lists the same repository, and `sessions.project_id` then no longer chooses which project reaches the worktree.

The Files view compares a worktree, the project's directory below the root and each persisted lane path after resolving symbolic links, because Git records each worktree by its real path.

Desired state always names `worktree_root`: a path, or `""` when the machine has no root. `atcd` takes the default root only when the field is absent, from a console that predates configured roots, and holds no root before its first desired state. With no root, the Files view lists only persisted lanes and usage attribution places nothing by the root's layout; folder checks, which only refuse, keep refusing the default root.

A machine override takes its desired revision from the shared sequence, as every other change does, so a later change cannot give the machine the revision it already holds.

The checkout path dialog leaves the worktree root check to the console, which knows the configured roots. Clearing the default root in Settings resets it.

The CI follow-up keeps strict machine checkout validation. Before this task, `SetRepositoryCheckout` checked only the absolute prefix and stored a trailing slash unchanged; it did not normalize input. The discovered-session telemetry fixture now supplies its clean working directory rather than adding a slash.

Machine lists resolve worktree roots from shared repository and folder reads once per list. Root validation runs in memory for each machine, preserving checkout and folder overlap checks without adding database reads per machine or when the machine first reports its home. The shared layout-path read also runs before the coordinator machine reports its home, so that first report changes paths without adding a statement. The single-machine route keeps the diagnostic resolver used by launches.

## Tests

- The CI follow-up passes whole-package race checks on SQLite and Postgres for `internal/integration`, `internal/console/metrics`, `internal/store`, `internal/console`, `internal/console/checkouts`, `internal/console/coordinators`, `internal/console/files`, and `internal/console/terminal`. Lint reports zero issues; hygiene passes with the private denylist.
- The CI follow-up passes the two telemetry regressions, the stronger machine-list query-count regression with a coordinator project, and the bulk root resolver's parity and constant-query test: 20 runs each with `-race`, pinned to CPU 0 beside a CPU loader, on SQLite and Postgres.
- The checkout and configured-root browser tests pass on SQLite and Postgres. The follow-up changes no browser code or browser test.
- Focused Go race checks passed on SQLite and Postgres for settings, owner API, configured launch paths and persisted old lane access. Historical migration fixtures passed on SQLite.
- Twenty repetitions under two CPU loaders with -race passed for owner settings, launch scope, extra-directory symlinks, Files metadata filtering and matching, and desired-state propagation. macOS uses all CPUs because taskset is unavailable.
- The Chrome test saves and resets a machine override and saves the console default. Field edits are atomic browser actions so live refreshes cannot invalidate a retained protocol node.
- node --test --test-concurrency=1 web/app/*.test.js passed all 404 tests. A concurrent repeat under heavy load failed an unchanged markdown duration assertion.
- Lint passed with zero issues using a larger tool runtime budget. make hygiene passed with the private denylist after the commit.
- Full package checks were run on both backends, but are not all green: Files relay counts, process/browser checks and package runtime limits produced failures. Detailed results accompany the review report. No individual wait or sleep was lengthened.
- The existing coordinator scope regression test passed after restoring the rejected directory in its refusal message.
- After the review fixes, `go test -race -p 1` passed on SQLite for protocol, store, console, console/files, console/coordinators, console/terminal, daemon, daemon/browse, daemon/work and cmd/atc, and on Postgres for store, console, console/files, console/coordinators and console/terminal. daemon/usage passed once `jq` resolved to a real binary rather than a version-manager shim, which a temporary home breaks. In daemon/terminal, `TestCodexReadOnlyFolders` and `TestEveryOperationReachesASessionOnTheOldServer` fail on macOS as they do before this task; two Codex launch tests that timed out while other suites ran beside them passed on their own.
- New tests cover each refusal of a root (a checkout it is, holds or lies inside, a folder, the home and above it, a default on every inheriting machine, a home change), a lane reported in another project that lists the same repository (store, coordinator scope, registry and Files resolver), real Git worktrees below linked roots, and the none root from the console through `atcd`'s host, Files and usage attribution.
- Twenty runs with -race beside two CPU loaders passed for every new Go test on SQLite, and for the store, console/terminal and console/files tests on Postgres; ten runs passed for the Chrome test, which now also resets the default root from a cleared field. macOS has no taskset, so the tests shared every CPU with the loaders.
- `node --test web/app/*.test.js` passed all 404 tests. Lint passed with zero issues.

## Not done

- `PersistedWorktreePaths` is not capped and runs for each project on every desired-state build, so retained worktrees of ended lanes accumulate in the registry and in `add_dir_roots`.
- A lane still pending across a root change persists its path later without moving the desired revision; `atcd`'s `worktree_paths` catch up at the next revision.
- A relaunch is refused while the machine has no worktree root, although it reuses the lane's persisted path.
- `atcd` does not check a root's real path against refused places before it adds a worktree there; reads are checked.
- Discovery may still set `sessions.project_id` of a managed lane to another project that lists the same repository, and a relaunch then takes that project.
- A root nested in an older root (`~/development/.worktrees/<project>`) is accepted; a project whose slug equals another project's repository slug may then reach that project's old lanes.
- A checkout or folder path saved later that holds the root is accepted, and the root then stops applying, rather than the save being refused.
- A lane worktree directory replaced by a symbolic link matches by its target's real path.
