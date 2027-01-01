# X166 The ceiling of a project's worker cap is a setting

Branch `fix/x166-lift-worker-cap`, on top of I15 (migrations 0056 to 0060). Specs: data-model.md ("Projects", "Settings", "Workstreams"), console-api.md ("Settings", "Projects, approvals and switches", "Project settings page", the Settings page), coordinators.md ("Limits"), work.md (the stream routes and the Streams section).

## Scope

A project's `max_workers` and a stream's `max_workers` could not pass 20: the database CHECK held `BETWEEN 0 AND 20`, and the API, the project form and the stream dialog checked the same bound. The owner wants more workers on some projects, with the ceiling as a setting rather than a number in the code.

- **The setting.** `project_worker_cap_max`, a runtime setting (a row of `console_settings`, like `default_worker_cap`): an integer from 1 to 1000, 20 with no row, so nothing changes until the owner raises it. It is in the store's registry, the memory copy, `GET` and `PATCH /v1/settings` (with its default in `defaults`, `null` resets it), `console.settings_changed`, and the Settings page as "Most workers a project may allow".
- **Migration 0061** (`0061_worker_cap_ceiling.sql`, both dialects) keeps only `max_workers >= 0` on `projects` and `workstreams` (a stream's NULL stays allowed). Postgres drops and adds `projects_max_workers_check` and `workstreams_max_workers_check`, the names Postgres gave the inline checks, checked against a real server. SQLite cannot change a CHECK, so the migration rebuilds both tables with every column (including I15's `economy` and the stream settings), default, other constraint and row, as 0046 rebuilt `projects`, with foreign keys off so the references to them stay. It adds no column: the setting is a row.
- **The check.** The store checks a project's and a stream's new `max_workers` against the setting in the transaction that writes the row, where it reads the stored value; the refusal is `400 invalid` and names the field and `project_worker_cap_max`. The console's own check keeps only the floor of 0.
- **The pages.** Concurrent workers (project Settings, Limits and machines) and the stream dialog's worker cap lose their `max="20"`. Their help names the ceiling; Save refuses a new value above it beside the field, with the same words as the console. The project's answer carries `project_worker_cap_max` beside `project`, as it carries `economy_presets`, so the page needs no request of its own.
- **What stays.** The launch limits read the stored cap as they did: a cap of 50 binds at 50. The machine caps (`worker_cap`, `default_worker_cap`, `store.MaxWorkerCap` 100) and the per-machine fair share are untouched.

## Decisions

- **An unchanged cap is never refused.** A write whose `max_workers` equals the stored value is no change (the store already wrote only changed columns), so it passes whatever the setting: lowering the setting changes no project or stream, a cap above it stays, and a save of the project's other fields still works. A write of any other value must be at most the setting, even one lower than the stored cap but still above the ceiling (50 stored, ceiling 10: 40 is refused, 10 passes). The comparison is against the row read in the write's own transaction, so two concurrent saves cannot slip a stale "unchanged" value past it. The pages apply the same rule before sending.
- **The check lives in the store**, not in the console's input check, because only the store's transaction knows the stored value; the console's check keeps the floor. The refusal is a `protocol.Invalid`, as the store's other project and stream refusals are, so its message reaches the caller.
- **A new project that names no cap** takes 3, or the setting when that is lower, so a console whose ceiling is 1 or 2 still creates projects without naming a cap.
- **No `max` attribute** on the two number fields: the browser would refuse a cap kept above a lowered ceiling with its own message, which names no setting. The pages check in script instead.
- **The stream cap is the "per-machine override" the request named**: the only other `max_workers` with the bound of 20 is the workstreams table's. `machines.worker_cap` keeps 0 to 100.
- Proposal 0012 keeps its `BETWEEN 0 AND 20`: a proposal records the design of its day, and the specs are the source of truth.

## Tests

- `internal/store`: `TestProjectWorkerCapMaxSetting` (1 to 1000, 0, 1001 and the wrong types refused, a fresh read of the table, a reset gives 20), `TestAProjectCapFollowsTheCeilingSetting` (50 refused under 20 naming the setting, -1 refused, 50 stored under 60, a lowered ceiling keeps 50, an unchanged 50 saves with a new name, 40 refused, 10 passes, a new project's default under a ceiling of 2), `TestAStreamCapFollowsTheCeilingSetting` (the same for a stream), `TestMigration0061DropsTheWorkerCapBoundAndKeepsTheRows` (a database at 0060 with a project, two streams, a worker session in a stream and a repository: every row equal after the migration, 50 and 1000 taken, -1 refused, the other checks and the foreign keys still act, the Postgres constraint definitions). Updated: `TestSettingsDefaults`, `TestCreateProjectConstraints` and the stream refusals, which asserted the old bound.
- `internal/console`: `TestProjectWorkerCapMaxRoute` (GET and PATCH, the refusals naming the key, the events, the reset; a machine's cap still refuses 101).
- `internal/console/coordinators`: `TestAProjectsCapFollowsTheCeilingSetting` and `TestAStreamsCapFollowsTheCeilingSetting` through the owner's routes, and `TestAProjectCapOfFiftyBindsItsLaunches`: with 48 workers live, a coordinator's launches 49 and 50 go, 51 is `limit_reached` at "its limit is 50", and after the ceiling drops to 10 the cap still binds at 50.
- `web/app`: `node --test` for `workerCapProblem` and `workerCapHelp` (projects) and the stream body's ceiling (streams).
- Browser: `TestTheWorkerCapCeilingSetting` drives the Settings field (a refusal of 0 beside it, 60 saved) and the project's Concurrent workers (50 under 60; above a lowered ceiling its help says so, the name saves, 40 is refused beside the field naming the setting, 10 saves).
- Each new Go and node test failed before the change: on the base the Go tests do not compile (the setting is unknown) and the node tests fail on "The worker cap is 0 to 20" and a missing `workerCapProblem`; with the setting present but the migration (a no-op 0061 in its place) and the checks taken back to the base, the project, stream, migration and launch tests fail on the old bound of 20.
- Commands: `go test -race` of `internal/store/...`, `internal/console` and every package whose tests create projects or change settings (`internal/console/...` packages, `cmd/atc-tower`, `internal/demo`, `internal/integration`), on SQLite and on Postgres 16 in tmpfs; `node --test web/app/*.test.js`; the browser tests of Settings, project settings and streams on Chrome stable; `golangci-lint run --build-tags browser`; `make hygiene`.

## Not done

- The project's overview facts and the projects list show the cap without the ceiling; the project's Settings page and the stream card say when a cap is above it.
