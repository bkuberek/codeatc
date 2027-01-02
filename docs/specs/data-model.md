# Data model

This spec defines the schema of the console's database: machines and their credentials, projects, sessions, messages, an append-only event log, usage snapshots and launch approvals. The database is a SQLite file by default, or a Postgres database on a PostgreSQL 16 or later server that the owner runs: one schema (`public`), owned by the database's user ([Storage](#storage)). Only `atc-tower` connects to it. The SQL below is the Postgres form; the SQLite form of each table follows the type rules of [Storage](#storage). The shapes follow RopeShift at commit `a830cb4` where they fit: the event envelope and table of `internal/adapters/sqlite/migrations/0001_ledger.sql` and `internal/ledger/event.go`, lane and generation identity from `internal/ledger/generation.go`, and message fields and states from `internal/messages/message.go` and `delivery.go`. RopeShift's per-workspace primary keys, work orders, claims and fences are left out.

## Launch effort storage

Additive migration `0026_launch_effort` adds nullable `projects.coordinator_effort TEXT` and `project_roles.effort TEXT NOT NULL DEFAULT ''` on SQLite and Postgres. Project create/change and role create/change events record these settings. Launch effort lives in the generation's stored launch item (`launch_spec`); session launch events record it. Discovered session effort remains the provider's current effort. Relaunch and restart use the stored launch setting, so discovery cannot erase it.


## Conventions

These rules apply to every table below.

- Times are UTC epoch milliseconds in `BIGINT`, named `*_at`, as in RopeShift. Wire times use the same unit; `atcd` converts the native formats of the files it reads (RFC 3339 strings, epoch seconds) before it reports them. The console's clock writes every `*_at` except `occurred_at`, which is what a machine reported.
- IDs are 26-character ULIDs in `TEXT`. `internal/store` generates the IDs it assigns with `store.NewULID`, which is `protocol.NewULIDAt`, the copy of `internal/ledger/ulid.go`, so the console and the daemons make IDs of one format with one implementation; `store.WithIDGenerator` swaps in another generator. Exceptions: `projects.slug`, `console_settings.key`, `sessions.handle`, `handle_counters.prefix`, and provider session IDs, which are whatever the provider assigned.
- Enumerations are `TEXT` with a `CHECK` constraint, so a migration can widen one without a type change.
- Authentication credentials, join token secrets, and owner session tokens store only SHA-256 digests. Recoverable notification credentials are encrypted as [notifications.md](./notifications.md) requires.
- Every write that changes state appends its event in the same transaction (see [Event ordering](#event-ordering)).
- Two backends run one store: SQLite, the default, and Postgres 16 or later ([Storage](#storage), phase B of [proposal 0001](../proposals/0001-portable-deployments.md#storage)). The Go code uses `database/sql`, with pgx's `stdlib` driver for Postgres and `modernc.org/sqlite` for SQLite, and a pool of at most 10 connections. A Postgres URL's `pool_max_conns` (lower only), `pool_min_conns`, `pool_max_conn_lifetime` and `pool_max_conn_idle_time` set the pool and are never sent to the server as settings; without them a connection lives at most 1 hour and idles at most 30 minutes, pgxpool's defaults. `database/sql` opens connections on demand, so `pool_min_conns` only keeps the connections it opened. On Postgres every connection starts with `statement_timeout` 15 s and `idle_in_transaction_session_timeout` 30 s, so when the database's disk stalls a query fails fast instead of holding its connection until the host recovers (migrations lift the statement timeout on their own connection). The backend comes from `ATC_TOWER_DATABASE_URL`: unset for SQLite, or a Postgres URL such as `postgres://lab_console@192.168.1.201:5432/lab_console?sslmode=prefer`.

## Machines and credentials

A machine is one `atcd` installation. Its credential digest lives on the machine row, because a machine has exactly one live credential.

The console keeps each machine's latest heartbeat time, report, report time, and capacity in memory. The row checkpoints `last_beat_at`, `last_report`, and `reported_at` on the first heartbeat more than 5 minutes after the previous write of `last_beat_at`. A change in reachability or capacity also writes immediately. A heartbeat that changes capacity advances `desired_rev` in the same update. An uploaded availability change can supersede the heartbeat's capacity, so the row remains authoritative for that value.

Beside the newest report, the console keeps a ring of one sample per minute of each machine's load, CPU, memory, swap and pressure for the last 24 hours, in memory only, for the machine page's Health panel ([metrics.md](./metrics.md#resource-ring), release A4). A machine's [health](./metrics.md#machine-health) is evaluated from the newest report and the ring when a machine view is built, and is never stored. It is fed by the reports the heartbeat accepts, starts empty at every start, and reads and writes nothing in the database.

At a 10-second interval, heartbeat traffic used to cost 6 machine UPDATEs per minute per machine. It now costs about one every 5 minutes per machine plus one per state change. A console restart loses at most 5 minutes of heartbeat timestamps and the latest uncheckpointed report with its timestamp. Reachability, capacity, revisions, and events remain durable.

```sql
CREATE SEQUENCE desired_rev_seq;

CREATE TABLE machines (
  id                   TEXT    PRIMARY KEY,          -- ULID atcd generated at join
  name                 TEXT    NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,31}$'),
  credential_digest    TEXT,                         -- NULL once revoked
  credential_issued_at BIGINT,
  epoch                BIGINT  NOT NULL DEFAULT 0,
  protocol INT, labd_version TEXT, os TEXT, arch TEXT,
  manifest             JSONB   NOT NULL DEFAULT '{}', -- last session-open manifest
  last_report          JSONB,                         -- checkpointed heartbeat report
  reported_at BIGINT, last_beat_at BIGINT,
  reachable            BOOLEAN NOT NULL DEFAULT false,
  capacity_available   BOOLEAN NOT NULL DEFAULT false,
  allow_workers        BOOLEAN NOT NULL DEFAULT false, -- set at registration from new_machines_run_workers; then the owner's
  worker_cap           INT     CHECK (worker_cap BETWEEN 0 AND 100), -- migration 0011; NULL: the default_worker_cap setting
  desired_rev          BIGINT  NOT NULL DEFAULT 0,
  events_high_water    BIGINT  NOT NULL DEFAULT 0,
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, revoked_at BIGINT,
  home                 TEXT,                           -- migration 0041; the last home directory a report named
  worktree_root        TEXT                            -- migration 0045; NULL inherits default_worktree_root
);
CREATE UNIQUE INDEX machines_name_live ON machines (name) WHERE revoked_at IS NULL;

CREATE TABLE join_grants (
  id            TEXT   PRIMARY KEY,
  secret_digest TEXT   NOT NULL,
  machine_name  TEXT   NOT NULL,
  created_by    TEXT   NOT NULL,                     -- owner login
  created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, revoked_at BIGINT,
  used_by       TEXT   REFERENCES machines (id),
  used_at       BIGINT
);
CREATE INDEX join_grants_open ON join_grants (expires_at) WHERE used_by IS NULL AND revoked_at IS NULL;

CREATE TABLE owner_sessions (
  token_digest TEXT   PRIMARY KEY,
  login        TEXT   NOT NULL,                      -- Tailscale-User-Login at sign-in
  created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, last_seen_at BIGINT NOT NULL
);
```

The failed-guess counter for registration lives in console memory, not in a table; a console restart resets it.

How the store applies these rows:

- Registration reads the grant `FOR UPDATE`, compares the secret digest in constant time, and refuses in this order: unknown grant or wrong secret (`bad_join_token`), revoked, expired, name different from the grant's, used by another machine, name held by another live machine. The same machine ID may register again with the same grant until it opens its first session (`epoch` is 0); that reissues the credential digest.
- A credential lookup finds the machine by digest among the unrevoked machines. Revoking a machine clears its digest, sets `revoked_at`, and ends its live sessions with `end_reason` `machine_revoked`: the processes keep running, but the console stops tracking them.
- An owner session is live while `expires_at` is ahead; an authenticated request stamps `last_seen_at` when the last stamp is a minute old, so a page that polls does not write on every request. A due stamp uses one guarded `UPDATE ... RETURNING`, matching only a live session whose stamp is at least a minute old. If no row matches, read the live session again or return `ErrNotFound`. The result is checked against the clock again after the statements, so a session that expired while the update waited for its row is refused. On Postgres this opens no transaction and takes no events advisory lock; READ COMMITTED rechecks the guard after a concurrent row writer commits, and a canceled refresh may still land its stamp, which grants nothing. On SQLite these statements hold the store's writer slot outside a transaction, respecting context cancellation while waiting; a transaction scope already owns that slot. The desired-revision broadcast used by kill switches remains an atomic write transaction in the same writer queue.
- Registration of a new machine sets `allow_workers` to the `new_machines_run_workers` setting ([Settings](#settings)), read from the console's memory. A machine that registers again keeps its value.
- `worker_cap` is how many live managed workers of all projects the machine runs at a time ([coordinators.md](./coordinators.md#limits)); NULL takes the `default_worker_cap` setting. Only the owner sets it (`PUT /v1/machines/{id}/worker-cap`), and a request that names the value it already has writes nothing. No migration seeds it: every machine starts on the default.

## Projects

A project is a registry entry that launches and coordinators read. It spans one or more Git repositories (a workspace repository and the repositories of its parts, say). One of them is its **home repository**: its coordinator runs in it, and a launch that names no repository takes it. The first repository added to a project becomes its home; removing the home makes the oldest repository left the home. A repository's checkout path on a machine is the machine's row in `repository_checkouts`, else the project's path, the same on every machine ([Checkout paths](#checkout-paths)). A repository may be checked out inside another one's directory (a workspace that holds the others); [project resolution](./metrics.md#project-resolution) places a session first by its repository's origin remote, and only then by the longest path.

```sql
CREATE TABLE projects (
  id                       TEXT    PRIMARY KEY,
  slug                     TEXT    NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
  name                     TEXT    NOT NULL,
  home_repository_id       TEXT    REFERENCES repositories (id) ON DELETE SET NULL,
  tracker_kind             TEXT    NOT NULL DEFAULT 'none' CHECK (tracker_kind IN ('none', 'beads', 'files', 'github', 'linear', 'youtrack', 'jira', 'gitlab')), -- shared API kinds: 0031; GitLab: 0033
  tracker_ref              TEXT,                     -- beads: the database name or .beads; files: the glob or table file; github: repository or Projects v2 reference; NULL for none
  tracker_config           JSONB   NOT NULL DEFAULT '{}', -- migration 0018; work.md, "Trackers"
  tracker_machine_id       TEXT    REFERENCES machines (id), -- migration 0018; the machine whose atcd reads; NULL: the default
  memory_kind              TEXT    NOT NULL DEFAULT 'none' CHECK (memory_kind IN ('none', 'engram')),
  memory_ref               TEXT,                     -- engram: the Engram project; NULL for none
  autonomy                 TEXT    NOT NULL DEFAULT 'manual'
                           CHECK (autonomy IN ('manual', 'supervised', 'autonomous')),
  paused                   BOOLEAN NOT NULL DEFAULT false,
  merge_policy             TEXT    NOT NULL DEFAULT 'owner'
                           CHECK (merge_policy IN ('owner', 'coordinator_after_review')),
  review_policy            TEXT    NOT NULL DEFAULT 'other_provider' -- migration 0029; creation explicitly uses reviewer_role
                           CHECK (review_policy IN ('reviewer_role', 'coordinator_chooses', 'other_provider')),
  coordinator_provider     TEXT    CHECK (coordinator_provider IN ('claude', 'codex')), -- a new coordinator's
  coordinator_effort       TEXT,                     -- migration 0026; empty or NULL: the CLI default
  coordinator_model        TEXT,                     -- a new coordinator's model; the CLI's default when NULL
  coordinator_machine_id   TEXT    REFERENCES machines (id), -- where a new coordinator runs; NULL: default_coordinator_machine
  coordinator_brief        TEXT    NOT NULL DEFAULT '',
  brief_template           TEXT    NOT NULL DEFAULT '', -- migration 0011; the owner's template of the brief; '' is the console's
  coordinator_prompt       TEXT    NOT NULL DEFAULT '', -- the owner's opening prompt for a coordinator; '' is the brief
  worker_prompt            TEXT    NOT NULL DEFAULT '', -- put before every new worker's opening prompt; '' is none
  coordinator_lane_id      TEXT,                     -- current coordinator session, if any
  coordinator_adopted      BOOLEAN NOT NULL DEFAULT false, -- true: the owner adopted it; false: the console launched it
  coordinator_restart_resume BOOLEAN NOT NULL DEFAULT false, -- migration 0014; the console's restart resumes the coordinator's conversation
  trust_own_worktrees      BOOLEAN NOT NULL DEFAULT true, -- migration 0049; atcd answers Claude Code's trust dialog for the project's own worktrees and checkouts
  done_keep_days           INTEGER NOT NULL DEFAULT 7 CHECK (done_keep_days BETWEEN 0 AND 3650), -- migration 0051; the Work page archives done items older than this
  done_max_items           INTEGER NOT NULL DEFAULT 20 CHECK (done_max_items BETWEEN 0 AND 1000), -- migration 0051; and those past the newest this many
  streams_from_tracker     TEXT    NOT NULL DEFAULT 'propose', -- migration 0055; the stream settings of [Workstreams](#workstreams)
  stream_skip              TEXT[]  NOT NULL DEFAULT '{}',
  leads_allowed            BOOLEAN NOT NULL DEFAULT true,
  lead_depth               INT     NOT NULL DEFAULT 2,
  max_leads                INT     NOT NULL DEFAULT 3,
  max_leads_per_stream     INT     NOT NULL DEFAULT 1,
  standing_leads_allowed   BOOLEAN NOT NULL DEFAULT true,
  economy                  JSONB   NOT NULL DEFAULT '{}', -- migration 0057; the economy settings, an absent key its default (TEXT on SQLite)
  max_workers              INT     NOT NULL DEFAULT 3 CHECK (max_workers >= 0), -- migration 0056 dropped the bound of 20; the project_worker_cap_max setting bounds a new value
  launches_per_hour        INTEGER NOT NULL DEFAULT 12 CHECK (launches_per_hour >= 0), -- 0: no limit
  allowed_machine_ids      TEXT[]  NOT NULL DEFAULT '{}',
  subscription_ceiling_pct INT     NOT NULL DEFAULT 80 CHECK (subscription_ceiling_pct BETWEEN 1 AND 100),
  claude_permission_mode   TEXT    NOT NULL DEFAULT 'default',
  codex_permission_mode    TEXT    NOT NULL DEFAULT 'default',
  color                    TEXT    CHECK (color ~ '^#[0-9a-f]{6}$'), -- migration 0010; the web UI's colour; NULL: none
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, archived_at BIGINT,
  CONSTRAINT projects_tracker_ref_check CHECK ((tracker_kind = 'none' AND tracker_ref IS NULL) OR (tracker_kind = 'linear') OR (tracker_kind <> 'none' AND tracker_ref IS NOT NULL)),
  CONSTRAINT projects_memory_ref_check  CHECK ((memory_kind = 'none') = (memory_ref IS NULL))
);

CREATE TABLE repositories (
  id             TEXT   PRIMARY KEY,
  project_id     TEXT   NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug           TEXT   NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
  name           TEXT   NOT NULL,
  repo_url       TEXT   NOT NULL,
  default_branch TEXT   NOT NULL DEFAULT 'main',
  checkout_path  TEXT   CHECK (checkout_path LIKE '~/%' OR checkout_path LIKE '/%'), -- migration 0041; the owner's path on every machine; NULL: the default
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug)
);

CREATE TABLE repository_checkouts (
  repository_id TEXT NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
  machine_id    TEXT NOT NULL REFERENCES machines (id) ON DELETE CASCADE,
  path          TEXT NOT NULL CHECK (path LIKE '/%'),
  PRIMARY KEY (repository_id, machine_id)
);

CREATE TABLE console_settings (
  key        TEXT   PRIMARY KEY,                     -- 'hands_off', 'tested_versions', and the runtime settings below
  value      JSONB  NOT NULL,
  updated_at BIGINT NOT NULL,
  updated_by TEXT   NOT NULL
);
```

A project's **folders** (release A6, migration 0019) are directories beside its repositories, each with a path per machine, in `folders` and `folder_paths`; [folders.md](./folders.md#data) has their tables and rules. A slug names one root of a project: it is unique across the project's repositories and folders together, which the store checks when it adds either.

`home_repository_id` is set when the console adds a project's first repository, and is NULL only for a project with none; the store sets it only to a repository of the project. A repository's slug never changes, because worktree paths and launch items name it; an empty slug is made from the URL's last path segment (lowercase, other characters as hyphens), an empty name is the slug. Repositories are listed by slug.

### Checkout paths

A repository's **checkout path** on a machine (release P6, migration 0041) is the first of:

1. **The machine's own path**: its row in `repository_checkouts`, which the owner sets for that machine.
2. **The project's path**: `repositories.checkout_path`, which the owner sets once for every machine, below the home (`~/development/example/acme`) or absolute (`/srv/src/acme`).
3. **The coordinator's layout**: the coordinator machine's own path for the repository (its row, step 1), made home-relative. The machine is the project's `coordinator_machine_id`, else the `default_coordinator_machine` setting, each only while it names a machine that is not revoked, else the first machine by name that has a row for the project's home repository (a row first use pinned counts), as for the [tracker machine](./work.md#trackers). It is one machine per project, so every repository follows the same machine's layout, and it changes only when a setting, a project's coordinator machine, a revocation or a row does: never because a machine joins or reports. A change moves only the machines that never used the checkout, which first use pins (below). A row below that machine's home (`machines.home`) becomes `~/` and the part below the home; a row outside the home stays absolute. A coordinator machine with no row for the repository, or whose home is not known yet, gives nothing here.
4. **The URL's default**: `~/development/<owner>/<repo>`, from the repository URL (`store.DefaultCheckoutPath`).

Steps 2 to 4 give the repository's **project path**, which is the same for every machine: `~/` and a relative path, or an absolute path. A machine expands `~/` with its own home (`/home/<user>` on Linux, `/Users/<user>` on macOS), and takes an absolute path as it is; a machine that has not reported its home yet has no path from a home-relative project path. A machine's home is the last one its reports named (`machines.home`): a report whose disk part did not finish in time names none, and the home stays, so neither the machine's paths nor the layout it gives others fall back to the URL's default.

**First use pins a checkout.** The first launch into a checkout (the launch item's repository and path, when the launch is stored; a directory launch pins nothing), or the first report that says a checkout is `ready` at the path the machine resolves to now, gives the machine a row of its own with that path when it has none. The console writes `project.updated` with `checkout` `{"repository_id", "machine_id", "path", "pinned": true}` and moves no revision, since the path is the one the machine already resolves to. So a change of the coordinator machine, of its rows or of the `default_coordinator_machine` setting moves only the machines that never used the checkout, and a checkout in use never moves under its sessions. Removing a machine's row (`DELETE .../checkouts/{machine}`) lets it follow the layout again until its next use pins it there. So a project whose home repository sits at `~/development/acme` on the coordinator machine, with its other repositories checked out inside it (`~/development/acme/docs`), has the same layout on every machine without a row for each. The API names where a project path came from as `checkout_path_source`: `owner` (step 2), `coordinator` (step 3) or `url` (step 4).

`checkout_path` is NULL (the owner set none) or, as the store checks: `~/` followed by a relative path, or an absolute path; clean (no `.` or `..` segment, no empty segment, no trailing slash), at most 1024 bytes, with no control character, and neither `/`, the home itself (`~/` alone), nor the console's default worktree root (`default_worktree_root`, `~/development/.worktrees` unless the owner set another, [terminal.md](./terminal.md#worktrees)) or a path inside it, written below the home or out in full (for a home-relative default, any path with its segments, `development/.worktrees` by default), nor a path that, expanded with a live machine's home, lies inside that machine's worktree root. A machine's own path (`PUT .../checkouts/{machine}`) has the same shape and is not inside that machine's worktree root. The table's CHECK keeps only the prefix. The store keeps it as given, never expanded.

Every place that needs a repository's path on a machine takes this one resolution (`store.RepositoryCheckoutPath`, and for many sessions at once `store.RepositoryPlaces` with `store.ExpandCheckoutPath`): desired state's registry, a launch and the clone it makes of a missing checkout ([terminal.md](./terminal.md#worktrees)), a directory launch's repository and the session views, launch options, the brief, the Files tab and the tracker's read. Resolution reads no disk: whether the path holds the repository is what `atcd` reports for each repository of the registry ([worker-protocol.md](./worker-protocol.md#heartbeat), `checkouts`).

Because desired state's registry holds the resolved paths, a change of anything the resolution reads moves every machine's desired revision: a repository or its rows (as before), a project's `coordinator_machine_id` or home repository (as any project change does), the `default_coordinator_machine` setting, and a machine's home. A heartbeat whose report names a home other than the machine's stored one is written at once, not at the next checkpoint, and moves every machine.

Before release P6, step 1 fell through to step 4 directly. No machine switches paths silently: migration 0041 gives every pair of a machine and a repository that was used, and has no row, a row with the path it resolved to then, the URL's default below the machine's home (below). A machine with a row keeps it, and a pair never used, like any new machine, follows the coordinator's layout.

`coordinator_restart_resume` makes the console's automatic restart of a coordinator it launched resume the last conversation, with a fresh start when that is impossible or the conversation is full ([coordinators.md](./coordinators.md#how-the-console-applies-this)); the owner changes it with `PATCH /v1/projects/{project}`.

`trust_own_worktrees` (migration 0049, on by default for new and existing projects) is "Trust the project's own worktrees automatically" in Settings → Workers: each launch carries it to `atcd` as `trust_own_dirs`, read from the project each time desired state is built (so a queued launch, or one waiting for approval, follows a change; the stored launch item's copy is not used, and a repeated launch request does not compare it), and `atcd` then answers Claude Code's trust dialog when it names exactly the launch's own worktree or checkout ([terminal.md](./terminal.md#first-run-dialogs)). The migration adds the column with its default on SQLite and Postgres, and rewrites no row.

`done_keep_days` and `done_max_items` (migration 0051) are "Keep done items on the board for N days" and "Show at most M done items" in Settings → Work. The Work page reads them with the project and archives, by filtering only, the done items past either ([work.md](./work.md#the-work-page), Archived done items); nothing else reads them, and no tracker read or snapshot changes with them. The migration adds both columns with their defaults and checks on SQLite and Postgres, and rewrites no row.

`max_workers` is a whole number from 0. Its ceiling is the `project_worker_cap_max` runtime setting ([Settings](#settings)), 20 unless the owner sets another, which the store checks in the transaction that writes the project, reading the setting's row of `console_settings` there (not the console's memory copy, which changes only after a settings write commits) and the project's row it holds: a new project's `max_workers`, and a change to a value other than the stored one, must be at most the setting, else `400 invalid` with a message that names `project_worker_cap_max`. A write that leaves the stored value as it is passes, so lowering the setting changes no project: a cap above it stays, the project's Settings shows it as above the ceiling, and the project's other fields still save. A new project that names no `max_workers` takes 3, or the setting when that is lower. A stream's `max_workers` follows the same rule ([Workstreams](#workstreams)). Before migration 0061 the CHECK held the bound of 20 itself; `0061_worker_cap_ceiling.sql` keeps only `max_workers >= 0` on `projects` and `workstreams` (where NULL stays allowed). On Postgres it drops and adds `projects_max_workers_check` and `workstreams_max_workers_check`; on SQLite, where a CHECK cannot change in place, it rebuilds both tables with every column, default, other constraint and row as they were, with foreign keys off so the references to them (`sessions.stream_id`, the project's repositories, folders, roles and the rest) stay. It rewrites no value and adds no column: the setting is a row of `console_settings`.

`coordinator_lane_id` names the project's coordinator session and `coordinator_adopted` how it came to be one: false for a session the console launched as the coordinator, which it restarts when it ends, and true for a session the owner adopted, which it never restarts. Both are set and cleared together, by the coordinators feature only ([coordinators.md](./coordinators.md#how-the-console-applies-this)). The `coordinator_` provider, model and machine are the settings of a coordinator the owner starts from the console, and nothing else reads them.

When the console creates a project with no `allowed_machine_ids`, it fills them with the IDs of the live machines whose `allow_workers` is true at that moment (`store.defaultAllowedMachines`), in one read of `machines`. In `local` mode the owner may create a project before `atcd` enrolls, and the list is then empty, which the limit check refuses every launch with (`internal/console/coordinators/limits.go`). So in `local` mode the registration of a new machine whose `allow_workers` is true adds its ID to every project whose list is empty or names only revoked machines (a machine enrolled again after a reinstall), in the registration's transaction, with a `project.updated` event (actor `system`) for each project it changes. In `fleet` mode registration changes no project: the owner chooses each project's machines. The permission mode values are defined in the [terminal spec](./terminal.md#launch-command).

A project names its tools instead of assuming them ([proposal 0001](../proposals/0001-portable-deployments.md#trackers-and-memory)):

- `tracker_kind` is where its work is tracked: `none`, `beads` with the Beads database in `tracker_ref` (`.beads` for the checkout's own), or, from release A5, `files` with the glob or table file of its task records; `tracker_config` holds the kind's settings and `tracker_machine_id` the machine that reads it ([work.md](./work.md#trackers)). Shared migration 0031 widens the constraint for `github`, `linear`, `youtrack`, and `jira`; each phase E reader enables and validates its own kind. Migration 0033 adds GitLab project issues and optional board label states. E1 supplies GitHub Issues and Projects v2, with credentials kept on its tracker machine. The tracker decides the shape of a session's `issue_ref` and the branch a launch takes for it ([terminal.md](./terminal.md#worktrees)), and the tracker part of the coordinator brief ([coordinators.md](./coordinators.md#the-brief)).
- `memory_kind` is where its agents keep what they learn: `none`, or `engram` with the Engram project in `memory_ref`. It decides the memory part of the brief.
- A kind other than `none` needs its reference, and `none` has none (the two table constraints). The owner API trims a reference, takes `.beads` for an empty one for `beads`, refuses an empty one for `files`, and takes the project's slug for an empty one for `engram`. A new project is `none` and `none`.
- `brief_template` is the owner's template of the coordinator brief, at most 64 KiB, `''` for the console's own ([coordinators.md](./coordinators.md#the-brief)).

The console calls no tracker or memory API: agents use their own tools, and the console only names the tool and the reference in the brief. To show the work, the tracker machine's `atcd` reads Beads and task files, read-only, while the owner looks ([work.md](./work.md#reading)); the console keeps a summary per project only:

```sql
CREATE TABLE project_work (                         -- migration 0018
  project_id TEXT   PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
  machine_id TEXT,                                  -- the machine whose read gave it
  summary    JSONB  NOT NULL,                       -- {"counts": {"<state>": n}, "ready", "unknown", "dropped", "dropped_lower_bound"?, "total"}
  error_code TEXT,                                  -- the last read's error, NULL when it worked
  changed_at BIGINT NOT NULL                        -- when summary or error_code last changed
);
```

A row is written only when its summary or error code changes ([work.md](./work.md#database-cost)).

`color` is the owner's colour for the project in the web UI ([console-api.md](./console-api.md#web-ui)), `#` and six hex digits in lowercase; NULL draws the project in the hue of its slug. The store takes the digits in either case and stores them in lowercase (`store.NormalizeColor`), and an empty string clears the colour. `UpdateProject` leaves out a colour the project already has, so a patch that names only that writes nothing. No machine reads the colour: a patch that changes only the colour writes `project.updated` but moves no machine's `desired_rev`.

`console_settings.hands_off` holds a JSON boolean; an absent row means off. Turning it on cancels every pending approval. The console writes `tested_versions`; this spec does not define its shape.

### Settings

The runtime settings are the owner's, not the host's: rows of `console_settings`, so they survive a reinstall of the console and change without a restart ([proposal 0001](../proposals/0001-portable-deployments.md#configuration)). The settings the console reads before it can reach its database come from nonsecret environment variables and its private bootstrap secrets file instead ([deployment.md](./deployment.md#atc-tower-serve)).

| Key | Value | No row means | Read by |
|---|---|---|---|
| `time_zone` | An IANA zone name (`"Europe/Berlin"`), one that `time.LoadLocation` loads using Go’s host lookup with embedded fallback, which is all the rollup needs, because it computes the days in Go ([Storage](#storage)); never `""` or `"Local"`. Changes freely; usage is stored in UTC slots ([Retention](#retention)) | Not settled yet: the console settles it at start ([deployment.md](./deployment.md#atc-tower-serve)), so a running console always has one | Display-day boundaries and the 03:30 local retention run ([Retention](#retention)), "today" in the usage views ([metrics.md](./metrics.md#live-usage-in-the-console)) |
| `default_worktree_root` | A clean absolute or `~/`-relative path | `~/development/.worktrees` | New worktrees on machines without an override |
| `default_worker_cap` | An integer from 0 to 100 | 2 (`DefaultWorkerCap`) | The limits, for a machine whose `worker_cap` is NULL |
| `default_coordinator_machine` | A machine ID | The only live machine when exactly one machine is live (not revoked), else none | Starting a coordinator for a project with no `coordinator_machine_id` ([coordinators.md](./coordinators.md#how-the-console-applies-this)) |
| `new_machines_run_workers` | A boolean | `true` when `ATC_TOWER_MODE` is `local`, `false` when it is `fleet` | Registration of a new machine |
| `memory_floor_bytes` | An integer from 0 to 1 TiB (2^40) | 4 GiB (`DefaultMemoryFloorBytes`) | The limits and the brief |
| `auto_placement` | A boolean | `true` | Worker launches that name no machine, or `auto`: placed on the machine with the most room while on, refused while off ([coordinators.md](./coordinators.md#automatic-placement)) |
| `answer_first_run_dialogs` | A boolean | `true` | Every launch item's `answer_first_run_dialogs`, read anew each time desired state is built: `atcd` answers Claude Code's auto mode offer and its Bypass Permissions warning to match the console's permission mode for the launch ([terminal.md](./terminal.md#first-run-dialogs)) |
| `dialog_owner_grace_minutes` | An integer from 0 to 1440 | 5 (`DefaultDialogOwnerGraceMinutes`) | How long a dialog a worker waits on before its first prompt stays with the coordinator that launched it before the owner is told; 0 tells the owner at once ([terminal.md](./terminal.md#first-run-dialogs)) |
| `project_worker_cap_max` | An integer from 1 to 1000 | 20 (`DefaultProjectWorkerCapMax`) | The store's check of a project's and a stream's new `max_workers` ([Projects](#projects), [coordinators.md](./coordinators.md#limits)): the most workers a project may allow. Lowering it changes no stored cap; the machine caps (`worker_cap`, `default_worker_cap`, at most 100) are a separate limit it does not touch |
| `approvals_in_inbox` | A boolean | `false` | Whether a launch approval and an owner request that waits on the owner also get a message in the owner's inbox; off, they show on the Approvals page alone and the store settles the copies that still wait ([owner-requests.md](./owner-requests.md#messages-of-a-request), "Where an approval shows"). The store reads the row in the transaction that writes the approval or the request, as it does `project_worker_cap_max` |
| `command_wait_notice_minutes` | An integer from 0 to 1440 | 10 (`DefaultCommandWaitNoticeMinutes`) | The coordinators module, which tells a coordinator once why its pending command still waits after this many minutes; 0 never tells ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Commands when idle") |
| `work_summaries_auto_refresh` | A boolean | `true` | The console reads tracker summaries every ten minutes while at least one authenticated browser is connected ([work.md](./work.md#scheduled-summaries)); turning it off leaves explicit refresh available |
| `unread_badge` | A boolean | `true` | The web UI's unread count in the tab's title, the favicon and the app badge ([console-api.md](./console-api.md#web-ui)), and the `unread` of a Web Push payload ([notifications.md](./notifications.md#the-unread-count-outside-the-page)). It is the owner's, so it holds on every device: the service worker cannot read a page's storage, and a push carries 0 while it is off, which clears the badge |
| `notices_in_inbox` | A boolean | `true` | Whether the owner's Inbox shows the console's notices, folded into one digest row ([messaging.md](./messaging.md#owner-inbox)). While it is off the Inbox hides them, and the inbox's unread count (`unread` of `GET /v1/inbox`, the badges and a Web Push payload's `unread`) leaves them out: they stay unread in the store, uncounted |
| `notification_actions` | A boolean | `true` | The `answer` of a Web Push payload, which puts Approve and Deny on the alert of one approval or one approve-or-deny owner request, and the console's acceptance of an answer with `source: "notification"` ([notifications.md](./notifications.md#answering-from-an-alert)). It is the owner's, so it holds on every device |
| `show_project_spend` | A boolean | `true` | The Projects list: whether each card shows the project's API-equivalent spend of the last 7 days ([console-api.md](./console-api.md#the-projects-list)) |
| `new_project_economy` | An object of economy settings, checked as a project's `economy` is ([Projects](#projects)); the stored object holds only the keys the owner set | `{}`: the settings' defaults | Creating a project ([console-api.md](./console-api.md#projects-approvals-and-switches)): the project's `economy` starts as it |
| `new_project_stop_idle_workers_after_minutes` | An integer from 0 to 10080 | 30 | Creating a project that names no `stop_idle_workers_after_minutes` |

A row always holds a valid value: the owner API checks it before the write, and the store refuses a key it does not know. Resetting a setting deletes its row, so the default applies again; `time_zone` cannot be reset. A stored machine ID that names a revoked machine counts as no row. Later specs add keys to this table: the API refuses a key it does not know, and the console ignores a stored row whose key it does not know, with one log line at start, so a key a newer release wrote does not stop an older one.

**The cache.** The console reads every row of `console_settings` once at start, before it listens, and keeps the runtime settings in memory. It is the only writer, so a change updates the memory after its transaction commits, and no request, job or limit check reads the table for a runtime setting. (`hands_off` keeps its own reads, which this spec does not change.)

**A change** is one transaction: an upsert of each key whose new value differs from the stored one (a reset deletes the row, and resetting a key with no row changes nothing), the hooks below, and one `console.settings_changed` event with the keys that changed. A request that changes nothing writes nothing, not even the event.

**Hooks.** A module that keeps state derived from a setting implements `console.SettingsHook`, and `PATCH /v1/settings` runs every registered hook inside its transaction, after the upserts, with the transaction and the old and new values of the keys that changed. A hook writes only its own rows; a hook that fails rolls the whole change back, and the answer is its error. Proposal 0002's schedules module is the first: on a change of `time_zone` it computes `next_run_at` of every cron schedule that is not paused again in the new zone, and, as a `console.SettingsCommitter`, wakes its timer after the commit. A running console always has a time zone (it settles one at start, before it listens, [deployment.md](./deployment.md#atc-tower-serve)), so a hook never sees none. Settling the zone at start runs no hook: nothing a hook keeps exists before the first zone.

## Sessions and generations

A session is one lane: a ULID `lane_id` that never changes, plus a `generation` counter, plus the provider's own session ID, as RopeShift's lanes and generations are. Managed sessions start as a launch request; observed ones start at discovery.

```sql
CREATE TABLE sessions (
  lane_id              TEXT    PRIMARY KEY,
  handle               TEXT    NOT NULL,             -- terminal.md, "Session handles"; unique, the owner may change it
  handle_set_at        BIGINT  NOT NULL,             -- when the handle was last set; only grows; a tmux rename's requested_at
  machine_id           TEXT    NOT NULL REFERENCES machines (id),
  project_id           TEXT    REFERENCES projects (id),
  provider             TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  kind                 TEXT    NOT NULL CHECK (kind IN ('managed', 'observed')),
  role                 TEXT    NOT NULL,             -- worker, coordinator, driven or a role's slug (release A7, checked in Go); the console's; no row of atcd sets it
  state                TEXT    NOT NULL
                       CHECK (state IN ('pending', 'starting', 'working', 'waiting_for_input', 'idle', 'ended')),
  state_reason         TEXT,
  state_source         TEXT    CHECK (state_source IN ('registry', 'transcript', 'rollout', 'process', 'console')),
  state_at             BIGINT  NOT NULL,                -- discovery's state_since
  generation           INT     NOT NULL DEFAULT 1,
  provider_session_id  TEXT,                         -- current generation's
  launch_id            TEXT    UNIQUE,               -- managed only; reused on retries
  launch_spec JSONB, launch_expires_at BIGINT, approval_id TEXT, -- launch_spec: the desired-state item, launch options included
  coordinator_lane_id  TEXT    REFERENCES sessions (lane_id),
  resumed_from_lane_id TEXT    REFERENCES sessions (lane_id) ON DELETE SET NULL, -- migration 0014; the observed lane a Resume here lane continues
  parent_lane_id       TEXT    REFERENCES sessions (lane_id) ON DELETE SET NULL CHECK (parent_lane_id <> lane_id), -- migration 0030; observed nested sessions
  terminal_kind        TEXT    CHECK (terminal_kind IN ('tmux', 'ssh', 'ide', 'terminal', 'unknown')), tty TEXT,
  tmux_socket          TEXT,                         -- full socket path, on any socket
  tmux_console         BOOLEAN NOT NULL DEFAULT false, -- true when tmux_socket is the console's own, tmux -L codeatc
  tmux_target          TEXT,                         -- <session>:<window_id>.<pane_id>
  pid                  INT,                          -- discovery's owner_pid
  process_started_at   BIGINT,                       -- discovery's owner_started_at
  client_pid           INT,                          -- Codex TUI attached to the shared daemon
  cwd                  TEXT,
  worktree_path        TEXT,
  worktree_state       TEXT    NOT NULL DEFAULT 'none'
                       CHECK (worktree_state IN ('none', 'present', 'kept', 'removed')),
  branch               TEXT,
  issue_ref            TEXT,                         -- the issue in the project's tracker: bd-42; migration 0011 renamed beads_issue; atc_progress sets it too
  work_state           TEXT    CHECK (work_state IN ('in_progress', 'in_review', 'blocked', 'done')), -- migration 0018; atc_progress
  work_note            TEXT,                         -- migration 0018; atc_progress's note, redacted, one line of at most 200 bytes
  work_at              BIGINT,                       -- migration 0018; when atc_progress last changed issue_ref, work_state, work_note or the steps
  work_done            INT     CHECK (work_done >= 0),  -- migration 0021; atc_progress's steps done of the item
  work_total           INT     CHECK (work_total >= 1), -- migration 0021; the item's steps in all; set or null with work_done, work_done <= work_total
  title                TEXT,                         -- discovery's name; a managed Codex session keeps its launch's name
  model TEXT, effort TEXT, cli_version TEXT, entrypoint TEXT,
  subagents            INT     NOT NULL DEFAULT 0,
  subagent_list        JSONB   NOT NULL DEFAULT '[]', -- migration 0053; the row's subagent_list (session-discovery.md, "Subagents")
  messaging            JSONB   NOT NULL DEFAULT '{}', -- socket_path, peer_protocol, peer_features, queue_capable
  warnings             TEXT[]  NOT NULL DEFAULT '{}',
  last_activity_at     BIGINT,
  stop_requested_at BIGINT, stop_requested_by TEXT,
  stop_mode            TEXT    CHECK (stop_mode IN ('graceful', 'kill')),
  dialog_noticed_generation INTEGER,                 -- migration 0050; the generation whose dialog before the first prompt the console told about
  tier                 TEXT    NOT NULL DEFAULT '', -- migration 0054; the launch's tier (proposal 0011): light, standard or deep from slice E1, empty before it and for observed sessions
  stream_id            TEXT    REFERENCES workstreams (id) ON DELETE SET NULL, -- migration 0055; the session's stream ([Workstreams](#workstreams)), set from W2
  tier_reason          TEXT    NOT NULL DEFAULT '', -- migration 0058; the coordinator's one line on why it chose the tier (slice E1)
  escalated_from_lane_id TEXT  REFERENCES sessions (lane_id) ON DELETE SET NULL, -- migration 0059; the failed attempt this launch escalates to a higher tier (coordinators.md, "Escalation")
  lead                 SMALLINT NOT NULL DEFAULT 0 CHECK (lead IN (0, 1, 2)), -- migration 0060; 1 an on-demand lead, 2 a sub-lead ([coordinators.md, "Leads"](./coordinators.md#leads))
  started_at BIGINT, ended_at BIGINT,
  end_reason           TEXT    CHECK (end_reason IN ('exited', 'dormant', 'stopped', 'killed', 'launch_failed',
                                                     'launch_expired', 'process_gone', 'machine_revoked')),
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL
);
CREATE UNIQUE INDEX sessions_live_process ON sessions (machine_id, pid, process_started_at)
  WHERE state <> 'ended' AND pid IS NOT NULL;
CREATE INDEX sessions_machine_state ON sessions (machine_id, state);
CREATE INDEX sessions_project_state ON sessions (project_id, state);
CREATE INDEX sessions_provider_id   ON sessions (provider, provider_session_id);
CREATE INDEX sessions_ended         ON sessions (ended_at) WHERE state = 'ended';
CREATE UNIQUE INDEX sessions_handle ON sessions (handle);
CREATE INDEX sessions_resumed_from ON sessions (resumed_from_lane_id) WHERE resumed_from_lane_id IS NOT NULL;
CREATE INDEX sessions_escalated_from ON sessions (escalated_from_lane_id) WHERE escalated_from_lane_id IS NOT NULL;

CREATE TABLE handle_counters (
  prefix TEXT   PRIMARY KEY,                         -- '<project slug or machine name>-<role>'
  last_n BIGINT NOT NULL                             -- the last n a default handle took
);

CREATE TABLE session_generations (
  lane_id             TEXT   NOT NULL REFERENCES sessions (lane_id) ON DELETE CASCADE,
  generation          INT    NOT NULL,
  provider_session_id TEXT,
  start_reason        TEXT   NOT NULL
                      CHECK (start_reason IN ('initial', 'discovered', 'clear', 'resume', 'relaunch')),
  started_at BIGINT NOT NULL, ended_at BIGINT, end_reason TEXT,
  PRIMARY KEY (lane_id, generation)
);
CREATE INDEX session_generations_provider_id ON session_generations (provider_session_id);
CREATE INDEX session_generations_started ON session_generations (started_at)
  WHERE start_reason IN ('initial', 'resume', 'relaunch');      -- migration 0014; the launch-rate count
```

The states are the [session discovery](./session-discovery.md#state-machine) states plus `pending` (a managed launch whose process does not exist yet). Against RopeShift's `internal/lanes/state.go`: `pending`, `starting`, `working`, `idle` and `ended` keep their names; `waiting_for_input` is RopeShift's `needs_decision`. RopeShift's other states, including `parked`, are left out, because atc-tower has no park, handoff or breaker machinery. `stalled` is not stored: it is a display flag the console derives from `state = 'working'` and an old `last_activity_at`. Only `atcd` reports and console launch bookkeeping move `state`; no API writes it directly (RopeShift FR-LANE-5).

Freshness is computed on read, as in RopeShift's `LaneView`: `observed` when the session's machine is `reachable`, otherwise `last_reported`. The UI shows `last_reported` rows of an unreachable machine as unreachable; `unreachable` is a UI condition derived from a stale machine heartbeat, not a stored state.

Identity rules:

- The console assigns a managed lane's ID when it accepts the launch, and an observed lane's ID the first time a row arrives without one, keyed by `(machine_id, pid, process_started_at)` (see the [worker protocol](./worker-protocol.md#heartbeat)). The partial unique index enforces that key while the session lives.
- The console assigns a session's handle in the transaction that creates its row (a launch, or the first lane of an observed session), by the rules of [terminal.md](./terminal.md#session-handles): a default handle increments its prefix's `handle_counters` row (an upsert that returns `last_n`), and a taken handle takes a suffix. The handle never changes but by the owner's rename (`session.handle_changed`), which may also rename an ended session. `handle_set_at` is the row's creation time, and each rename sets it to the later of now and its value plus 1, so it only grows: it is the `requested_at` of the session's `tmux_renames` item ([worker-protocol.md](./worker-protocol.md#desired-state)). Every lookup by handle uses `sessions_handle`. Handles are validated in Go, as every regex rule of a new migration is ([proposal 0001](../proposals/0001-portable-deployments.md#storage)).
- A generation starts with `initial` (managed launch), `discovered` (first sight of an observed process), `clear` (the live process reports a new provider session ID, as after Claude's `/clear`), `resume` (a managed relaunch with the provider's resume flag, or generation 1 of a lane that [Resume here](./terminal.md#resume-here) made) or `relaunch` (a managed relaunch without it).
- `resumed_from_lane_id` is set once, when Resume here creates the lane, to the ended observed lane it continues, and never changes; retention deleting that lane clears it. Such a lane is managed, of role `driven`, and is a lane of its own: the observed lane stays ended.
- `role` is one of the built-ins `worker`, `coordinator` and `driven`, or from release A7 the slug of one of the project's roles at the time it is written ([roles.md](./roles.md#data)); migration 0020 drops its `CHECK`, and the console checks it in Go. An observed session is `driven`, except the process of a managed lane the console ended while it ran, which keeps the lane's `worker` or on-demand role and its `coordinator_lane_id` ([worker-protocol.md](./worker-protocol.md#heartbeat)).
- The launch rate of a project (`launches_per_hour`) counts the generations of its managed sessions that are neither a coordinator nor `driven` (workers, and from release A7 role sessions) whose `start_reason` is `initial`, `resume` or `relaunch` and whose `started_at` is in the last hour, on `session_generations_started` joined to `sessions` by key, so a relaunch counts as a launch ([coordinators.md](./coordinators.md#how-the-console-applies-this)).

How the store moves sessions:

- `state` moves from any live state to any other live state except `pending`, which only a new launch or relaunch sets. `ended` is final: a session never leaves it, and a relaunch of an ended managed lane starts the next generation as `pending` with a new `launch_id` and no provider session ID, which the new process binds.
- A launch is idempotent on `launch_id`: a retry returns the stored session, writes no event and does not bump the machine's `desired_rev`. `launch_expires_at` defaults to 10 minutes after the request and may not be more than 24 hours ahead. A pending launch past it ends as `launch_expired`, with `session.launch_failed` written by the system actor.
- A stop of a pending launch ends it at once as `stopped`. A stop of an observed session needs `observed_confirmed`. Asking again for the same or a gentler mode changes nothing; `kill` escalates a graceful request.
- Ending a session closes its current generation, settles its open messages (see [Messages](#messages)) and bumps the machine's `desired_rev`.
- `session.activity` is written at most once a minute per lane.
- A `session.launch_started` report for a process that discovery already recorded as a live observed session is refused as a conflict, because the process key is unique among live sessions; the caller settles the duplicate first.

## Messages

Messages keep RopeShift's envelope fields and delivery states, with the addressing of the [messaging spec](./messaging.md#addressing). An address (`lane:`, `name:`, `coordinator:`, `project:` or `owner`) is resolved at send time: to one lane, to every live lane of a project (one row per recipient, sharing a `broadcast_id`), or to the owner's inbox (no lane). An [owner broadcast](./messaging.md#owner-broadcasts) stores one row per recipient too, each addressed `lane:<recipient lane id>`, sharing a `broadcast_id`. A session's reply to a notice of the console is stored with the address `console` and no lane ([messaging.md](./messaging.md#replies-to-notices-of-the-console)).

```sql
CREATE TABLE messages (
  id            TEXT   PRIMARY KEY,                  -- client-generated ULID; a retry sends once
  envelope      INT    NOT NULL DEFAULT 1,
  address       TEXT   NOT NULL,                     -- as the sender wrote it, for example 'coordinator:ropeshift'
  broadcast_id  TEXT,                                -- shared by the rows of one project: message or owner broadcast
  to_lane_id    TEXT   REFERENCES sessions (lane_id) ON DELETE CASCADE, -- NULL for 'owner' and 'console'
  to_generation INT,
  thread_id     TEXT   NOT NULL,                     -- the first message's ID; replies inherit it
  from_kind     TEXT   NOT NULL CHECK (from_kind IN ('session', 'owner', 'system')),
  from_id       TEXT   NOT NULL,
  sender_seq    BIGINT NOT NULL,                     -- RopeShift's from.seq
  reply_to      TEXT   REFERENCES messages (id) ON DELETE SET NULL,
  kind          TEXT   NOT NULL CHECK (kind IN ('instruction', 'notice', 'answer')),
  body          TEXT   NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 8192),
  created_at BIGINT NOT NULL, stale_at BIGINT NOT NULL, expires_at BIGINT NOT NULL,
  reply_by BIGINT, traceparent TEXT,
  state         TEXT   NOT NULL CHECK (state IN ('queued', 'at_worker', 'handed_off', 'admitted',
                                                  'replied', 'refused', 'expired')),
  reason        TEXT   CHECK (reason IN ('timed_out', 'generation_ended', 'undeliverable', 'channel_unavailable',
                                            'attachment_unavailable')),
  reply         TEXT,
  delivered_via TEXT   CHECK (delivered_via IN ('codex_queue', 'claude_socket', 'claude_hook', 'tmux_keys')),
  updated_at    BIGINT NOT NULL,
  read_at       BIGINT,                              -- when the owner read a message of the inbox; NULL while unread
  schedule_id   TEXT   REFERENCES schedules (id) ON DELETE SET NULL, -- the schedule that sent it (from_kind 'owner')
  request_id    TEXT,                                -- migration 0015; the owner request it carries, answers or settles; no foreign key
  notice_kind TEXT NOT NULL DEFAULT '', -- migration 0042; acknowledgement or input_waiting for console notices, empty otherwise
  about_lane_id TEXT   REFERENCES sessions (lane_id) ON DELETE SET NULL, -- migration 0042; the session a notice of the console to the owner is about
  digest_class  TEXT,                               -- migration 0057; the Digest class of a message held for a coordinator; NULL for every other
  digest_id     TEXT,                               -- migration 0057; the message whose delivery carried a held one; NULL while held; no foreign key
  UNIQUE (from_kind, from_id, sender_seq, to_lane_id)
);
CREATE INDEX messages_loop_guard   ON messages (from_id, to_lane_id, created_at);
CREATE INDEX messages_open         ON messages (to_lane_id, state) WHERE state IN ('queued', 'at_worker', 'handed_off');
CREATE INDEX messages_thread       ON messages (thread_id, created_at);
CREATE INDEX messages_inbox        ON messages (created_at) WHERE to_lane_id IS NULL;
CREATE INDEX messages_unread       ON messages (created_at) WHERE to_lane_id IS NULL AND read_at IS NULL;
CREATE INDEX messages_from_session ON messages (from_id, created_at) WHERE from_kind = 'session';
CREATE INDEX messages_to_lane      ON messages (to_lane_id, created_at);
CREATE INDEX messages_about        ON messages (about_lane_id) WHERE about_lane_id IS NOT NULL;
CREATE INDEX messages_digest_held  ON messages (to_lane_id, created_at) WHERE digest_class IS NOT NULL AND digest_id IS NULL;
CREATE INDEX messages_digest_carrier ON messages (digest_id) WHERE digest_id IS NOT NULL;
```

State moves follow RopeShift's `moves` table, with one addition: `queued` to `at_worker` or `expired`; `at_worker` to `handed_off`, `admitted`, `replied`, `refused` or `expired`; `handed_off` to `admitted`, `replied`, `refused` or `expired`; `admitted` to `replied`; `expired` to `admitted` or `replied`. `at_worker` to `refused` is the addition: `atcd` takes a message before it tries a route, so a session that no route reaches must be able to end it ([messaging.md](./messaging.md#lifecycle)). The kinds are reduced from RopeShift's six to the proposal's three. `stale_at` defaults to 10 minutes and `expires_at` to 24 hours after `created_at`, as the messaging spec sets. The guards (20 messages per sender per target in 10 minutes, and the project and broadcast limits) are the messaging spec's; `messages_loop_guard` serves them.

Rules the store adds:

- `sender_seq` is the console's: the sender's largest plus one (`NextSenderSeq`), taken in the transaction that stores the message, which holds the events lock like every write.
- A message is stored once. A retry with the same `id`, or with the same sender, `sender_seq` and recipient lane, returns the stored row and writes nothing. A project broadcast shares a `broadcast_id` and gives every recipient its own `id`; a retry with the same `sender_seq` returns the same rows. `MessagesByBroadcast` reads a broadcast's rows by `broadcast_id`, oldest first; the retry check of every send that names an `id` reads it, and so do the owner's broadcast routes.
- An owner broadcast stores its rows in one transaction with one `sender_seq` (`NextSenderSeq`), the request's `id` as `broadcast_id`, `from_kind` `owner`, a row per recipient lane at its current generation with its own `id` and thread, and `message.broadcast_sent` ([messaging.md](./messaging.md#storage-and-audit)). The owner's broadcast rate reads the newest 31 `message.broadcast_sent` events on `events_type`; a session's `project:` broadcasts keep `CountBroadcasts`. A `project:` message that the owner sends through a machine's route writes the same event with its rows, so the owner's one budget of broadcasts counts it ([messaging.md](./messaging.md#why-browser-only)). `BroadcastBodies` reads a broadcast's body from the rows that remain, since retention can delete some of them and keep others.
- A session's conversation with the owner (`ConversationPage`) is the union of its owner messages (`from_kind` `owner`, `to_lane_id` the lane, on `messages_to_lane`) and its messages to the inbox (`from_kind` `session`, `from_id` the lane, `to_lane_id` NULL, on `messages_from_session`), newest first by `created_at` then `id`, with the inbox's cursor.
- A message with `reply_to` takes its parent's `thread_id`, and moves the parent to `replied` with the body as the parent's `reply` when the moves above allow it; a parent still `queued` stays where it is.
- A message of `from_kind` `system` (id `console`) is a notice of the console, to a session or to the owner ([messaging.md](./messaging.md#guards)). A notice to the owner names the session it is about in `about_lane_id`, or none; that column decides where the owner's reply goes, and a session that is deleted leaves the notice about none. A reply to a notice goes where [messaging.md](./messaging.md#replies-to-notices-of-the-console) says.
- A message to the owner has no lane and starts `admitted`, because the inbox takes it at once; it never expires, and the owner moves it to `replied` by answering it or by closing it without a reply. A session's reply to the console (address `console`) has no lane either, starts `admitted` and never expires, and is no message of the inbox: every read of the inbox, its counts and `MarkInboxRead` keep `address = 'owner'`. A message to a lane starts `queued` and bumps the lane's machine `desired_rev`.
- A message of the inbox awaits the owner while a session sent it, it is `admitted`, and it is neither the request of a pending approval, which only the approval's decision answers (`PendingApprovals`), nor the message of an open [owner request](./owner-requests.md), which only an answer on the Approvals page closes (an `admitted` message with a `request_id`: the console moves it to `replied` when the request closes, so the row alone tells, with no read of `owner_requests`). `MarkInbox` closes awaiting messages without a reply, as `answered` (the owner answered elsewhere, such as in the session's terminal) or `dismissed` (no answer needed): each moves to `replied` with no `reply`, and writes `message.changed` and `message.marked_answered` or `message.dismissed`, with the owner as actor. A message already `replied`, however it got there, is left as it is and nothing is written; one that does not await the owner is skipped. `InboxResolutions` reads which of the two events closed each message, an index scan of `events_subject` per message, so the schema has no column for it; events outlive messages ([Retention](#retention)), so the label lasts as long as the message.
- The owner's one answer to several messages of the inbox is a reply to the newest of them, and moves each of the others to `replied` with the same text in the same transaction (`SettleReplied`), as a reply moves its parent. It refuses a pending approval's request and an open owner request's message, as a mark skips them.
- A repeated move to the state a message is already in changes nothing, so a repeated `message.report` is safe. So does a report of a step the message has passed on its way to an answer (`queued`, `at_worker`, `handed_off`, `admitted`, `replied`, in that order; `MessagePassed`): a recipient that answers at once can have its reply stored before its machine reports the message `admitted`. Any other move outside the table is refused.
- A message that times out moves to `expired` with reason `timed_out`. When a lane ends, its open messages are settled with reason `generation_ended`: `queued` and `at_worker` messages expire and `handed_off` ones are refused. A new generation does the same for messages addressed to an older generation.
- `message.changed` carries the row except `body` and `reply`, on creation and on every move.
- Desired state offers the messages that are `queued` or `at_worker` (`DesiredMessages`), except the queued ones that a kill switch holds (the sender is a coordinator or worker of a paused project, or a coordinator while hands-off is on) and the ones past the project's 300 messages in the last hour; the move of a message that was held back, or the end of the switch, raises the machine's `desired_rev`.
- `read_at` is the owner's: a message of the inbox is created unread, and `MarkInboxRead` sets it (by ID, or for every unread one). It changes no state and writes no event. The inbox and the threads filter by project, by session and by unread (`MessageFilter`) and page newest first with a cursor of the last item's time and ID (`ListInboxFiltered`, `ListThreadsFiltered`); `messages_unread`, `messages_from_session` and `messages_to_lane` serve the filters.

### Attachments

Attachment migration 0027 adds nullable `source_path` for the absolute path of an uploaded file on the sender machine. Broadcast copies retain it. Only owner views expose this field; delivery metadata omits it.

The files of messages ([messaging.md](./messaging.md#attachments)). A row says what a file is; its bytes are a file of the console's data directory (`$ATC_TOWER_DATA_DIR/attachments/<id>`, mode 0600 in a 0700 directory), never a column, so the database stays small and its backups with it.

```sql
CREATE TABLE attachments (
  id               TEXT   PRIMARY KEY,               -- ULID; the name of the file
  message_id       TEXT   REFERENCES messages (id) ON DELETE CASCADE, -- NULL while the upload waits for its send
  request_id       TEXT   REFERENCES owner_requests (id) ON DELETE CASCADE, -- migration 0015; a request's own files
  delivery_id      TEXT   REFERENCES file_deliveries (id) ON DELETE CASCADE, -- migration 0022; a file delivery's files
  source_path      TEXT,                            -- migration 0027; absolute path on sender, owner-only
  filename         TEXT   NOT NULL CHECK (octet_length(filename) BETWEEN 1 AND 128), -- sanitized
  media_type       TEXT   NOT NULL CHECK (media_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif',
                                                          'image/heic', 'text/plain', 'application/pdf',
                                                          'text/markdown', 'text/html')), -- sniffed; the last two: migration 0015
  size_bytes       BIGINT NOT NULL CHECK (size_bytes BETWEEN 1 AND 10485760),
  sha256           TEXT   NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  uploaded_by_kind TEXT   NOT NULL CHECK (uploaded_by_kind IN ('session', 'owner')),
  uploaded_by_id   TEXT   NOT NULL,                  -- the lane, or the owner's login
  created_at       BIGINT NOT NULL,
  expires_at       BIGINT NOT NULL
);
CREATE INDEX attachments_message ON attachments (message_id);
CREATE INDEX attachments_expiry  ON attachments (expires_at);
CREATE INDEX attachments_delivery ON attachments (delivery_id) WHERE delivery_id IS NOT NULL; -- migration 0022
```

Rules the store adds:

- An upload is stored with no message and expires 1 hour after `created_at` (`CreateAttachment`).
- An ask claims its uploads for the request (`request_id`) and copies them to the request's messages, every row expiring 7 days after the request's `expires_at` ([owner-requests.md](./owner-requests.md#files)). A row with a `request_id` and no `message_id` is the request's own, which the Approvals page shows.
- A send attaches uploads of its own sender that have no message and have not expired, in the transaction that stores the message, and moves `expires_at` to 7 days after `created_at` (`AttachToMessage`); any other ID refuses the whole send. The other rows of a project broadcast get copies with new IDs (`CopyAttachments`).
- A file delivery claims its uploads (`delivery_id`) in the transaction that stores it, under the rule of a send (uploads of the owner with no message, request or delivery, not expired), and moves `expires_at` to 7 days after `created_at` ([File deliveries](#file-deliveries)).
- A machine reads an attachment only when its message is to a lane of the machine, or its file delivery is to a session or a terminal of the machine (`MachineAttachment`).
- The sweep deletes the rows whose `expires_at` has passed, at most 5,000 a statement, and their files (`DeleteExpiredAttachments`). A message that is deleted takes its rows with it, and the sweep deletes their files as files with no row.

## Events

The event log is append-only and holds RopeShift's envelope: `{rev, id, type, actor{kind,id}, subject{kind,id}, data}` plus times and an optional trace parent. API responses render it in that nested shape.

```sql
CREATE TABLE events (
  rev               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  id                TEXT   NOT NULL UNIQUE,          -- ULID; atcd assigns it for uploaded events
  type              TEXT   NOT NULL,
  actor_kind        TEXT   NOT NULL CHECK (actor_kind IN ('owner', 'machine', 'session', 'system')),
  actor_id          TEXT   NOT NULL,
  subject_kind      TEXT   NOT NULL CHECK (subject_kind IN ('machine', 'session', 'project', 'message',
                                                            'approval', 'join_grant', 'console',
                                                            'terminal', 'schedule', 'request')),
  subject_id        TEXT   NOT NULL,
  data              JSONB  NOT NULL DEFAULT '{}',
  occurred_at BIGINT, recorded_at BIGINT NOT NULL, traceparent TEXT,
  source_machine_id TEXT, source_seq BIGINT,
  UNIQUE (source_machine_id, source_seq)
);
CREATE INDEX events_subject  ON events (subject_kind, subject_id, rev);
CREATE INDEX events_type     ON events (type, rev);
CREATE INDEX events_recorded ON events USING brin (recorded_at);

CREATE FUNCTION events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'events are append-only'; END $$;
CREATE TRIGGER events_no_update BEFORE UPDATE ON events
  FOR EACH ROW EXECUTE FUNCTION events_append_only();
```

RopeShift's actor kinds map as `member` to `owner`, `worker` to `machine`, `lane` to `session`, and `system` to `system`. `orchestrator` and `delegate` are left out; a coordinator acts as a `session`.

An uploaded event is stored once: a second event with the same `id`, or the same `(source_machine_id, source_seq)`, is not stored, and the store reports it as already stored. `machines.events_high_water` only moves up. `AppendEvent` takes the ordering lock itself; a caller that groups several writes uses `Store.InTx`, so the writes and their events commit or roll back together. A refused statement aborts a Postgres transaction, so a caller that applies many independent changes in one transaction, as the upload of a batch does, wraps each in `Tx.Try`, which runs it in a savepoint: its writes and events roll back alone and the transaction goes on. `Try` takes the ordering lock before it opens the savepoint, because a lock acquired inside a savepoint is released when the savepoint rolls back.

### Event ordering

Readers, such as the browser's live stream, tail the log by `rev`. With concurrent Postgres transactions, a lower `rev` can commit after a higher one and a tailing reader would skip it. To prevent that, every transaction that appends an event first takes `pg_advisory_xact_lock(hashtextextended('lab_console.events', 0))`, so events commit in `rev` order. RopeShift's SQLite store gets this from its single writer, and so does this store on SQLite: its write transactions run one at a time ([Storage](#storage)), so the lock is not taken there. `internal/store` takes the lock as the first statement of every write transaction, whether or not the transaction appends an event by the end: the write transactions then queue in one order, and two of them never wait for each other's rows. (With the lock taken at the first append, a transaction that had locked a session and then waited for the lock could deadlock with one that held the lock and wanted the session, and the machine's row has the same problem. A test of the store reproduces it.)

## Usage snapshots

Usage comes in three kinds of table: cumulative counters per session generation, per-minute rollups for charts, and subscription window use per subscription. Retained history lives in UTC `usage_slot` rows; older daily tables are immutable legacy history. The console draws every chart from these tables, and no external system holds usage history.

```sql
CREATE TABLE session_usage (
  subscription_id TEXT REFERENCES subscriptions(id),
  lane_id               TEXT    NOT NULL REFERENCES sessions (lane_id) ON DELETE CASCADE,
  generation            INT     NOT NULL,
  taken_at              BIGINT  NOT NULL,
  provider TEXT NOT NULL, machine_id TEXT NOT NULL, project_id TEXT, model TEXT,
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  reasoning_tokens BIGINT NOT NULL DEFAULT 0, context_tokens BIGINT, cost_usd NUMERIC(12, 6),
  context_used_tokens BIGINT, context_window_tokens BIGINT CHECK (context_window_tokens > 0), -- migration 0003; NULL while unknown
  context_pct NUMERIC(5, 2) CHECK (context_pct BETWEEN 0 AND 100),
  source                TEXT    NOT NULL CHECK (source IN ('transcript', 'otel', 'ccusage')),
  PRIMARY KEY (lane_id, generation, taken_at)
);
CREATE INDEX session_usage_project ON session_usage (project_id, taken_at);

CREATE TABLE provider_windows (
  subscription_id TEXT REFERENCES subscriptions(id),
  provider       TEXT          NOT NULL CHECK (provider IN ('claude', 'codex')),
  window_name    TEXT          NOT NULL CHECK (window_name ~ '^[a-z0-9_]{1,32}$'), -- 'five_hour', 'weekly'
  observed_at    BIGINT        NOT NULL,
  machine_id     TEXT          NOT NULL,
  used_pct       NUMERIC(5, 2) NOT NULL CHECK (used_pct BETWEEN 0 AND 100),
  resets_at BIGINT, window_minutes INT, plan_type TEXT,
  source         TEXT          NOT NULL CHECK (source IN ('statusline', 'codex_token_count')),
  PRIMARY KEY (provider, window_name, observed_at, machine_id)
);
CREATE INDEX provider_windows_latest ON provider_windows (provider, window_name, observed_at DESC);
CREATE INDEX provider_windows_unattributed ON provider_windows (machine_id, provider, window_name, observed_at)
  WHERE subscription_id IS NULL;                     -- migration 0052
```

Counters are cumulative within a generation. `atcd` uploads a `usage.session` event for a generation at most once every 60 seconds while its counters change, and once when the generation ends; the console writes one `session_usage` row per event. The console writes at most one `provider_windows` row per minute per `(provider, window_name, machine_id, subscription_id)`, as the [metrics spec](./metrics.md) requires. A reading within 60 seconds of a stored row of the same key, before or after it, replaces that row when it is newer than every such row, and is dropped otherwise (it replaces only the newest such row: a subscription merge can leave two rows of one key less than a minute apart, and moving both would collide on the primary key): `atcd` holds a changed reading until a minute after its last report but stamps it with its observed time, so two readings can arrive less than a minute apart, and the newer one must become the current window. A reading of the same instant as a stored row is dropped. Each machine has its own provider logins, so the current window is the newest row per `(provider, window_name, machine_id, subscription_id)`; the console shows it as stale when `observed_at` is older than 15 minutes. The current windows of each machine ([metrics.md](./metrics.md#subscription-detection-and-assignment)) never rank the history, which keeps 400 days: the console lists the groups of readings that apply, each account a machine is on and each machine on no account of a provider, then for each group seeks its window names one at a time and the newest reading of each, through `provider_windows_subscription` for an account and `provider_windows_unattributed` for a machine. Of readings of a group observed at the same instant, the one of the lowest machine ID counts.

Per-minute rollups feed the console's charts. `atcd` aggregates the CLIs' telemetry into one `usage.minute` event per session, model and minute ([metrics spec](./metrics.md#rollups)), and the console adds each event to its row without storing the event in `events`.

```sql
CREATE TABLE usage_minute (
  subscription_id TEXT REFERENCES subscriptions(id),
  subscription_bucket TEXT NOT NULL DEFAULT '',
  machine_id            TEXT    NOT NULL,
  provider              TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  provider_session_id   TEXT    NOT NULL DEFAULT '',     -- '' for points that no session ID could label
  model                 TEXT    NOT NULL DEFAULT 'unknown',
  minute_at             BIGINT  NOT NULL CHECK (minute_at % 60000 = 0), -- start of the UTC minute
  lane_id               TEXT    REFERENCES sessions (lane_id) ON DELETE SET NULL, -- NULL when unattributed
  generation            INT,
  project_id            TEXT,
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  reasoning_tokens BIGINT NOT NULL DEFAULT 0,
  cost_usd              NUMERIC(12, 6),                  -- API-equivalent estimate; NULL when unknown
  active_ms             BIGINT  NOT NULL DEFAULT 0,
  request_count         INT     NOT NULL DEFAULT 0,
  error_count           INT     NOT NULL DEFAULT 0,
  detail                JSONB   NOT NULL DEFAULT '{}',   -- provider counters: lines, commits, edit decisions, tool calls, duration sums
  PRIMARY KEY (machine_id, provider, provider_session_id, model, minute_at, subscription_bucket)
);
CREATE INDEX usage_minute_lane     ON usage_minute (lane_id, minute_at) WHERE lane_id IS NOT NULL;
CREATE INDEX usage_minute_project  ON usage_minute (project_id, minute_at);
CREATE INDEX usage_minute_machine  ON usage_minute (machine_id, minute_at);
CREATE INDEX usage_minute_provider ON usage_minute (provider, minute_at);
```

`usage_minute.project_id` holds the project's label as `atcd` sends it: the registry slug, or another name that [project resolution](./metrics.md#project-resolution) gave, and NULL for a session no rule placed (`unassigned` in a chart). It is not a `projects.id`, and the table has no foreign key to it; a rollup that names none takes the slug of its session's project.

The console applies a `usage.minute` event with an upsert that adds every counter to the existing row, and adds `cost_usd` only when either side is not null. It sums the numbers in `detail` key by key, nested objects included, and an event that carries a lane fills in a row that had none. The upload's `seq` rule makes this safe: an event already processed is skipped. An event that carries `dropped` ([metrics spec](./metrics.md#buffering-when-the-console-is-unreachable)) changes no row; the console stores it in `events`, with the machine as its subject, so charts can draw the gap. `detail` holds the keys the [console charts](./metrics.md#console-charts) read, for example `lines_added`, `lines_removed`, `commits`, `pull_requests`, `edit_accepted`, `edit_rejected`, `tool_calls`, `errors_by_status`, and `request_ms_sum`.

The ccusage backfill that the [metrics spec](./metrics.md#backfill-with-ccusage) defines lands in two more tables, upserted by their keys so reruns are safe. `usage_daily` holds one row per machine, provider, day, model and source; `usage_session` holds one row per provider session. Before U2 the console wrote `rollup` rows here. U2 compares ccusage with display-day sums of UTC slots, while retaining older original-zone daily history. Retention is in the table below: both tables are kept.

```sql
CREATE TABLE usage_daily (
  machine_id            TEXT    NOT NULL,
  provider              TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  day                   DATE    NOT NULL,
  model                 TEXT    NOT NULL,
  source                TEXT    NOT NULL CHECK (source IN ('ccusage', 'rollup')),
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  cost_estimate_usd NUMERIC(12, 6), ccusage_version TEXT, updated_at BIGINT NOT NULL,
  PRIMARY KEY (machine_id, provider, day, model, source),
  CHECK ((source = 'ccusage') = (ccusage_version IS NOT NULL))
);

CREATE TABLE usage_session (
  machine_id            TEXT    NOT NULL,
  provider              TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  provider_session_id   TEXT    NOT NULL,
  first_at BIGINT, last_at BIGINT, models TEXT[] NOT NULL DEFAULT '{}',
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  cost_estimate_usd NUMERIC(12, 6), ccusage_version TEXT NOT NULL, updated_at BIGINT NOT NULL,
  PRIMARY KEY (machine_id, provider, provider_session_id)
);
```

`usage_daily_project` (release A4, migration `0017_usage_daily_project.sql`) holds the rollup's days per project, which `usage_daily` has no column for, for the project page's [stats panel](./metrics.md#stats-panels). U2 keeps this table as read-only legacy history before its fixed cutover; current project figures come from UTC slots. `project` is `usage_minute.project_id`, the project's label (its slug for a registry project); minute rows with none are left out. There is no `ccusage` source, because ccusage knows no project.

```sql
CREATE TABLE usage_daily_project (
  project               TEXT    NOT NULL,             -- usage_minute.project_id: the slug of a registry project
  day                   DATE    NOT NULL,             -- a day of the time_zone setting
  machine_id            TEXT    NOT NULL,
  provider              TEXT    NOT NULL CHECK (provider IN ('claude', 'codex')),
  input_tokens BIGINT NOT NULL DEFAULT 0, output_tokens BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens BIGINT NOT NULL DEFAULT 0, cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
  cost_usd              NUMERIC(12, 6),               -- API-equivalent estimate; NULL when no minute had one
  updated_at            BIGINT  NOT NULL,             -- the rollup run's clock
  PRIMARY KEY (project, day, machine_id, provider)
);
```

The key leads with `project` and `day`, so the stats panel's read of one project's days is a range of the primary key, and no other index exists.

## Pending commands

A pending command is a coordinator's `atc_command` with `when_idle`, waiting for its worker's prompt ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Commands when idle"). A lane has at most one.

```sql
CREATE TABLE pending_commands (
  lane_id            TEXT   PRIMARY KEY REFERENCES sessions (lane_id) ON DELETE CASCADE,
  id                 TEXT   NOT NULL UNIQUE,         -- ULID: the command_id of the answer and the events
  generation         INT    NOT NULL,                -- the worker's generation when it was queued
  command            TEXT   NOT NULL CHECK (command IN ('/compact', '/clear', '/new')),
  text               TEXT   NOT NULL,                -- what atcd types: the command and its instructions
  instructions_bytes INT    NOT NULL,
  queued_by_lane_id  TEXT   NOT NULL,                -- the coordinator
  queued_at          BIGINT NOT NULL,
  expires_at         BIGINT NOT NULL
);
```

A row is written when the command is queued (replacing the lane's earlier one) and deleted when `atcd` reports it typed, when it expires, when its worker ends or moves to another generation, or when its session's role changes (adoption or release, in the same transaction); nothing updates it. The console is its only writer, so the coordinators module reads it once at start and keeps the expiries in memory, reading it again only when the timer of the earliest expiry fires: a waiting command costs no read and no write. The text lives only while the command waits: the events keep the size of the instructions, never their text.

## Coordinator self commands

A coordinator's command for itself waits in `self_commands`, separately from `pending_commands`, because the console types it rather than the daemon. Migration 0048 creates this table on SQLite and Postgres:

```sql
CREATE TABLE self_commands (
  lane_id            TEXT PRIMARY KEY REFERENCES sessions (lane_id) ON DELETE CASCADE,
  generation         INT NOT NULL,
  command            TEXT NOT NULL CHECK (command IN ('/compact', '/rename')),
  text               TEXT NOT NULL,
  instructions_bytes INT NOT NULL,
  requested_at       BIGINT NOT NULL,
  actor_kind         TEXT NOT NULL,
  actor_id           TEXT NOT NULL
);
```

One row per lane survives console shutdown. Queueing replaces it atomically, returning the previous command; identical text in the same generation retains the first `requested_at`. The console reads rows each tick and types them at an idle prompt. A conditional delete matching the lane, generation, request time and text preserves newer replacements. Ended lanes and changed generations are dropped silently; an untyped command past its one-hour TTL is dropped with a notice to the coordinator. Text is retained only while waiting; command events retain instruction sizes, never their text.

## Approvals

An approval holds one launch a coordinator proposed under the `supervised` autonomy level, until you decide it.

```sql
CREATE TABLE approvals (
  id                   TEXT   PRIMARY KEY,
  project_id           TEXT   NOT NULL REFERENCES projects (id),
  kind                 TEXT   NOT NULL CHECK (kind IN ('launch', 'relaunch')), -- relaunch: migration 0014
  requested_by_lane_id TEXT   REFERENCES sessions (lane_id) ON DELETE SET NULL,
  launch_id            TEXT   NOT NULL UNIQUE,       -- becomes sessions.launch_id on approval
  request              JSONB  NOT NULL,              -- the atc_launch arguments as sent, or the atc_relaunch request
  state                TEXT   NOT NULL CHECK (state IN ('pending', 'approved', 'denied', 'expired', 'canceled')),
  decided_by TEXT, decided_at BIGINT, note TEXT,
  created_at           BIGINT NOT NULL,
  expires_at           BIGINT NOT NULL,              -- created_at + 2 hours
  resulting_lane_id    TEXT,
  noticed_at           BIGINT                        -- migration 0062: when the coordinator was told how it ended; NULL while the notice is owed
);
CREATE INDEX approvals_pending ON approvals (project_id, created_at) WHERE state = 'pending';
```

An approval has a message in the owner's inbox, with the approval's ID, only while the `approvals_in_inbox` setting is on, so `noticed_at`, not that message, marks the notice of its end as owed: the coordinators module tells the coordinator and sets it for each approval that is no longer `pending` and has none. Migration `0062_approval_noticed.sql` adds the column (nullable, no default, in both dialects) and sets it for every approval that is not pending and whose inbox message does not wait, so no notice is sent twice after the upgrade.

Approving creates the `sessions` row in state `pending` with the approval's `launch_id`, in the same transaction. A `relaunch` approval (a coordinator's `atc_relaunch` at `supervised`) instead starts the next generation of the lane its request names, with the approval's `launch_id` as the generation's, and `resulting_lane_id` is that lane; when the lane is live or past the request's generation at the decision, the approval moves to `canceled` with the reason `lane_changed`. Pausing or archiving a project, setting it to `manual`, or the global hands-off switch moves its pending approvals to `canceled`. A pending approval past `expires_at` moves to `expired` in the next retention run, or when the owner tries to decide it. Only the owner's decision sets `decided_at`, so a canceled or expired approval keeps it empty and retention counts from `expires_at`. The coordinators module also expires pending approvals every 5 seconds, and, with `approvals_in_inbox` on, writes the approval's request to the owner's inbox as a message with the approval's own ID, which it answers (`replied`) when the approval is settled ([coordinators.md](./coordinators.md#how-the-console-applies-this)).

## Launch queue

Migration 0025 adds `launch_queue` on SQLite and Postgres. Its columns are `id` (ULID primary key), `launch_id` (unique), `project_id` (project foreign key), `machine_id` (nullable machine foreign key, reserved for a later any-machine mode), `request` (JSON, validated launch including prompts, bounded by launch limits), `requested_by_kind`, `requested_by_id` (original actor, no lane foreign key so ended launchers survive), `approval_id` (nullable), `created_at`, `expires_at`, `state` (`queued`, `started`, `expired`, `canceled`, `failed`), `lane_id` (nullable started lane), `last_reasons` (JSON code/message array), `last_checked_at` (nullable), and `ended_at` (nullable). Foreign keys to machines restrict deletion; revocation remains a permanent launch refusal. Project deletion cascades; normal removal archives it and queued launches fail on recheck.

Partial indexes on `(created_at, id)`, `(machine_id, created_at, id)`, and `(project_id, created_at, id)` where state is queued serve the runner and filtered lists. Every insertion and terminal transition writes its event in the same transaction, without prompts in events. Queue state changes and notices are transactional; starting an approved entry also fills its approval's `resulting_lane_id` in that transaction. The existing database-copy operation includes the table after its parents. Active rows are bounded at 50 overall and 20 per project; retained terminal rows are audit data.

`launch.queued` has actor the launcher, subject the project, and data `queue_id`, `launch_id`, `machine_id`, `expires_at`, `reasons`. `launch.dequeued` has actor system (or the canceler), subject the project, and data `queue_id`, `reason` (`started`, `expired`, `canceled`, `failed`), `lane_id` when started, and `reasons` (a JSON code/message array, never a base64 string).

## Owner requests

An owner request is a question a session asked, with its options, waiting on a coordinator or the owner until it is answered, expires or is canceled ([owner-requests.md](./owner-requests.md)). The table, its indexes and the rules of its moves are in [owner-requests.md](./owner-requests.md#data); migration `0015_owner_requests.sql` creates it, and `0023_request_item.sql` adds `item`, the tracker item a request is about.

- Every move is a conditional update on the open states, so the first of two answers wins and an expiry after an answer changes nothing.
- The console escalates the requests waiting on a coordinator in the transaction that ends a generation of its lane or changes the project's coordinator, and cancels a lane's open requests in the transaction that ends the lane; each is one update that writes only when such a request exists.
- Pausing, archiving, `manual` and hands-off change no request (unlike `approvals`).

## Terminals

A machine terminal is the owner's shell on a machine, in a tmux session on the console's socket ([terminal.md](./terminal.md#machine-terminals)). It is not a session, and nothing that reads `sessions` reads this table.

```sql
CREATE TABLE terminals (
  id                 TEXT    PRIMARY KEY,                       -- ULID
  machine_id         TEXT    NOT NULL REFERENCES machines (id),
  state              TEXT    NOT NULL CHECK (state IN ('pending', 'open', 'closed')),
  cwd                TEXT,                                      -- asked for; NULL is the home directory
  shell              TEXT,                                      -- reported by atcd
  tmux_target        TEXT,                                      -- term-<id>:<window_id>.<pane_id>
  pid                INT,
  process_started_at BIGINT,
  requested_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, opened_at BIGINT,
  close_requested_at BIGINT, closed_at BIGINT,
  close_reason       TEXT    CHECK (close_reason IN ('closed', 'exited', 'idle', 'open_failed', 'open_expired',
                                                     'process_gone', 'machine_revoked')),
  stray              BOOLEAN NOT NULL DEFAULT false,            -- opened after the console closed it: atcd must close it
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL
);
CREATE INDEX terminals_machine_live ON terminals (machine_id) WHERE state <> 'closed' OR stray;
CREATE INDEX terminals_closed       ON terminals (closed_at) WHERE state = 'closed';
```

How the store moves terminals:

- `pending` to `open` on `terminal.opened`, which sets `pid`, `process_started_at`, `tmux_target`, `shell`, `cwd` and `opened_at`; a repeat for an open terminal with the same process changes nothing. `pending` or `open` to `closed` on `terminal.open_failed` (`open_failed`, or `open_expired` for that code) and `terminal.closed`, which set `closed_at` and `close_reason`. `closed` is final: a report for a closed terminal changes nothing and is not an error, with one exception. A `terminal.opened` for a terminal the console already closed (its open expired, or the owner closed it while `atcd` was opening it) sets `stray` and records the process, so desired state lists it in `terminal_closes` and no shell keeps running uncounted; `atcd`'s `terminal.closed` clears `stray` and keeps the first `close_reason`.
- Opening counts the machine's terminals that are not closed (`terminals_machine_live`, strays included) in the transaction that inserts, so two requests cannot pass the limit of 4 together.
- A close request of an open terminal sets `close_requested_at` once; a pending terminal closes at once.
- A pending terminal past `expires_at` is closed by a timer in the console's memory, set when the terminal is opened: the console is the only writer of pending terminals, so it knows each expiry without reading the table. At start it reads the pending terminals once (`terminals_machine_live`) and sets their timers. The timer's transaction writes `terminal.open_failed` with `open_expired` (actor `system`) and closes the row with `close_reason` `open_expired`, only if the row is still pending. Revoking a machine closes its terminals with `machine_revoked`.
- Every change of a terminal that desired state carries (a new pending one, a close request, a close) raises the machine's `desired_rev`.

## File deliveries

A file delivery is the owner's upload from the terminal page to a session's or a machine terminal's pane (release F4, [terminal.md](./terminal.md#files-from-the-browser)): its files are attachments (`attachments.delivery_id`), and `atcd` types their paths.

```sql
CREATE TABLE file_deliveries (
  id           TEXT   PRIMARY KEY,                               -- ULID, the browser's: a retry makes no second delivery
  machine_id   TEXT   NOT NULL REFERENCES machines (id),
  lane_id      TEXT   REFERENCES sessions (lane_id) ON DELETE CASCADE,
  generation   INT,                                              -- the lane's, when it was asked for
  terminal_id  TEXT   REFERENCES terminals (id) ON DELETE CASCADE,
  state        TEXT   NOT NULL CHECK (state IN ('pending', 'delivered', 'failed')),
  code         TEXT   CHECK (code IN ('expired', 'fetch_failed', 'no_pane', 'type_failed')),
  file_count   INT    NOT NULL CHECK (file_count BETWEEN 1 AND 5),
  total_bytes  BIGINT NOT NULL,
  requested_by TEXT   NOT NULL,                                  -- the owner's login
  created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, settled_at BIGINT,
  CHECK ((lane_id IS NULL) <> (terminal_id IS NULL)),
  CHECK ((state = 'failed') = (code IS NOT NULL))
);
CREATE INDEX file_deliveries_pending ON file_deliveries (machine_id) WHERE state = 'pending';
```

How the store moves deliveries:

- `CreateFileDelivery` stores a `pending` row with `expires_at` 2 minutes ahead, claims its attachments, writes `terminal.files_requested` and raises the machine's `desired_rev`, in one transaction. The same ID again answers the stored row when its target and files are the same, and `409 delivery_id_conflict` otherwise.
- Desired state reads the machine's pending rows that have not expired (`file_deliveries_pending`) with their files, and the pane of their session or terminal.
- `pending` to `delivered` on `terminal.files_delivered`, and to `failed` with its `code` on `terminal.files_failed`, setting `settled_at` and raising `desired_rev`; a settled row does not change again. A row left `pending` past `expires_at` is not written: it leaves desired state by its time, and a read says `expired`.
- Retention deletes a row 7 days after `created_at`, its attachment rows with it.

## Schedules

The owner's schedules ([schedules.md](./schedules.md)) and their runs.

```sql
CREATE TABLE schedules (
  id           TEXT    PRIMARY KEY,                -- ULID
  name         TEXT    NOT NULL UNIQUE,            -- the handle rules (1 to 64 characters), checked in Go
  cron         TEXT,                               -- exactly one of cron and run_at
  run_at       BIGINT,
  action       JSONB   NOT NULL,                   -- {"kind": "send"|"launch"|"coordinator"|"resume", ...}; machine, project, lane by ID;
                                                   -- a send's message kind is message_kind
  paused       BOOLEAN NOT NULL DEFAULT false,
  next_run_at  BIGINT,                             -- NULL: paused, or a once-schedule that ran
  last_run_at  BIGINT,
  last_outcome TEXT    CHECK (last_outcome IN ('done', 'skipped', 'failed')),
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  CHECK ((cron IS NULL) <> (run_at IS NULL))
);
CREATE INDEX schedules_next ON schedules (next_run_at) WHERE next_run_at IS NOT NULL;

CREATE TABLE schedule_runs (
  id          TEXT   PRIMARY KEY,                  -- ULID
  schedule_id TEXT   NOT NULL REFERENCES schedules (id) ON DELETE CASCADE,
  trigger     TEXT   NOT NULL CHECK (trigger IN ('schedule', 'manual')), -- manual: the owner's Run now
  due_at      BIGINT NOT NULL,                     -- the slot; for a manual run, when the owner asked
  fired_at    BIGINT NOT NULL,                     -- when the console handled it
  outcome     TEXT   NOT NULL CHECK (outcome IN ('done', 'skipped', 'failed')),
  reason      TEXT,                                -- skipped: missed, paused, hands_off, limit_reached, coordinator_running, lane_running;
                                                   -- failed: the action's error code
  detail      TEXT,
  lane_id     TEXT,                                -- what the run made, when it made it
  launch_id   TEXT,
  message_ids TEXT,                                -- a JSON array of message IDs
  UNIQUE (schedule_id, trigger, due_at)
);
CREATE INDEX schedule_runs_schedule ON schedule_runs (schedule_id, due_at DESC);
CREATE INDEX schedule_runs_fired    ON schedule_runs (fired_at);
```

Rules the store adds:

- `UNIQUE (schedule_id, trigger, due_at)` is the claim of a slot: the firing inserts the run first, and a conflict rolls the firing back, so a slot never runs twice. A manual run ([schedules.md](./schedules.md#run-now)) claims `(schedule, 'manual', the request's time)`, so it never meets a slot, and a second request in the same millisecond finds the first run and answers it.
- A firing locks the schedule's row and advances `next_run_at`, `last_run_at` and `last_outcome` in the transaction that claims its slots ([schedules.md](./schedules.md#firing)). Nothing else writes `next_run_at` but the owner's changes and a pause or resume (each computing it from the row it locks and the `time_zone` row it reads in its own transaction, [schedules.md](./schedules.md#firing)), and the schedules module's `console.SettingsHook` on a change of `time_zone`, inside the settings transaction ([Settings](#settings)).
- `action` holds the prompt or body as the owner wrote it; events record its size only. `lane_id`, `launch_id` and `message_ids` carry no foreign key, so a run outlives what it made.
- Archiving a project pauses the schedules whose action names it (a `resume` names the project of its lane), and revoking a machine pauses the `launch` and `resume` schedules on it, in the same transaction; retention deleting a session pauses the `resume` schedules that name it, in the statement's transaction.

## Subscriptions

Migration `0035_usage_subscriptions.sql` is additive on both engines. `subscriptions` stores a ULID `id`, `provider`, owner-editable `name`, optional `plan_type`, and `created_at`. `subscription_keys` maps `(provider, subscription_key)` digests to subscriptions, allowing several detection keys after a merge. `machine_subscriptions` holds `(machine_id, provider)`, nullable detected and override subscription IDs; override wins. `subscription_secrets` holds one random console HMAC secret, generated on first use, preserved by database copy and backups. It is never serialized outside authenticated desired state. The store initializes the subscription secret in the same transaction before accepting a first nonempty subscription key, whether from detection or usage attribution. An authenticated event upload may arrive before the machine first reads desired state; it must not make later desired-state reads fail. Existing keys with a missing secret still require restoring the backup; the console must never silently replace that secret. In that missing-secret state, an event upload carrying a nonempty key is refused as a whole, and the machine cannot advance its event stream until the backup is restored. This fail-closed behavior also applies to a previously unseen key.

Nullable `subscription_id` columns on `usage_minute`, `session_usage`, and `provider_windows` record attribution going forward. Existing rows remain null. A null `subscription_id` on a newer row is expected only for a machine with no detected or assigned login for the provider (signed out, an API key, metadata `atcd` cannot read), for a rollout reading older than the first detection of the current login, for a drop-file reading written after the run's first detection but older than a later change of login that the same `atcd` run saw ([metrics.md](./metrics.md#subscription-detection-and-assignment); any status line reading more than one minute older than the provider's first detection of the run is not sent while detection has a key, whether replayed or written while `atcd` was down and never sent, because the drop file names no login and attributing it would guess), and for a window reading or a session's counters that waited 5 minutes after `atcd` started with no detection, or were still waiting when `atcd` stopped before any; such rows show as "Unattributed" and are never counted toward a subscription. Launch ceilings, role ranking and `atc hosts` read them only for a machine on no subscription of that provider. Every `session_usage` row from transcripts that an `atcd` older than X78 sent is null too: its `usage.session` named no provider, so `atcd` could not tag it. Those rows are not backfilled. The only record of which login a machine had when is its `usage.subscription` events, and keying a row by the newest one before it would still guess: it would ignore an owner's override of that time, the rule above for readings older than a login's first detection, and the empty digests a Codex read used to report when it failed; and the spec never attributes a row after the fact. Nothing reads the column but a merge (subscription totals come from the minute rollups), the rows leave with `session_usage`'s 30-day retention, and a session still running gets an attributed row with its next counters. An immutable `subscription_bucket` extends the minute-row key so login or override changes in one minute do not combine subscriptions; merges move the attributed ID while retaining bucket provenance. SQLite copies the minute table and its indexes transactionally to extend the key, preserving all existing rows. `usage_subscription_daily` retains day and its epoch boundaries (`from_ms`, `to_ms`), machine, provider, subscription (empty for unattributed), project and lane (empty when unknown), total tokens, and API-equivalent estimate. Its key is `(machine_id, provider, day, subscription_id, project_id, lane_id)`. U2 retains these daily rows only as original-zone legacy history before its fixed cutover; current subscription summaries sum UTC slots without overlapping raw minutes. Distinct lane IDs count sessions across days. Legacy days use their original daily granularity; pre-migration daily usage remains unattributed and has no known session count. No account or organization identifier is stored; the account's email is (migration 0040). Usage insertion resolves a digest and the current manual override transactionally. A merge validates that providers match, moves rows and aliases to the target, updates machine assignments, and removes the source in one transaction. A split creates a new subscription and overrides one machine/provider for subsequent reports. Clearing an override restores detection. Subscription deletion is available only through merge.

The event `usage.subscription` is a machine fact with console subject and data `provider`, `subscription_key` (empty or 64 lowercase hex characters), optional `plan_type`, and optional `email`, accepted only with a non-empty `subscription_key` (3 to 254 bytes, one `@`, no space). Usage events also accept optional `subscription_key` and `plan_type`; the console never accepts account or organization identifiers. The plan belongs to the account, so the newest observation wins: migration `0061_subscription_plan_observed.sql` adds `subscriptions.plan_observed_at` (epoch ms, nullable), the `occurred_at` of the event whose plan the row holds. An event with a plan replaces `plan_type` and `plan_observed_at` only when its `occurred_at` is not older than the stored one (or the stored one is NULL, for a plan set before the migration); the console caps the observation at its own clock, so `occurred_at` is stored as min(`occurred_at`, now) and a machine whose clock runs ahead cannot pin the plan until real time catches up (the same idea as the 5-minutes-ahead rule for rollups in metrics.md); an older event leaves the plan alone, and an event without a plan never changes it. A machine that was offline while the account changed plan therefore cannot rewind it with its backlog. No existing usage is attributed merely because a machine is assigned later.

## UTC usage slots

U2 replaces daily rollup storage with `usage_slot` (migration `0043_usage_utc_slots.sql`, both backends). Each row covers a UTC 15-minute interval. Its key is `(machine_id, provider, provider_session_id, model, subscription_bucket, lane_id, generation, project_id, slot_at)`; unknown lane/project use the empty string and unknown generation uses zero. `slot_at` is epoch milliseconds, divisible by 900000. The attributed `subscription_id` remains nullable and mutable on merge; the immutable bucket preserves provenance. Session/project labels have no foreign keys: retained usage outlives deleted sessions. Slot range reads use indexes on `slot_at`, `(machine_id, slot_at)`, and `(project_id, slot_at)`. Migration `0044_usage_slot_indexes.sql` adds `usage_slot(subscription_id)` for merges, `(machine_id, provider, slot_at)` for indexed first-telemetry lookups, and `usage_minute(minute_at)` for bounded expiring-day repair and deletion. The row retains input, output, cache-read, cache-creation, reasoning, cost, active milliseconds, request and error counters; cost remains null when unknown. When a newly learned lane or project moves a minute's counters to its stored label, the old-label slot row is deleted once all its counters are zero; on SQLite, where cost is a float, a cost under half a micro-dollar (0.0000005) counts as zero so addition noise cannot leave a phantom empty row. `from_ms` and `to_ms` describe exact half-open coverage within the slot, including a partial first slot at migration.

The migration backfills within its own transaction using Go's time zone lookup (host data with embedded fallback), before recording version 0043. Neither backend needs a zone database, and readers cannot see a schema without its backfill. Repeating migration is idempotent through the version transaction. The version-specific Go backfill and its frozen SQL are part of migration 0043; later schema changes must not alter them or make them depend on a newer runtime projection. It records the original zone and fixed epoch cutover in `usage_slot_cutover` and reports the number of distinct legacy days retained. A fresh empty installation has no cutover row. ccusage-only dates do not select a cutover or create legacy coverage; machine-local dates ahead of the console must not block new telemetry. Existing minute retention removed whole original-zone days, so the cutover is the later of the original-zone start of the earliest minute’s day and the original-zone day start at migration time minus 30 days minus one millisecond. A stray older minute cannot move this boundary backward and hide daily history. With no minutes, the cutover follows the newest legacy day (or the migration's local day if later). All retained minutes from this boundary are backfilled exactly, including attribution and nullable cost; the oldest slot can have partial coverage if the original offset is not a quarter hour.

Before cutover, `usage_daily`, `usage_daily_project`, and `usage_subscription_daily` are read-only history. `usage_legacy_day` records their day, original IANA zone, and exact epoch bounds. In another display zone each legacy day is shown whole as its own labeled day, never split, merged, or silently re-binned. Old daily rows at or after cutover remain in the additive migration but are excluded from authoritative totals. Before a machine/provider’s first telemetry day, ccusage-only days remain available to charts, stats, and unattributed subscription totals. Rollups take precedence when both sources cover a day. ccusage remains an independent machine-local reconciliation source. Date filters select legacy day labels; instant ranges select a whole legacy day when its original coverage start lies in the range. No missing minutes or attribution are reconstructed.

Bulk demo and test-fixture ingestion aggregates each batch’s just-inserted stored minute rows into slot keys before upserts, preserving backend cost precision rather than summing unrounded client values; a duplicate raw key rolls back both kinds of row. Each accepted minute atomically adds its numeric counters to its UTC slot in the upload transaction. Slot labels follow the stored minute’s first-non-null coalescing rule; learning a label transfers that minute’s prior counters immediately, so retention does not change attribution. Upload sequence idempotency covers both writes. The nightly rollup repairs only UTC days about to expire, one day per transaction, using replacement upserts. Ingestion and repair share a day-specific lock on Postgres; repair never takes the global events lock. Already expired days are never rebuilt from incomplete minutes; older slots remain unchanged. A late event in expired raw history still adds its delta to the retained slot. A late event before the fixed migration cutover changes no historical daily total and is excluded from slot totals, because the day's exact reconstruction is unavailable. Such late events can appear in raw minute charts until they expire, so minute and retained totals can temporarily differ. Subscription instant ranges include only slots whose coverage starts within the range, at 15-minute resolution.

Slots are retained indefinitely, just as daily history was. Only raw minutes expire: the cutoff is UTC midnight at or before the instant strictly earlier than 30 days ago. Retention still runs at 03:30 in the current display zone. Changing `time_zone` freely changes display-day boundaries, today, daily totals, and the next retention firing; it never rewrites slot counters. Active cron schedules preserve their wall-clock expression by recomputing `next_run_at` in the settings transaction and waking the timer after commit. Once-schedules keep their stored instant; paused cron schedules use the current zone on resume.

Daily figures, the overview's today, subscription summaries, and machine/project stats sum slots at read time. Current IANA offsets of +05:30 and +05:45 and daylight-saving days align with quarter-hour slots; repeated hours count both UTC intervals and skipped hours add none. For historical offsets whose display-day boundary crosses a slot, the whole covered slot belongs to the display day containing `from_ms`; no fractional counters are invented. This is a 15-minute resolution limit. Legacy rows remain separately identified by zone and coverage even when a slot-derived display day has the same date.

Rollout changes stored-data interpretation despite the additive schema. Take a database backup and obtain the owner's approval before upgrading a homelab installation. Review the migration's legacy-day count and retain the backup for rollback; an older binary must not read a migrated database.

## Retention

A retention job inside `atc-tower` runs daily at 03:30 in the console's time zone (the `time_zone` setting, [Settings](#settings)), and deletes in statements of at most 5,000 rows until nothing is left to delete.

| Data | Kept for |
|---|---|
| `events` of type `usage.*` | 30 days after `recorded_at` |
| All other `events` | 180 days after `recorded_at` |
| `usage_minute` | 30 days, deleted in whole UTC days after counters are safely stored in `usage_slot` |
| `session_usage` | 30 days after `taken_at` |
| `provider_windows` | 400 days after `observed_at` |
| `usage_slot`, `usage_slot_cutover`, `usage_legacy_day`, `usage_daily`, `usage_daily_project`, `usage_session`, `usage_subscription_daily` | Kept |
| `messages` in a settled state (`admitted`, `replied`, `refused`, `expired`) | 90 days after `updated_at` |
| `attachments` and their files | 7 days after `created_at`, or 1 hour for an upload no send named; deleted by the messaging module's sweep every 10 minutes, not by this job |
| `sessions` in state `ended`, with their generations and remaining messages | 400 days after `ended_at` |
| `approvals` not `pending` | 180 days after `decided_at` or `expires_at` |
| `owner_requests` answered, expired or canceled | 180 days after `closed_at`; their files go 7 days after the request's `expires_at`, with the attachments' sweep |
| `terminals` closed | 30 days after `closed_at` |
| `file_deliveries` | 7 days after `created_at`, with their attachment rows; the attachments' sweep deletes the files |
| `schedule_runs` | 90 days after `fired_at`, and beyond the newest 1,000 of each schedule; a deleted schedule's runs go with it |
| `join_grants` used, revoked or expired | 30 days after the later of `used_at`, `revoked_at`, `expires_at` |
| `owner_sessions` | Deleted at `expires_at` |
| `machines` revoked | Kept, because sessions reference them |

Deleting old events is the only delete the log allows; the trigger blocks updates only.

`store.RunRetention` is the job: it expires pending approvals past `expires_at`, rolls usage up, and then deletes in the order of the table, each statement committing on its own so an interrupted run resumes. `store.NextRetentionRun(now, zone)` returns the next 03:30 in the zone, which the console uses to schedule it; the console takes the zone from its settings each time it schedules a run, and a change of `time_zone` wakes the scheduler so the next run moves at once. A run that fails is tried again an hour later, and every hour until one succeeds; only after a success does the console wait for the next 03:30, so a failed night still gets its deletes and, on SQLite, its backup, named for the day the retry succeeds. The job also keeps a few rows the table would otherwise cut:

- An ended session that another session still names in `coordinator_lane_id` stays until the session that names it is deleted.
- `admitted` counts as settled for messages, so the owner's inbox messages (which start `admitted`) go 90 days after their last change.
- A day "ends more than 30 days ago" when its end is strictly before the instant 30 days earlier; the raw-minute cutoff is a UTC midnight, independent of the display zone.

The job maintains UTC slots before deleting raw minutes, as [UTC usage slots](#utc-usage-slots) defines. Legacy daily rows are never rewritten. A valid display time zone changes freely; there is no counted-days lock.

## Database cost of settings and access

The console's database may share a Postgres server with other applications, so phase A of proposal 0001 adds no write to a hot path and no read to a request that did not read before. What each new read and write costs:

| What | Reads | Writes |
|---|---|---|
| Runtime settings | One `SELECT key, value FROM console_settings` at start (a handful of rows). Nothing after: requests, jobs and limit checks read the memory copy, except retention, which reads the current zone to schedule its next 03:30 run | Only an owner's change of a value (one upsert per changed key and one event, in one transaction), and the time zone settled once at start. Nothing when a value is unchanged |
| Settling the time zone | At start, only while `time_zone` has no row: a single existence check for legacy rollup rows (UTC slots do not select the pre-settings upgrade zone) | One upsert and one event, once in the life of an install |
| Changing the time zone | Only in a `PATCH` that names a new `time_zone`: no counted-days check; only value validation | The upsert, the hooks' own rows, and the event |
| Allowed machines at registration in `local` mode | None of its own | Only when a new machine registers with `allow_workers` true: one `UPDATE projects` of the projects whose list is empty or names only revoked machines, and an event per project changed |
| `machines.worker_cap` | None of its own: the column comes with the machine rows the limit check, `atc_hosts` and the machine views read already | Only the owner's change, one `UPDATE` and one event, and none when the value is unchanged |
| `new_machines_run_workers` | None: registration reads the memory copy | None: registration already inserts the machine row, and only its value changes |
| `unread_badge` | One `count(*)` of the inbox's unread messages (`CountInboxBadge`, which leaves the console's notices out while `notices_in_inbox` is off, over the partial index `messages_unread`) per Web Push attempt, just before it sends, while the setting is on; the setting itself comes from the memory copy, in the push worker and the settings answer alike | Only the owner's change |
| `notification_actions` | Per Web Push attempt whose batch is one approval or request: the setting from the memory copy, and for a request one read of its row; per answer with `source: "notification"`, the memory copy | Only the owner's change |
| `show_project_spend` | None: the Projects list reads it with `GET /v1/settings`, from memory | None |
| `default_coordinator_machine` | One machine read when a coordinator starts without a machine of its own, which the start did already | Only the owner's change |
| `auto_placement` | Per placed launch: the machine rows (one read), the current subscription windows for a coordinator, and per allowed machine one count of its cap-counted live sessions and the launch's own validation, which an explicit launch does once; the setting itself from the memory copy | Only the owner's change |
| `command_wait_notice_minutes` | One settings read when the pending commands are loaded at start and one after a change of it; then none: the module keeps the bound, and each command's last `session.command_waiting` reason, in memory. Two session reads when a notice is due | Only the owner's change, and one notice per command that waits past the bound |
| Tracker and memory columns, `brief_template` | None of their own: they come with the project row that launches, the brief and `atc_project` read already | Only the owner's edits of a project |
| `sessions.issue_ref` | None: a rename | None: a rename |
| The access provider and the Host check | None: in memory | None |
| Usage ingestion and retention | Slot-range reads for display-day sums; the nightly job reads only expiring UTC-day minutes | A slot upsert in each minute upload transaction; the nightly job upserts one expiring UTC day per transaction before raw deletion |

Nothing here adds a periodic job, a `LISTEN`, a lock or a second writer.

## Database cost of the stats panels

Release A4's [stats panels](./metrics.md#stats-panels) only read, except for one statement the nightly job adds. The queries are listed with their indexes in [metrics.md](./metrics.md#queries).

| What | Reads | Writes |
|---|---|---|
| The machine page's panel | Nothing while it is out of view. Then one run of 7 or 8 index-bound queries when it comes into view, on a trigger event (at most one a minute) and every 5 minutes, never while the tab is hidden, and at most one run a minute per machine and range whatever the number of tabs (the console's 60-second cache) | None |
| The project page's panel | The same, with 9 or 10 queries, three of them sequential scans of `approvals`, `owner_requests` and `schedules`, which retention keeps to a few thousand rows | None |
| Live numbers, load and memory | Nothing new: the pages' own reads, the heartbeat memory and the resource ring | None |
| Machine health | Nothing: evaluated in memory from the heartbeat memory and the resource ring when a machine view is built ([metrics.md](./metrics.md#machine-health)) | None |
| `RolledThrough` | `SELECT max(updated_at) FROM usage_slot` on a cold stats answer; the display-zone cache lasts 60 seconds | None |
| The nightly rollup | One indexed aggregation per expiring UTC day in `usage_minute` | Upserts only expiring-day slots under a day-specific lock, without the events lock; older slots and legacy days stay unchanged |

U2 adds one numeric slot upsert per uploaded minute and slot indexes. It adds no periodic job, `LISTEN`, or separate writer.

## Storage

Phase B of [proposal 0001](../proposals/0001-portable-deployments.md#storage) gives the console two backends and one store. The console is the database's only client, and every `atcd` reaches it over HTTP, so nothing needs what only a database server gives: no `LISTEN`/`NOTIFY` and no second writer.

| Backend | Selected by `ATC_TOWER_DATABASE_URL` | For |
|---|---|---|
| SQLite 3.39 or later, the default (`modernc.org/sqlite`, pure Go, linked into `atc-tower`) | unset: the file `atc-tower.db` in `ATC_TOWER_DATA_DIR`; or `sqlite:///absolute/path/atc-tower.db` | every new install, local or fleet |
| Postgres 16 or later | a `postgres://` or `postgresql://` URL | owners who run Postgres or want it |

Any other scheme, and a `sqlite:` URL with a relative path, is a configuration error ([deployment.md](./deployment.md#atc-tower-serve)). Both drivers are pure Go, so the release builds keep `CGO_ENABLED=0`.

### One store, one dialect

`internal/store` keeps its methods and its callers. It runs on `database/sql`, and a `dialect` value, chosen when the store opens, holds every place where the two backends differ. The SQL text stays shared, written once with Postgres's `$N` placeholders, and the dialect rewrites it for its backend once per query text (cached). Its rules:

- **Placeholders.** Postgres takes `$N` as written. SQLite gets `?N`, which binds the same argument by number.
- **Row locks.** A `SELECT ... FOR UPDATE` takes its suffix from the dialect: `FOR UPDATE` on Postgres, nothing on SQLite.
- **Write transactions.** On Postgres each write transaction takes `lab_console.events` first ([Event ordering](#event-ordering)), and the transaction-scoped locks of the features that need one: the time zone ([Settings](#settings)), a handle ([terminal.md](./terminal.md#session-handles)) and a machine's folder writers ([folders.md](./folders.md#data)). On SQLite the store holds one context-cancelable writer admission slot for the whole of each write transaction and begins it `IMMEDIATE`, so write transactions run one at a time and the locks have nothing left to do; the dialect skips them. Standalone store mutations on SQLite enter the same context-cancelable writer admission as transactions, including provider windows, session usage, backfills, subscription updates, schedules, notification maintenance and revision allocation. Transaction scopes reuse their existing admission. A transaction callback receives a context marked with its transaction's admission and must write only through its transaction handle, with that context. While the transaction is open, a write through the outer `Store` with the marked context would wait for what the callback holds (the admission on SQLite, the events lock on Postgres) or, on Postgres, commit outside the transaction, so the store refuses it at once with `ErrOuterWrite` on both backends; the mark ends with the transaction and names one store. A goroutine the callback starts with that context gets `ErrOuterWrite` too while the transaction is open. RawExec also enters admission, including the demo's machine-history updates. Migrations hold admission while applying their files; database copy holds it on its destination and uses a read-only source transaction. Reads never wait for admission: SQLite runs in WAL mode, where readers see the last commit while a writer works.
- **Types.** Each Postgres type has one SQLite form, which the SQLite migrations use and the store reads and writes:

  | Postgres | SQLite | Read and written as |
  |---|---|---|
  | `TEXT`, `BIGINT`, `INT`, `BOOLEAN`, `DOUBLE PRECISION`, `NUMERIC` | `TEXT`, `INTEGER`, `INTEGER`, `INTEGER` (0 or 1), `REAL`, `REAL` | the same Go types |
  | `JSONB` | `TEXT` holding JSON in the text Postgres prints for JSONB: the keys of each object ordered by length and then by bytes, `", "` between items and `": "` after a key; the store writes it so | `json.RawMessage`, the same text on both backends; two spellings of one value compare equal as text, as JSONB values do; `->>` reads a field on both (SQLite 3.38 and later) |
  | `TEXT[]` | `TEXT` holding a JSON array of strings | `[]string`; a parameter that a query matches with `= ANY($n)` is matched with `IN (SELECT value FROM json_each($n))` on SQLite, and the dialect names the form |
  | `DATE` | `TEXT` in `YYYY-MM-DD` form | a `YYYY-MM-DD` string, which sorts in day order on both |
  | `BIGINT GENERATED ALWAYS AS IDENTITY` (`events.rev`) | `INTEGER PRIMARY KEY AUTOINCREMENT` | `int64`, never reused |
  | the sequence `desired_rev_seq` | a one-row table of the same name: before a statement that takes `nextval('desired_rev_seq')`, the store advances it (`UPDATE desired_rev_seq SET value = value + 1`) on the same connection, and the statement reads it, so every row a statement moves gets the same new revision | `int64`, rising |
  | `CHECK (col ~ 'regex')` | no check: the store validates the value in Go before it writes | |
  | a `BRIN` index | a plain index | |
  | the `events_append_only` trigger in PL/pgSQL | a `BEFORE UPDATE` trigger that calls `RAISE(ABORT, 'events are append-only')` | |

  Plain `CHECK`s, such as the enumerations, `NOT NULL`, keys, foreign keys with their `ON DELETE`, and partial indexes are the same in both.
- **Functions and syntax.** A query uses what both backends have: `RETURNING`, `ON CONFLICT ... DO UPDATE`, `count(*) FILTER (WHERE ...)`, `IS DISTINCT FROM`, `UPDATE ... FROM`, window functions, `coalesce`, `substr` and `length`. The rewrite for SQLite works outside string literals and takes care of the rest: a `::type` cast becomes `CAST(... AS INTEGER)` or `CAST(... AS REAL)` for numbers and goes away for text, dates, JSON, arrays, parameters and literals; `x = ANY(a)` becomes `x IN (SELECT value FROM json_each(a))`; `unnest(a) AS t(c)` becomes `(SELECT value AS c FROM json_each(a)) AS t`; `cardinality`, `array_append` and `array_remove` become JSON functions; `greatest` and `least` become `max` and `min`; `to_char(day, 'YYYY-MM-DD')` becomes `day`; `ctid` becomes `rowid`; `UPDATE t x` and `DELETE FROM t x` get their `AS`, and their `RETURNING` loses the alias, which SQLite does not read there. The store's own SQL was moved to that subset where it could be at no cost on Postgres: `LATERAL` joins became correlated subqueries, `DISTINCT ON` became `row_number() OVER (...)`, `DELETE ... USING` a subquery, `bool_or` a `count(*) FILTER`, `starts_with` `substr`, and the bulk insert of schedule runs one multi-row `VALUES`. Where the shared form costs Postgres more, or SQLite cannot say it, the dialect picks one text per backend, and Postgres keeps its own: the latest snapshot of each lane and generation in `UsageToday` and `SessionsWithUsage` (`DISTINCT ON`, which reads all of `session_usage` about a third faster there than the window form, as a plan test on a year of seeded rows checks), the JSON breakdowns of usage (`jsonb_each` and `jsonb_typeof`; SQLite: `json_each` and its `type`), whether `AddUsageMinute` inserted (`RETURNING (xmax = 0)`; SQLite reads the row first, which its single writer keeps true), and the cancel of an asker's requests (one `UPDATE ... FROM` whose `RETURNING` reads the old state; SQLite reads the states, then updates).
- **Day math.** Readers compute display-day boundaries in Go using Go time zone data, pass epoch ranges as a VALUES CTE, and aggregate UTC slots in SQL with indexed slot_at bounds in each range; legacy days retain their original zone and exact coverage ([UTC usage slots](#utc-usage-slots)).
- **Errors.** The store maps each driver's errors to its own: a unique violation to `ErrConflict` (or `ErrNameTaken` for `machines_name_live`, which SQLite reports as `machines.name`), a foreign key violation to `ErrNotFound`, a check or not-null violation to `ErrInvalid`, and a busy or unreachable database to what `IsUnavailable` reports. An error of the SQLite file or its directory (no such directory, no permission) is a refusal, which waiting does not cure.
- **Savepoints.** `Tx.Try` uses `SAVEPOINT`, `RELEASE` and `ROLLBACK TO`, which both have.
- **Raw statements.** `RawExec` and `RawQueryRow` run a statement written for Postgres the way the store runs its own, rewrite included. They are for tests and for tools that work on every table, such as `db copy`, never for a feature of the console.
- **Parameters.** On SQLite, a `[]string` goes as a JSON array, and a `json.RawMessage` or `[]byte` as JSON text in the form above; a nil one is `NULL`, as pgx sends it.

### SQLite file

The console opens the file with `journal_mode=WAL`, `busy_timeout` 5 s, `foreign_keys=ON` and `synchronous=FULL`, so a commit is on disk when it returns and a console restart or a crash loses no committed write. The file is mode 0600 in a directory of mode 0700, both made by the console when missing.

**One process per file.** Before it opens the file, the console takes an exclusive, non-blocking `flock` on `atc-tower.db.lock` beside it, and holds it until it exits. When another process holds it, the console stops with exit status 1 and a message that names the file and says another console uses it. `atc-tower db copy` takes the same lock on a SQLite end. The lock goes with the process, so a crash leaves nothing to clean up. The store takes it in `store.Open` and reports another holder as `ErrDatabaseInUse`, which the console does not retry. `store.WithoutFileLock` opens a file without the lock, for a test that reaches a file its own process holds; the console and `db copy` never use it.

**Backups.** On SQLite the nightly retention job ([Retention](#retention)), after its deletes, writes a consistent copy with `VACUUM INTO` to `backups/atc-tower-YYYY-MM-DD.db` beside the database file, which is `ATC_TOWER_DATA_DIR` by default (the day of the console's time zone, mode 0600, the directory 0700; a second run of a day replaces its copy), and keeps the newest 7 (`store.Backup`).

The copy is built in a unique mode-0600 temporary file in the backup directory, then atomically renamed over the destination only after `VACUUM INTO` and permission setting succeed; a failed replacement keeps the prior copy and removes its temporary file. Retention runs only after publication. A backup that fails is logged and fails nothing else.

For a custom source filename (anything except `atc-tower.db` or `lab-console.db`), copies are named `custom-<identity>-YYYY-MM-DD.db`, where identity is the lowercase SHA-256 hex digest of the full source basename, including its extension. Each custom source keeps its own newest seven copies; the default and pre-rename names retain their shared seven-copy history. Retention and teardown match only that source namespace, leaving unrelated backup files and other custom sources alone. Older custom-source copies bearing the default prefix remain in the legacy namespace: their source cannot be inferred safely, so the owner must identify them before restoring or removing them.

To restore: stop the console, copy a backup over `atc-tower.db`, remove `atc-tower.db-wal` and `atc-tower.db-shm`, and start it. On Postgres, backups stay the owner's (`pg_dump`).

### Moving between backends

`atc-tower db copy --from SOURCE --to DEST` copies a database to another backend, or to another database of the same backend ([deployment.md](./deployment.md#the-other-commands)). Each URL takes the forms of `ATC_TOWER_DATABASE_URL`, with `sqlite:///path` for a file, and comes from the console's secrets file, an environment variable or standard input, so that no password is on the command line: a URL with one there is refused.

1. It migrates the destination, and refuses unless the source holds exactly the migrations this binary has: an older source is migrated first by starting the console on it.
2. It refuses a destination with any row in a table other than `schema_migrations`.
3. In one transaction on the destination, reading one snapshot of the source, it copies every table in the order of its foreign keys, with every column as stored, `events.rev` included, each value in the destination's form ([Storage](#storage)). The references no order satisfies (`projects.home_repository_id`, `sessions.coordinator_lane_id` and `resumed_from_lane_id`, `messages.reply_to`, all nullable) are written NULL and set once every row is in. It then moves the destination's counters past the values copied: `desired_rev_seq`, and the identity of `events.rev` (Postgres) or its `sqlite_sequence` row (SQLite).
4. It prints the rows copied per table and exits 0, or exits 1 with nothing copied.

The console must be stopped while it runs. The lock file enforces that on a SQLite end; on a Postgres end the owner stops it. A copy also checks that the two schemas match on real data ([proposal 0001](../proposals/0001-portable-deployments.md#open-decisions), P7).

### Tests

The store's tests are one contract suite. `storetest.New` gives a test a fresh, migrated store on the backend of the run:

- SQLite when `ATC_TEST_DATABASE_URL` is unset: a file in the test's temporary directory, with nothing to install;
- Postgres when `ATC_TEST_DATABASE_URL` is set, as CI does with its service container, or when `ATC_TEST_BACKEND=postgres` is set without it, which starts the disposable `initdb` cluster.

CI runs every package whose tests use the store twice, once per backend, and every other package once ([deployment.md, "Continuous integration"](./deployment.md#continuous-integration)). A test of a Postgres-only migration (`0001` to `0020` on data), of a Postgres query plan, of a regex `CHECK`, or of concurrent consoles on one database (one SQLite file has one console, held by its lock file) calls `storetest.RequirePostgres`, which skips it on SQLite and says why. A test outside the store reaches the database only through the store or `storetest.Exec` and `storetest.Scan`, never through a driver of its own. The rule that store tests use a real database holds for both backends.

**Test database setup.** Ordinary migrated fixtures may clone an immutable schema template rather than replay every migration for every test. A test process creates the template once per backend/server and closes its store before copying it. SQLite fixtures copy only the checkpointed database into each test’s temporary directory; PostgreSQL fixtures clone a dedicated template database with no open connections. Every fixture still opens a fresh store with its own options, clocks, ID generation, caches, sequences and cleanup. The migration timestamps use the fixture’s clock. Templates and any local server are removed when `storetest.Run` finishes; the helper remains correct without a package TestMain.

A test that writes data in an older schema and then migrates it starts from `storetest.OpenAt(t, version)`: a fresh store that holds the backend's embedded migrations before `version` and none from it on. It copies a template too, one per version and backend, built on first use with `(*Store).MigrateBefore` and dropped by `storetest.Run` like the migrated one; without a package TestMain it migrates a fresh database instead. `MigrateBefore` exists for these tests only: no product code calls it. `OpenUnmigrated` and `DatabaseURL` continue to create genuinely empty databases, so migration history, schema equivalence, rollback, checksum and upgrade tests exercise the real migration path. Test databases retain production WAL, FULL synchronous writes, foreign keys and file locks; setup optimization must not replace persistence tests with in-memory databases or disable durability. Benchmarks separate empty-database creation, complete migration, idempotent migration checks and ordinary migrated-fixture setup. Per-test timings and CPU profiles guide optimization; parallel tests must keep independent databases and respect server connection limits.

**Schema equivalence.** A test applies the Postgres and the SQLite migrations to fresh databases and checks that they end with the same tables, the same columns with the same nullability and type (through the table above), the same primary keys, unique keys and foreign keys with their `ON DELETE`, and the same indexes with their columns and whether they are partial. It reads the catalogs: `information_schema` and `pg_indexes` on Postgres, `pragma_table_info`, `pragma_index_list`, `pragma_index_info` and `pragma_foreign_key_list` on SQLite. `CHECK` constraints are not compared, because the regex checks differ by design; the contract suite covers them through `ErrInvalid`.

## Migrations

Migration `0029_review_policy.sql` adds `projects.review_policy` on SQLite and Postgres with a CHECK for `reviewer_role`, `coordinator_chooses`, and `other_provider`. The database default `other_provider` preserves every existing row. Project creation explicitly supplies `reviewer_role` unless the caller chooses another value. Updates record the changed policy in `project.updated`; no-op updates write nothing.

Migrations are plain SQL files embedded in the `atc-tower` binary. They run at start, before the HTTP listener opens.

- Location: one directory per backend, `internal/store/migrations/postgres/NNNN_name.sql` and `internal/store/migrations/sqlite/NNNN_name.sql`, loaded with `embed.FS`. The Postgres files `0001` to `0020` moved into `postgres/` unchanged, byte for byte, so their checksums stay. SQLite starts at its baseline, `0020_baseline.sql`, which creates in one file the schema Postgres has after `0020`, in the forms of [Storage](#storage): no SQLite database existed before phase B, so it has no history to replay. From `0021` every migration has a twin in each directory under the same number and name, and the [schema equivalence](#tests) test keeps them in step. A change the portable schema needs from Postgres arrives as a new Postgres migration from `0021`; `0001` to `0020` are never edited.
- Bookkeeping table:

  ```sql
  CREATE TABLE schema_migrations (
    version    INT    PRIMARY KEY,
    name       TEXT   NOT NULL,
    checksum   TEXT   NOT NULL,                       -- SHA-256 of the file
    applied_at BIGINT NOT NULL
  );
  ```

- The runner creates `schema_migrations` if it is missing, takes `pg_advisory_lock(hashtextextended('lab_console.migrations', 0))` on one connection (on SQLite the [lock file](#sqlite-file) already keeps every other process out), applies each missing file in its own transaction in version order, and records it. A file that fails rolls back whole and stops the run; files applied before it stay.
- The console refuses to start when an applied migration's checksum differs from the embedded file, or when the database holds a version the binary does not know. `store.Migrate` returns `ErrChecksumMismatch` and `ErrSchemaTooNew` for the two cases.
- The file numbers must run without gaps, from `0001` for Postgres and from the baseline for SQLite, and names must match `NNNN_name.sql`; the loader refuses anything else.
- Migrations only go forward. There are no down migrations; you restore from a backup instead: the owner's `pg_dump` on Postgres, a file of `backups/` on SQLite ([SQLite file](#sqlite-file)).
- `0001_init.sql` holds the schema of v0.1.0, which had one `repo_url` and `default_branch` per project and a `project_checkouts` table. It never changes, because databases run it. `0002_repositories.sql` (v0.2.0) moves to the schema of this spec: it creates `repositories` and `repository_checkouts`, gives each project one repository from its `repo_url` and `default_branch`, with the project's slug as its slug and name and the project's own ID as its ID (no ULID can be minted in SQL, and the tables are separate), moves the project's checkout paths to it and makes it the home, then drops `project_checkouts` and the two columns. A test applies `0001` alone, seeds projects and checkout paths, and checks what `0002` makes of them. `0003_session_context.sql` (v0.2.0) adds the context-use columns to `session_usage` ("Context use" in metrics.md); a test applies `0001` and `0002`, then checks that `0003` adds them. `0004_attachments.sql` (v0.2.3) creates `attachments`, adds `attachment_unavailable` to the reasons of `messages` (it drops and adds `messages_reason_check`), adds `read_at` with the inbox messages already stored marked read at their `updated_at`, and the indexes of the inbox filters; it uses nothing newer than PostgreSQL 9. `0005_adopted_coordinator.sql` (v0.2.8) adds `projects.coordinator_adopted`, false for every project, so a coordinator the console launched before it stays one the console restarts. `0007_launch_rate.sql` (v0.2.21) adds `projects.launches_per_hour`, 12 for every project, the limit the console enforced before. `0006_project_prompts.sql` (v0.2.18) adds `projects.coordinator_prompt` and `projects.worker_prompt`, empty for every project, so the console's brief and the launches' own prompts stay what they were. `0008_hot_path_indexes.sql` (v0.2.24) adds `sessions_pending_launch` (`launch_expires_at` of pending sessions) and `messages_created` (`created_at`), for the expired-launch sweep every 5 s and the per-project message count every 30 s, which read whole tables without them. `0009_pending_commands.sql` (v0.2.27) creates `pending_commands`, empty. `0010_project_color.sql` (v0.2.27) adds `projects.color`, NULL for every project, so each keeps the hue of its slug. Both are CodeATC's files byte for byte, under the same numbers and names, so a CodeATC database that applied them moves to this console without a checksum mismatch; a test checks their SHA-256 against CodeATC v0.2.27's. `0011_settings_access.sql` (phase A of proposal 0001) is below.
- `0011_settings_access.sql` takes one install's values out of the schema's defaults without writing any such value into a migration. It writes no `console_settings` row: no zone, no cap and no machine is seeded. In one file, so it applies whole or not at all:

  ```sql
  ALTER TABLE machines ADD COLUMN worker_cap INT CHECK (worker_cap BETWEEN 0 AND 100);

  ALTER TABLE projects
    ADD COLUMN tracker_kind   TEXT NOT NULL DEFAULT 'none' CHECK (tracker_kind IN ('none', 'beads')),
    ADD COLUMN tracker_ref    TEXT,
    ADD COLUMN memory_kind    TEXT NOT NULL DEFAULT 'none' CHECK (memory_kind IN ('none', 'engram')),
    ADD COLUMN memory_ref     TEXT,
    ADD COLUMN brief_template TEXT NOT NULL DEFAULT '';
  UPDATE projects SET tracker_kind = 'beads', tracker_ref = btrim(beads_database)
    WHERE btrim(coalesce(beads_database, '')) <> '';
  UPDATE projects SET memory_kind = 'engram', memory_ref = coalesce(nullif(btrim(engram_project), ''), slug);
  ALTER TABLE projects
    ADD CONSTRAINT projects_tracker_ref_check CHECK ((tracker_kind = 'none') = (tracker_ref IS NULL)),
    ADD CONSTRAINT projects_memory_ref_check  CHECK ((memory_kind = 'none') = (memory_ref IS NULL)),
    DROP COLUMN beads_database,
    DROP COLUMN engram_project;

  ALTER TABLE sessions RENAME COLUMN beads_issue TO issue_ref;
  ```

  Existing projects behave as before. A project with a Beads database gets the `beads` tracker with it. Every existing project gets the `engram` memory, with its Engram project or else its slug, because the brief of earlier releases named the slug as the Engram project of a project that set none. New projects start at `none` and `none`. `machines.allow_workers` keeps its `DEFAULT false`: registration sets the value from `new_machines_run_workers`, so the column default is never what a new machine gets. A test applies `0001` to `0010`, seeds a project with a Beads database and an Engram project, one with neither, one with blank strings, and a session with a Beads issue, and checks what `0011` makes of them. The number is fixed: proposal 0002's migrations are 0012 to 0016.
- Proposal 0002 adds five migrations after `0011` (each with its SQLite twin once phase B has added `migrations/sqlite`):
  - `0012_session_handles.sql` (release A2) adds `sessions.handle` and `sessions.handle_set_at` (the row's `created_at` for every existing row), fills it for every row in the default form (`<project slug, else machine name>-<role>-<n>`, numbered within each prefix and role by `created_at`, then `lane_id`, with a window function), makes it `NOT NULL`, creates `sessions_handle` and `handle_counters`, and seeds each prefix's `last_n` with its highest `n`. A prefix too long for the 64 characters is cut as [terminal.md](./terminal.md#session-handles) says, and a row whose cut handle another row already took (only possible between two long slugs that share their first characters) takes the lane's last 6 characters in lowercase as its `n`, so the migration never fails on uniqueness. A test applies `0001` to `0011`, seeds sessions of several projects, roles and machines and one of no project, and checks the handles, their uniqueness and the counters.
  - `0013_terminals.sql` (A2) creates `terminals`, and widens the subject kinds of `events` once for every kind proposal 0002 adds (`terminal`, `schedule` and `request`):

    ```sql
    ALTER TABLE events
      DROP CONSTRAINT events_subject_kind_check,
      ADD CONSTRAINT events_subject_kind_check
        CHECK (subject_kind IN ('machine', 'session', 'project', 'message', 'approval', 'join_grant', 'console',
                                'terminal', 'schedule', 'request'));
    ```

    The new check reads every row of `events`, the largest table, once, under the table's lock. Splitting it into `NOT VALID` and `VALIDATE` would not shorten the lock, because the runner applies each file in one transaction and the lock of the `DROP` lasts until it commits; one statement scans once. Nothing waits on the lock: the console applies its migrations before it serves. Every stored row passes, since the old check was narrower.
  - `0014_session_resume.sql` (A2) adds `projects.coordinator_restart_resume` and `sessions.resumed_from_lane_id` with `sessions_resumed_from`, creates `session_generations_started`, and widens `approvals.kind` to `relaunch` (drop and add `approvals_kind_check`). `sessions`, `session_generations` and `approvals` are small next to `events`, so the indexes are built in the migration's transaction.
  - `0015_owner_requests.sql` (A2) creates `owner_requests` with its four indexes ([owner-requests.md](./owner-requests.md#data)), adds `messages.request_id` and `attachments.request_id`, and widens `attachments.media_type` to `text/markdown` and `text/html` (drop and add `attachments_media_type_check`; `attachments` holds a week of rows). `ALTER TABLE messages ADD COLUMN request_id TEXT` has no default, so it changes the catalog only and rewrites no row. A test applies `0001` to `0014`, seeds messages and attachments, applies it, and checks that the old rows stay and a markdown and an HTML attachment can be stored.
  - `0016_schedules.sql` (A3) creates `schedules` and `schedule_runs`, and adds `messages.schedule_id`.
- Proposal 0005 adds `0017_usage_daily_project.sql` (release A4), which creates `usage_daily_project`, empty. It adds nothing to an existing table and reads none.
- Proposal 0003 adds `0018_work.sql` (release A5): it widens `projects.tracker_kind` to `files` (drop and add `projects_tracker_kind_check`), adds `projects.tracker_config` (`JSONB NOT NULL DEFAULT '{}'`) and `projects.tracker_machine_id`, adds `sessions.work_state`, `work_note` and `work_at` (all nullable, with no default, so no row is rewritten), and creates `project_work`, empty. - Proposal 0004 adds `0019_folders.sql` (release A6): it creates `folders`, `folder_paths` and the index `folder_paths_machine`, all empty ([folders.md](./folders.md#data)). `folders.manager_role_id` has no foreign key until release A7 creates `project_roles` and adds it.
- Proposal 0004 adds `0020_roles.sql` (release A7): it creates `project_roles` and its partial unique index `project_roles_reviewer`, empty, drops `sessions_role_check`, and adds the foreign key of `folders.manager_role_id` (`ON DELETE SET NULL`), which every row passes ([roles.md](./roles.md#data)).
- Release F4 adds `0021_work_steps.sql`, the first migration with a twin in each directory: `sessions.work_done` and `work_total`, nullable with no default, so no row is rewritten ([work.md](./work.md#atc_progress)). Postgres also adds `sessions_work_steps_check` (both set or both null, done at most total), which SQLite cannot add to a table and the store checks instead.
- Release F4 adds `0022_file_deliveries.sql`, in both dialects: it creates `file_deliveries` and `file_deliveries_pending`, empty, adds `attachments.delivery_id` with no default (a change of the catalog only; no row is rewritten) and the partial index `attachments_delivery` ([File deliveries](#file-deliveries)). It changes no CHECK of an existing table, so SQLite needs no table rebuilt.
- Release G1 adds `0023_request_item.sql`, in both dialects: `owner_requests.item`, nullable with no default, so no row is rewritten and SQLite needs no table rebuilt ([owner-requests.md](./owner-requests.md#data)).
- R1 adds `0024_role_provider_choice.sql`, in both dialects: `project_roles.coordinator_chooses` defaults to false, and the provider check also accepts `random`. SQLite rebuilds the role table with foreign keys disabled outside the transaction, checks references before commit, and restores enforcement afterward; role data, indexes, and folder-manager references survive. Postgres adds the column and replaces the check ([roles.md](./roles.md#data)). Later changes take the next free number.
- Q1 adds `0025_launch_queue.sql` in both dialects: the durable launch queue, its state and actor checks, a unique launch ID, foreign keys, and partial FIFO indexes ([Launch queue](#launch-queue)).
- The owner's broadcasts need no table of their own and no migration: the rows carry the link (`broadcast_id`), and `message.broadcast_sent` (subject kind `message`, which `events_subject_kind_check` already allows) carries the selection and the skipped sessions ([Messages](#messages)). A partial index on `messages (broadcast_id, created_at) WHERE broadcast_id IS NOT NULL` is a follow-up migration, tracked in [messaging.md, "Open questions"](./messaging.md#open-questions).
- SQLite is the one linked into the binary by `modernc.org/sqlite` (SQLite 3.54 with v1.61.0), so every install runs the same release; the queries need 3.39 or later (`IS DISTINCT FROM`, `->>`, `RETURNING`, `FILTER`).
- Verified on PostgreSQL 16 by CI: 16 is the oldest release the store supports, and CI runs every store test against a `postgres:16-alpine` service container. A local run uses the `initdb` cluster of whatever release is installed (18 on the macOS machine where this was checked). The schema and the queries keep to what 16 has: an audit of `0001_init.sql` and every SQL string in the Go code found nothing newer than PostgreSQL 13 (`DROP DATABASE ... WITH (FORCE)` in the test helper). They use no `MERGE`, `JSON_TABLE` or other SQL/JSON query function, `RETURNING OLD`/`NEW`, `uuidv7()`, virtual generated column, temporal constraint or `COPY ... ON_ERROR`; a change that needs one waits until the supported minimum moves past 16.

## Event catalog

Every event type is listed here with its actor and subject kinds and its `data` fields. The marker says who writes it: "atcd" means `atcd` uploads it as a fact and the console stores it; "derived" means the console writes it when an `atcd` row report (`session.updated`, `session.ended`) changes a session; no marker means the console writes it for an owner, session or system action. An uploaded event with an unknown type, or with a missing required field, is rejected as `invalid`. The row reports themselves are applied, not stored, and so are `usage.minute` rollups, except that a `dropped` marker is stored.

| Type | Actor | Subject | `data` |
|---|---|---|---|
| `join_grant.created` | owner | join_grant | `machine_name`, `expires_at` |
| `join_grant.revoked` | owner | join_grant | none |
| `machine.registered` | machine | machine | `name`, `os`, `arch`, `labd_version` |
| `machine.session_opened` | machine | machine | `epoch`, `protocol`, `labd_version` |
| `machine.reachable`, `machine.unreachable` | system | machine | `last_beat_at` |
| `machine.availability_changed` (atcd) | machine | machine | `available`, `reasons` (array) |
| `machine.revoked` | owner | machine | none |
| `machine.workers_allowed_changed` | owner | machine | `allow_workers` |
| `machine.worktree_root_changed` | owner | machine | `worktree_root` (`null`: inherit the console default) |
| `machine.worker_cap_changed` | owner | machine | `worker_cap` (`null`: back to the default) |
| `provider.login_started` | owner | machine | `login_id`, `provider`, `method` (`claudeai`, `console` or `device`), `sessions` (how many live sessions of the provider the machine had) ([console-api.md](./console-api.md#subscriptions-and-provider-sign-in)) |
| `provider.login_finished` | owner (canceled) or system | machine | `login_id`, `provider`, `method`, `outcome` (`signed_in`, `failed`, `timed_out`, `canceled`), `reason`. Never the code, the link, the device code or the CLI's message |
| `session.launch_requested` | owner (a coordinator the owner starts among them, and Resume here), session (a coordinator's launch or relaunch), or system (a coordinator the console restarts, or a schedule's launch, coordinator start or resume) | session | `launch_id`, `handle`, `provider`, `project_id`, `machine_id`, `role`, `mode` (`checkout`, `worktree` or `directory`), `branch`, `issue_ref`, `model`, `effort`, `prompt_bytes`, `approval_id`, `schedule_id` (a schedule's), `override` (true) and `overridden` (the blocks it went over, each `{"code", "message"}`) for the owner's launch over the machine's safeties ([terminal.md](./terminal.md#owner-override)), `generation`, `start_reason` (`initial`, `resume` or `relaunch`), `resumed_from_lane_id` (Resume here), `resume_skipped` (`no_provider_session`, `resume_failed`, `context_high` with `context_pct`, or `conversation_in_use`, when a coordinator restart meant to resume and started fresh), `add_dirs` (the paths) and `codex_config` (each key, with its value when the [allowlist](./terminal.md#launch-options) says the value is recorded), and `folder` (a slug) and `folders` (slugs, the attached ones included; release A6, [folders.md](./folders.md#launches)), `stream_id` (slice W2, [Workstreams](#workstreams)) and `lead` (1 or 2, slice W4a), and `tier`, `tier_reason`, `tier_override` (the fields, `model` and `effort`, the launch named that differ from its tier's entry, or that a relaunch replaced) and `tier_effort_dropped` (true: the tier's effort was dropped on a machine without `launch_effort`; [coordinators.md](./coordinators.md#tiers)), and `escalates` (the lane of the failed attempt it escalates; [coordinators.md](./coordinators.md#escalation)), when the launch has them. Events stored before migration 0011 carry `beads_issue` instead, and readers take either |
| `session.launch_started` (atcd) | machine | session | `launch_id`, `pid`, `process_started_at`, `tmux_socket`, `tmux_console`, `tmux_target`, `cwd`, `worktree_path`, `branch`, `cli_version`, `warnings` (what the launch survived: `fetch_failed`, `notice_hook_untrusted` when Codex did not trust the message notice hook and `atcd` skipped its review, [terminal.md](./terminal.md#launch-command), or `read_folder_writable` when a Codex session's read folder lies inside a directory it may write, [folders.md](./folders.md#who-writes)) |
| `session.launch_failed` (atcd; the console writes `launch_expired` as actor system for a launch no machine took) | machine or system | session | `launch_id`, `code` (`launch_expired`, `tmux_missing`, `cli_missing`, `not_logged_in`, `checkout_missing`, `worktree_failed`, `exited_at_start`, `spawn_failed`, `lane_busy`, `add_dir_missing`, `add_dir_refused`, `conversation_in_use`), `detail`, `exit_code`, `screen_tail`. The console ends a pending launch with it as `launch_failed`, and so a launch that already started when the code is `exited_at_start` |
| `session.discovered` (derived) | machine | session | `handle`, `provider`, `pid`, `process_started_at`, `client_pid`, `cwd`, `terminal_kind`, `tty`, `tmux_socket`, `tmux_console`, `tmux_target`, `provider_session_id`, `title`, `model`, `effort`, `branch`, `cli_version`, `entrypoint`, `messaging` (`socket_path`, `peer_protocol`, `peer_features`, for Claude), `warnings` |
| `session.provider_session_bound` (atcd) | machine | session | `generation`, `provider_session_id`, `method` (`flag`, `registry`, `writer_lock`, `rollout_match`) |
| `session.unbound` (atcd) | machine | session | `reason` (`no_rollout`, `ambiguous`), `candidates` |
| `session.generation_started` (derived) | machine | session | `generation`, `start_reason`, `provider_session_id`, `previous_session_id` |
| `session.state_changed` (derived; also from and to `working` when a compaction starts or ends, `reason` `compacting` and then the provider's) | machine | session | `from`, `to`, `reason`, `state_source` |
| `session.activity` (derived, at most once per minute per lane) | machine | session | `last_activity_at`, `model`, `effort`, `branch`, `subagents`, `warnings` |
| `session.stop_requested` | owner, session, or system (a coordinator its project no longer wants) | session | `mode`, `observed_confirmed` |
| `session.handle_changed` | owner | session | `from`, `to` |
| `session.role_changed` | owner (adopting or releasing a coordinator or a standing role's session), or system (letting go of one at `manual` or after it ended) | session | `from`, `to`, `project_id`, and `stream_id` when the owner adopts the session as a stream's coordinator (slice W3b) |
| `role.created`, `role.updated`, `role.deleted` | owner (system for `role.updated` when the console lets go of an adopted session that ended) | project | Release A7: [roles.md](./roles.md#events) |
| `stream.created`, `stream.updated`, `stream.deleted` | owner, or system for `stream.created` of a stream the console makes from the tracker (`streams_from_tracker` `create`) and for `stream.updated` when the console lets an adopted stream coordinator go or releases one at `manual` (slice W3b) | project | `stream_id`, `slug` and the fields that changed with their values (`stream.created`: every field; `stream.updated`: `fields` and each changed one, and `skipped` when a scope change added a tracker project to `stream_skip`, or `fields` `coordinator_lane_id` and `coordinator_adopted` for a start, an adoption and a release; `stream.deleted`: `skipped`, the tracker project it added to `stream_skip`); never the notes file's contents. [Workstreams](#workstreams) |
| `session.answer_sent` | session (the coordinator whose `atc_answer` typed it) | session (the worker) | `generation`, `key` (the key sequence, when the answer was keys), `text_bytes` (the size of the typed text, never the text), `enter` |
| `session.command_sent` | session (the coordinator whose `atc_command` typed it), or system for a compaction the console queued ([coordinators.md](./coordinators.md#compaction)) | session (the worker) | `command` (what was typed: `/compact`, `/clear` or `/new`), `generation`, `instructions_bytes` (the size of `/compact`'s instructions, never their text) |
| `session.compaction_queued` | system | session (the coordinator) | `command` (`/compact`), `generation`, `instructions_bytes`, `context_used_tokens` (its newest snapshot), `threshold_tokens` (the project's `coordinator_compact_above_tokens`), `trigger_lane_id` (the session of its launch that put it between tasks), `trigger_reason` (`ended`, `done` or `in_review`), [coordinators.md](./coordinators.md#compaction) |
| `session.command_queued` | session (the coordinator whose `atc_command` with `when_idle` queued it) | session (the worker) | `command_id`, `command`, `generation`, `instructions_bytes`, `expires_at`, `replaced_command_id` (when it replaced one) |
| `session.command_replaced` | session (the coordinator whose newer command replaced it) | session (the worker) | `command_id`, `command`, `replaced_by` (the newer command's ID) |
| `session.command_typed` (atcd) | machine | session (the worker) | `command_id`, `command`, `generation` |
| `session.command_failed` | machine | session (the worker) | `command_id`, `command`, `generation`; submission was not confirmed; no instructions |
| `session.command_expired` | system | session (the worker) | `command_id`, `command`, `reason` (`timeout`, `lane_ended`, `generation_changed`, `role_changed`) |
| `session.command_waiting` (atcd) | machine | session (the worker) | `command_id`, `reason` (`not_at_prompt`, `turn_running`, `input_not_empty`, `history_search`, `prompt_unrecognized`, `no_pane`), `state` (the worker's discovered state, with `not_at_prompt` only: `starting`, `working`, `waiting_for_input` or `idle`, any other refused); sent when the reason a pending command waits, or the state, changes ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Commands when idle"); no text of the command |
| `session.work_changed` | session (its own `atc_progress`) | session | `item`, `state`, `note_bytes` (the note's size, never its text), `done` and `total` while the session has steps ([work.md](./work.md#atc_progress)) |
| `session.stopped` (atcd) | machine | session | `mode`, `end_reason`, `exit_code`, `signal` |
| `session.updated` (atcd; a row report: applied, not stored) | machine | session | One row in the [session discovery field list](./session-discovery.md#report-to-the-console) |
| `session.ended` (atcd uploads it as a row report, which is applied and not stored; the console then writes this event as derived) | machine or system | session | Uploaded: the final row plus `end_reason`, `exit_code`, `signal`. Stored: `end_reason`, `exit_code`, `signal` only |
| `session.process_exited` (atcd) | machine | session | `launch_id`, `generation` (the launch's), `cause` (`pane_dead`, `tmux_gone`), `exit_code`, `signal`, `screen_tail` (at most 4 KiB, redacted), `worktree` (`path`, `outcome` `removed` or `kept`, `reason`) ([terminal.md](./terminal.md#exit-reports)) |
| `session.dialog_waiting` (atcd) | machine | session | `launch_id`, `generation` (the launch's), `dialog` (`trust`, `theme`, `login`, `api_key`, `auto_mode`, `bypass`, `unknown`), `cause` (`trust_off`, `outside_project`, `unanswered` for `trust`; `answers_off`, `unanswered` for `auto_mode` and `bypass`, and `mode_changed` for `auto_mode`; `not_answered` for `theme`, `login`, `api_key`; `not_recognized` for `unknown`; a console older than these values refuses such an event alone, and still tells of the dialog from discovery's `awaiting_dialog`): a Claude Code launch stopped at a dialog before its first prompt that `atcd` did not answer, once per launch ([terminal.md](./terminal.md#first-run-dialogs)) |
| `session.worktree_removed` (atcd) | machine | session | `path`, `branch_deleted` |
| `session.worktree_kept` (atcd) | machine | session | `path`, `reason` (`uncommitted`, `unpushed`, `in_use`, `remove_failed`), `detail` |
| `message.changed` | any | message | the whole message row except `body` and `reply` |
| `message.report` (atcd) | machine | message | `message_id` (the subject), `state`, `reason`, `reply`, `delivered_via`. The uploaded report carries `reply`; the stored event does not, because the reply goes to the message row and message retention decides how long text lives |
| `message.waiting` (atcd) | machine | message | `message_id` (the subject), `reason` (`input_not_empty`), `new_draft` (the first message to wait for this unsent input). Uploaded once for a message the tmux route cannot type yet because the session's recognized input holds unsent text; the console tells the owner when `new_draft` is set, and the sending session when a session sent it. Neither the event nor the notices hold text of the message or of the input. The message stays as it is; a restarted `atcd` may report it again |
| `message.broadcast_sent` | owner | message (the broadcast's ID, which is the `broadcast_id` of its rows and no row's `id`) | `select` (the selection as sent, without empty fields: `role`, `role_slug`, `project_id` and `project` (slug), `machine_id` and `machine` (name), `states`, `include_nested`; or `lanes`), `recipients` (lane IDs, in order), `message_ids` (the rows, in the same order), `skipped` (each `{"lane_id", "handle", "code", "reason"}`, as the answer gave them), `kind`, `body_bytes` (after redaction), `attached` (the file count), `redacted`, `expires_at`. Never the body, a file's name or a path. A `project:` message of the owner through a machine's route writes it too, with the project as `select` and `no_route` as the code of each skipped session ([messaging.md](./messaging.md#owner-broadcasts)) |
| `message.marked_answered`, `message.dismissed` | owner | message | `thread_id`, `from_id` (the session that sent the message). The owner closed a message of the inbox without a reply: answered elsewhere, or no answer needed. The move to `replied` is the message's `message.changed` |
| `project.created`, `project.updated` | owner, or system for `coordinator_lane_id` and `coordinator_adopted` (which the owner sets too, by starting, adopting or releasing a coordinator), and for `allowed_machine_ids` when a machine registers in `local` mode | project | the changed columns with their new values. For `brief_template`, `coordinator_prompt` and `worker_prompt` the event gives only the byte count (`{"bytes": n}`). `project.created` also has `repositories` (each `id`, `slug`, `name`, `repo_url`, `default_branch`) and `home_repository_id`. A repository added, changed or removed is `repository` (its `id` and the changed columns; all of them when added, `slug` and `removed: true` when removed), with `home_repository_id` when the home moved; a checkout path is `checkout` (`repository_id`, `machine_id`, and `path`, null when removed) |
| `project.autonomy_changed` | owner | project | `from`, `to` |
| `project.paused`, `project.resumed` | owner | project | none |
| `project.workers_stopped` | owner | project | `lane_ids` |
| `launch.queued` | owner or session | project | `queue_id`, `launch_id`, `machine_id`, `expires_at`, `reasons` (code/message array) |
| `launch.dequeued` | system, owner, or session | project | `queue_id`, `reason` (`started`, `expired`, `canceled`, `failed`), `lane_id`, `reasons` |
| `approval.requested` | session | approval | `kind` (`launch` or `relaunch`), `launch_id`, `project_id`, `provider`, `machine_id`, `issue_ref` (`beads_issue` in events stored before migration 0011); for a relaunch also `lane_id`, `generation` and `resume` |
| `approval.decided` | owner | approval | `state` (`approved` or `denied`), `note` (redacted, [security.md](./security.md#secrets-in-data)), `resulting_lane_id`, and `source: "notification"` for a decision from an alert's button ([notifications.md](./notifications.md#answering-from-an-alert)) |
| `approval.expired`, `approval.canceled` | system | approval | `reason` (for a canceled relaunch whose lane moved on, `lane_changed`) |
| `request.created` | session (the asker) | request | `kind`, `asker_lane_id`, `project_id`, `to` (`coordinator` or `owner`), `coordinator_lane_id`, `option_count`, `question_bytes`, `detail_bytes`, `item_bytes` (when it names an item), `attachments` (each `id`, `media_type`, `size_bytes`), `expires_at`, `redacted`; never the question, the item, the detail, an option, a file name or a path |
| `request.escalated` | session (the coordinator), or system | request | `reason` (`coordinator`, `coordinator_ended`, `coordinator_changed`, `undelivered`), `note_bytes` |
| `request.answered` | owner, or session (the coordinator) | request | `option_index`, `comment_bytes`, `from_state` (`at_coordinator` or `at_owner`), and `source: "notification"` for an owner's answer from an alert's button |
| `request.expired` | system | request | `from_state` |
| `request.canceled` | session (the asker), or system | request | `reason` (`asker` or `asker_ended`), `from_state` |
| `console.hands_off_changed` | owner | console | `on` |
| `console.settings_changed` | owner, or system when the console settles `time_zone` at start | console | `changed`: each key that changed with its new value, `null` for a reset |
| `terminal.open_requested` | owner | terminal | `terminal_id`, `machine_id`, `cwd` |
| `terminal.opened` (atcd) | machine | terminal | `terminal_id`, `pid`, `process_started_at`, `tmux_target`, `shell`, `cwd` |
| `terminal.open_failed` (atcd; the console writes it with `open_expired` as actor system for a terminal no machine opened in time) | machine or system | terminal | `terminal_id`, `code` (`open_expired`, `tmux_missing`, `cwd_missing`, `shell_missing`, `spawn_failed`), `detail` |
| `terminal.close_requested` | owner | terminal | `terminal_id` |
| `terminal.closed` (atcd; the owner for a pending terminal; system for `machine_revoked`) | machine, owner or system | terminal | `terminal_id`, `reason` (`closed`, `exited`, `idle`, `process_gone`, `machine_revoked`) |
| `terminal.files_requested` | owner | session, or terminal for a machine terminal | `delivery_id`, `machine_id`, `lane_id` and `generation` or `terminal_id`, `file_count`, `total_bytes` ([terminal.md](./terminal.md#files-from-the-browser)); never a file's name or contents |
| `terminal.files_delivered` (atcd) | machine | session (the event's lane), or terminal for a machine terminal | `delivery_id`, `terminal_id` (a machine terminal's), `file_count`, `total_bytes` |
| `terminal.files_failed` (atcd) | machine | session (the event's lane), or terminal for a machine terminal | `delivery_id`, `terminal_id` (a machine terminal's), `code` (`expired`, `fetch_failed`, `no_pane`, `type_failed`), `detail` (at most 512 bytes, naming no path) |
| `folder.created`, `folder.updated`, `folder.deleted` | owner | project | `folder_id` and `slug`; the folder's fields when created, the changed ones (`fields`, with their values) when updated, with `description` only as `description_bytes`, and a path as `path` (`{"machine_id", "path"}`, `path` null when removed) ([folders.md](./folders.md#events)) |
| `schedule.created`, `schedule.updated` | owner | schedule | the changed fields with their new values; `action`'s `body` or `prompt` as `body_bytes` or `prompt_bytes`, never the text |
| `schedule.paused`, `schedule.resumed` | owner, or system for a pause by a project's archive, a machine's revocation or retention deleting a `resume` schedule's lane | schedule | `reason` (system only: `project_archived`, `machine_revoked`, `lane_deleted`) |
| `schedule.deleted` | owner | schedule | `name` |
| `schedule.fired` | system, or owner for a manual run | schedule | `run_id`, `trigger` (`schedule` or `manual`), `due_at`, `late_ms`, `action` (the kind), `outcome`, `reason`, `lane_id`, `launch_id`, `message_ids`, `missed` (the count of missed slots, when any) |
| `usage.session` (atcd) | machine | session | `provider`, `generation`, `model`, `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_creation_tokens`, `reasoning_tokens`, `context_tokens`, `context_used_tokens`, `context_window_tokens`, `context_pct`, `cost_usd`, `source` |
| `usage.subscription` (atcd) | machine | console | `provider`, `subscription_key`, `plan_type`, `email` |
| `usage.window` (atcd) | machine | console | `provider`, `window_name`, `used_pct`, `resets_at`, `window_minutes`, `plan_type`, `source` |
| `usage.minute` (atcd; applied to `usage_minute`; only a `dropped` marker is stored in `events`) | machine | session, or machine for a `dropped` marker | `minute_at`, `provider`, `provider_session_id`, `generation`, `project_id`, `model`, `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_creation_tokens`, `reasoning_tokens`, `cost_usd`, `active_ms`, `request_count`, `error_count`, `detail`; or only `dropped` (true) and `minute_at` for a rollup that `atcd` discarded from its buffer. The envelope's `lane_id` is null for an unattributed rollup. |

`message.changed` drops `body` and `reply` so that message retention, not event retention, decides how long text lives. RopeShift does this only for assistant messages.

## Notification storage

Migration `0028_notifications.sql` adds notification destinations, encrypted device subscriptions, rules, source-reference jobs, attention acknowledgements, installation encrypted secrets, and a metadata-only delivery log. Every source enqueue is in the source transaction and deduplicates kind/source/transition/destination. Destinations contain only labels and policy outside ciphertext. Jobs retain source references, attempt/hold deadlines, stable batch IDs, encrypted prepared payloads, and claim leases; terminal jobs are purged. Destination, rule, attention, owner key-rotation, and confirmed owner reset changes append sanitized console-subject events. `notification.reset` has no data and records deletion of encrypted configuration, pending jobs, and destination selections while retaining delivery metadata. Internal queue leases, attempts, and metadata-log writes do not publish events. Log retention is 30 days, quiet holds at most seven days, and retries at most eight in 24 hours. See [notifications.md](./notifications.md).

## Open questions

These points need a decision or a check before the first migration is final.

- The coordinators spec applies the subscription ceiling to "the target machine's login", and windows are kept per reporting machine. The Usage view groups readings by effective subscription; launch ceilings, role machine ranking and `atc hosts` give each machine the newest reading of its effective subscription from any machine ([metrics.md](./metrics.md#subscription-detection-and-assignment)).

## Nested session parent

Migration 0030 adds nullable `sessions.parent_lane_id`, referencing `sessions.lane_id`, with an index for parent lookups. Deleting a retained parent clears the link (`ON DELETE SET NULL`); a lane cannot reference itself. It records an observed session started by another lane on the same machine. The parent supplies project attribution; the child remains observed and is excluded from worker caps.

Migration `0031_api_trackers.sql` widens the tracker kind check for all four API tracker tasks. Postgres replaces that constraint in place. SQLite rebuilds `projects` with foreign keys disabled outside the migration transaction, copies every column, and verifies incoming references before reenabling foreign keys. It adds no credential or item storage.

## Idle-worker tracking

Migration `0036_stop_idle_workers.sql` adds `projects.stop_idle_workers_after_minutes` (integer, default 30, range 0–10080) and `idle_worker_watches`. Each watch holds a lane ID (primary key, cascading session reference), worker and coordinator generations, state timestamp, activity timestamp, idle-since timestamp, nullable grace-start timestamp, and nullable notice ID (message reference). The coordinator supervisor updates these transactionally as [coordinators.md](./coordinators.md#idle-worker-safeguard) defines.

Migration `0037_idle_stop_evidence.sql` adds nullable `sessions.idle_stop_invalidated_at` and `sessions.stop_idle_state_at`. The first requires a later idle transition after new work; the second distinguishes conditional automatic stops from explicit stops and carries their authorizing idle evidence. New work cancels only conditional stops, preserving explicit owner stop requests.

Migration `0050_dialog_notice.sql` adds `sessions.dialog_noticed_generation` (integer, null until set), on SQLite and Postgres, rewriting no row. The console sets it to the session's generation when it first tells about a dialog the worker waits on before its first prompt (the coordinator at once, the owner only once the dialog stays, terminal.md), from `session.dialog_waiting` or from discovery's `awaiting_dialog`, in one conditional update, and tells only when that update changes the row: once per generation ([terminal.md](./terminal.md#first-run-dialogs)).

Migration `0051_done_archive.sql` adds `projects.done_keep_days` (integer, default 7, range 0–3650) and `projects.done_max_items` (integer, default 20, range 0–1000), on SQLite and Postgres, rewriting no row ([work.md](./work.md#the-work-page), Archived done items).

Migration `0057_quiet_coordinator.sql` (proposal 0011, slice E2) adds `projects.economy` (JSONB on Postgres, text on SQLite, non-null, default `{}`), the project's economy settings as one object: an absent key takes its default, so `{}` is the behaviour before the migration, and later slices add keys, not columns. The console accepts only the keys it knows, each checked ([messaging.md](./messaging.md#digest) lists E2's: `digest_hold_minutes`, `digest_max_items`, `digest_classes`), and the owner's patch merges into the stored object one key at a time, a `null` removing a key. Slice E4 adds the [budget guard](./coordinators.md#budget-guard)'s keys, with no migration: `budget_guard`, `pace` and `provider_by_headroom` (booleans), `pace_margin_pct` (0 to 100), `soft_pct` and `hard_pct` (1 to 100, soft below hard, checked on the merged object), and `daily_spend_cap_usd` (a number above 0, at most 1,000,000). It adds `messages.digest_class` and `messages.digest_id` (nullable text) and the partial indexes `messages_digest_held` and `messages_digest_carrier`: a message the console holds for a coordinator's digest is `queued` with a class and no `digest_id`, and the message whose delivery carries it, a waking message or the console's digest, is its `digest_id`. It rewrites no row, and adds no table, so the copy order of the SQLite-to-Postgres copy is unchanged.

Slice E5 of proposal 0011 adds the keys `coordinator_compact_above_tokens` and `reuse_below_tokens` to `projects.economy`, each a whole number of tokens from 0 to 10,000,000, default 0 (off), with no migration ([coordinators.md](./coordinators.md#compaction)).

Slice E6 of proposal 0011 adds the key `preset` to `projects.economy`, `defaults` or `economy`, with no migration: the preset of the Models and tiers panel the owner applied last ([console-api.md](./console-api.md#project-settings-page)). It changes no behaviour and only names the starting point the panel's status shows.

Migration `0052_provider_windows_unattributed.sql` adds the partial index `provider_windows_unattributed` on `provider_windows (machine_id, provider, window_name, observed_at) WHERE subscription_id IS NULL`, on SQLite and Postgres, rewriting no row. The current windows of a machine on no account seek its unattributed readings through it instead of ranking every reading.

Migration `0054_session_tier.sql` adds `sessions.tier` (text, not null, empty by default), on SQLite and Postgres, rewriting no row: a constant default changes the catalog only. It is the tier a launch ran at, which slice E1 of [proposal 0011](../proposals/0011-economy.md) lets a launch name (migration 0058, below); rows from before it are empty. The spend-per-task ledger ([metrics.md](./metrics.md#spend-per-task)) reads it, with `issue_ref`, the launch's `for_lane`, `work_state` and `session_usage`, and groups an item's attempts by it. Nothing filters on it, so it adds no index.

Migration `0058_tier_reason.sql` (proposal 0011, slice E1) adds `sessions.tier_reason` and `project_roles.tier` (text, not null, empty by default), on SQLite and Postgres, rewriting no row. `sessions.tier` (0054) now holds the tier a launch resolved, `light`, `standard`, `deep` or `coordinator`, and `tier_reason` the coordinator's one line on why ([coordinators.md](./coordinators.md#tiers)); `project_roles.tier` binds a role to a tier ([roles.md](./roles.md#tiers)). The tier settings live in `projects.economy` (0057) as the keys `tiers`, `tier_choice`, `default_tier`, `risk_labels`, `bugs_first` and `bug_labels`, each checked as [coordinators.md, "Tier settings"](./coordinators.md#tier-settings) lists. Session reads select both session columns; nothing filters on them, so the migration adds no index.

Migration `0059_escalated_from.sql` (proposal 0011, slice E3) adds `sessions.escalated_from_lane_id` (nullable text, a foreign key to `sessions (lane_id)` `ON DELETE SET NULL`) and its partial index `sessions_escalated_from` (where it is not null), on SQLite and Postgres, rewriting no row. It is the lane of the failed attempt a launch escalates to a higher tier, set from `atc_launch`'s `escalates` in the launch transaction and kept by a relaunch ([coordinators.md](./coordinators.md#escalation)); it is null for every other launch and every existing row. The index serves the `ON DELETE SET NULL` when retention deletes a lane; session reads select the column and the ledger reads it ([metrics.md](./metrics.md#spend-per-task)). The escalation settings live in `projects.economy` (0057) as `escalation` and `escalate_after_review_rounds` ([coordinators.md, "Escalation settings"](./coordinators.md#escalation-settings)).

Migration `0038_idle_stop_retention.sql` adds `sessions.stop_keep_worktree` (boolean, default false). Automatic idle-stop requests set it; cancellation or relaunch clears it. The daemon persists `keep_worktree` on its ledger entry before stopping and exempts that entry from automatic cleanup, including after restarts. Explicit removals remain available. `session.worktree_kept` accepts reason `retained` for this policy.

Migration `0039_adopted_launch_ownership.sql` changes no schema. It gives every live observed `driven` session that descends from a launch (an ended managed lane of the same machine, provider and process key, ended as `process_gone` or `exited` with no stop requested, and created before it) the `worker` or on-demand role and the `coordinator_lane_id` of that lane, as an adoption does from this release ([worker-protocol.md](./worker-protocol.md#heartbeat)), so the kill switches, the idle-worker safeguard and a coordinator's commands select the sessions that an older console adopted.

Migration `0040_subscription_emails.sql` adds `subscriptions.email` (nullable text) and `subscriptions.owner_named` (boolean, default false). Existing rows whose name is not their provider's generated one ("Claude subscription N" or "Codex subscription N") become owner-named. A detection sets `email`; a rename sets `owner_named`, and an empty name clears it and generates a name again. The display rule lives in [metrics.md](./metrics.md#subscription-names). The migration adds no table, so the copy order of the SQLite-to-Postgres copy is unchanged.

Migration `0041_repository_checkout_path.sql` adds `repositories.checkout_path`, nullable with no default and a CHECK of its prefix (`~/` or `/`), and `machines.home`, filled from the home volume of each machine's checkpointed report, in both dialects ([Checkout paths](#checkout-paths)). Every repository starts without an owner path, and the rows of `repository_checkouts` stay as they are. Then it pins the checkouts in use, so no machine switches paths: for each machine that is not revoked and has a home, a directory that a session's launch item (`project.checkout_path`), a session's `cwd` or a `projects` volume of the report shows is evidence of use when it lies below `<home>/development/`. Its first two segments below that are `<owner>/<repo>`, and when they are the last two path segments of one of the repositories' URLs (once trimmed of `/` and `.git`; of the session's project when it names one), and that pair of machine and repository has no row, the migration adds the row `<home>/development/<owner>/<repo>`, the path that pair resolves to before the migration. Each dialect does it in one statement, with its own JSON functions. A directory elsewhere, such as the path of a row removed since, is no evidence.

Migration `0042_notice_subjects.sql` also adds `messages.notice_kind` (non-null text, empty by default): `acknowledgement` explicitly marks a console notice that asks a session to reply, and `input_waiting` marks a notice about unsent terminal input so its reply dialog warns that delivery may wait. Existing idle-worker warnings referenced by `idle_worker_watches.notice_id` are marked acknowledgement by ID, never by text. It adds `messages.about_lane_id` (nullable text, `REFERENCES sessions (lane_id) ON DELETE SET NULL`) and the partial index `messages_about`, which keeps the `SET NULL` of a deleted session cheap. It links each unrequested-end notice already in the owner's inbox, whose text has the fixed form `Worker <handle> (lane:<id>) on <machine> ended without a stop request`, to the session it names when that session exists; every other stored message names no session, so its Reply in the inbox is off ([messaging.md](./messaging.md#replies-to-notices-of-the-console)). The column needs no new table, so the copy order of the SQLite-to-Postgres copy is unchanged.

Migration `0046_linear_scope.sql` permits a NULL Linear tracker reference for viewer or explicit-project scope. No credential or issue storage is added. Validation still requires a team for the legacy team scope.

## Workstreams

A project's optional **workstreams** (streams), from slice W1 of [proposal 0012](../proposals/0012-workstreams.md): a named part of its work, selected by a tracker project (a Linear project), by a label, or by paths in the repository, with an optional notes file and an optional cap of workers. A project with no stream behaves as before, but for one line: the table holds no row of it and `sessions.stream_id` is NULL, and the Work page proposes its Linear projects as streams when its tracker reads Linear in scope `mine` or with explicit `projects` and `streams_from_tracker` is `propose`, the default; **Dismiss** silences a proposal ([work.md, "Streams"](./work.md#streams)). What the Work view does with streams is in [work.md, "Streams"](./work.md#streams).

```sql
CREATE TABLE workstreams (
  id                  TEXT    PRIMARY KEY,
  project_id          TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug                TEXT    NOT NULL,          -- ^[a-z][a-z0-9-]{0,31}$, not a reserved word of roles; checked in Go; never changes
  name                TEXT    NOT NULL,          -- 1 to 200 bytes, one line
  position            INT     NOT NULL,          -- the owner's order, 0 to n-1 without gaps; the first stream whose scope matches an item has it
  scope_kind          TEXT    NOT NULL DEFAULT 'none' CHECK (scope_kind IN ('none', 'tracker_project', 'label')),
  scope_ref           TEXT,                      -- tracker_project: a Linear project UUID in lowercase; label: the label; NULL for none
  paths               TEXT[]  NOT NULL DEFAULT '{}', -- at most 16 prefixes in the home repository, or <repository slug>:<prefix>
  notes_root          TEXT,                      -- the slug of one of the project's repositories or folders
  notes_path          TEXT,                      -- a .md file relative to notes_root; the console never reads it
  max_workers         INT     CHECK (max_workers >= 0), -- NULL: the project's cap alone; migration 0056 dropped the bound of 20
  lead                TEXT    NOT NULL DEFAULT 'none' CHECK (lead IN ('none', 'standing', 'on_demand')), -- none or, from W3 under standing_leads_allowed, standing; on_demand from W4a
  coordinator_lane_id TEXT    REFERENCES sessions (lane_id) ON DELETE SET NULL, -- a standing stream's coordinator (W3); the console writes it
  coordinator_adopted BOOLEAN NOT NULL DEFAULT false,
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug),
  CONSTRAINT workstreams_scope_ref_check CHECK ((scope_kind = 'none') = (scope_ref IS NULL)),
  CONSTRAINT workstreams_notes_check CHECK ((notes_root IS NULL) = (notes_path IS NULL))
);

ALTER TABLE sessions ADD COLUMN stream_id TEXT REFERENCES workstreams (id) ON DELETE SET NULL; -- set by launches from W2
CREATE INDEX sessions_stream ON sessions (stream_id) WHERE stream_id IS NOT NULL;
```

The project's stream settings are columns of `projects`. All are stored and validated from W1; each takes effect with the slice that reads it.

| Column | Values | Default | Read from |
|---|---|---|---|
| `streams_from_tracker` | `propose`: the Work page shows **Make a stream** for a Linear project no stream claims; `create`: the console makes the stream | `propose` | W1 |
| `stream_skip` | Linear project UUIDs, in lowercase, at most 100, that the Work page does not propose and `create` leaves alone | `{}` | W1 |
| `leads_allowed` | Whether the project's coordinator may start on-demand leads | true | W4 |
| `lead_depth` | 2 or 3 | 2 | W4 |
| `max_leads` | 1 to 12 | 3 | W4 |
| `max_leads_per_stream` | 1 to 4 | 1 | W4 |
| `standing_leads_allowed` | Whether a stream may have a standing coordinator | true | W3 |

A change of these columns alone moves no machine's desired state, which does not hold them.

**Rules checked in Go** (`400 invalid` naming the field):

- At most 12 streams a project. A slug free in the project and none of the reserved words of [roles.md](./roles.md#data); without one, the console makes it from the name (lowercase, every run of other characters one `-`, at most 32 bytes, `s-` before one that does not start with a letter, then `-2`, `-3` and so on when it is taken or reserved).
- Scope `none` with no paths is refused. `tracker_project` only while the project's tracker is `linear`, with a project UUID, and one stream per tracker project. `label` only with a tracker other than `none`, 1 to 64 bytes on one line, matched ignoring case.
- A path is relative, without an empty, `.` or `..` element, a backslash or a control character, at most 256 bytes; a `<repository slug>:` prefix names a repository of the project. Each path once.
- `notes_path` follows the `files` tracker reference's rules without a glob character ([work.md, "Trackers"](./work.md#trackers)), and `notes_root` names a repository or folder of the project; the two are set together.
- `max_workers` is empty (NULL) or a whole number from 0; a new stream's, and a change to a value other than the stored one, is at most the `project_worker_cap_max` setting, as a project's is ([Projects](#projects)), with a message that names the setting. The setting is read in the write's own transaction, as a project's is. A stream whose cap is above a lowered setting keeps it, and its other fields still save.
- `lead` is `none` or, from slice W3, `standing`, which is taken (on a create, or a change to it) only while the project's `standing_leads_allowed` is on; `on_demand` from slice W4a. A `lead` change while the stream names a coordinator, live or ended, is `409 stream_in_use` ([coordinators.md, "Streams"](./coordinators.md#streams)).
- `coordinator_lane_id` and `coordinator_adopted` are written only by the console.
- A position past the end appends; a move renumbers the others so the positions run from 0 without gaps.

**A tracker change** keeps the streams. A `tracker_project` stream of a project that no longer reads Linear matches no item, and Settings says so beside it.

**Deleting a stream** with a live session (its coordinator, or a session whose `stream_id` names it), or that names a coordinator at all (slice W3: release it first), is `409 stream_in_use`, naming the session. Ended sessions keep their history through `ON DELETE SET NULL`. Deleting a `tracker_project` stream, or changing its scope to another, adds its tracker project to `stream_skip`, so the Work page does not propose it and `create` does not make it again; so does **Dismiss** of a proposal (`POST /v1/projects/{project}/stream-skip`). Making a stream for that tracker project, by hand, with **Make a stream** or by changing a stream's scope to it, takes it off. A change that would add to a list that holds 100 already is refused with `409 stream_skip_full`, and writes nothing: the owner clears the list in Settings first.

**A session's stream** (slice W2). `sessions.stream_id` is set in the transaction that creates a launch's pending session, from the stream the launch names, and `session.launch_requested` records it; a relaunch keeps it (a stream deleted since cleared it, and the relaunch's prompt loses its block, [coordinators.md, "Opening prompts"](./coordinators.md#how-the-console-applies-this)), a role session launched with `for_lane` takes the served lane's, a nested session takes its parent's with its parent's project, and the process of a launch the console adopts again after the launch ended keeps the launch's. A session that moves to another project loses its stream, unless the move names the new project's (a nested session taking its parent's); a stream never outlives a change of its session's project. Resume here, discovery of an unrelated process and the owner's adoption set none ([coordinators.md, "Streams"](./coordinators.md#streams)). The launch locks the stream's row (`FOR UPDATE`) and checks it is the launch's project's, so a delete of the stream comes first and the launch is `404 not_found`, or comes after and is `409 stream_in_use`. W2 needs no migration.

**A session's lead** (slice W4a). `sessions.lead` is 1 for an on-demand lead, a session with the role `coordinator` that the project's coordinator launches into a stream, 2 for a sub-lead a lead launches into its own stream at `lead_depth` 3, and 0 for every other session ([coordinators.md, "Leads"](./coordinators.md#leads)). It is set in the transaction that creates the launch's pending session, and `session.launch_requested` records it as `lead`. A lead holds the coordinator role, yet the machine's cap and the project's launch rate count it, as they count a role session: their queries take `role NOT IN ('coordinator', 'driven') OR lead > 0`. `max_workers` and a stream's cap count workers only, so never a lead. Migration `0060_session_lead.sql` adds the column with its default in both dialects, rewriting no row.

A change of a stream moves the project's `updated_at`, which an open Work view reads to see its streams changed.

**Events** `stream.created`, `stream.updated` and `stream.deleted` ([Event catalog](#event-catalog)), with the owner as actor, or `system` for a stream the console makes from the tracker, with the changed fields; never the notes file's contents.

Migration `0055_workstreams.sql` creates `workstreams` and `sessions_stream`, adds `sessions.stream_id` (nullable, no default) and the seven project columns with their defaults, in both dialects, rewriting no row. The copy order of the SQLite-to-Postgres copy puts `workstreams` after `sessions`, and copies `sessions.stream_id` once every row is in.

## Configurable worktree roots

The `default_worktree_root` runtime setting defaults to `~/development/.worktrees`. The nullable `machines.worktree_root` overrides it per machine. A change bumps the affected desired revisions without rewriting lane paths. Root path validation, the places a root may not be, and inheritance follow terminal.md, “Worktrees”. A lane's persisted worktree is its `worktree_path` while `launch_spec` names it as `worktree.path` and its `worktree_state` is not `removed`; it belongs to the project `launch_spec.project.id` names, whatever `project_id` discovery sets.

Managed lane ownership and relaunch admission use the immutable `launch_spec.project.id`. Migration 0047 repairs existing managed sessions whose launch project exists, changing only `project_id`; relaunch restores that membership atomically with the next generation. Observed sessions and missing launch projects are unchanged.

## Attachment annotations

Migration `0064_annotations.sql` adds `annotations` in both dialects. Rows have
`id`, `attachment_id` (foreign key, cascade on deletion), `anchor` (`file`, `point`,
`quote`, `line`, or `page`), nullable `x`, `y`, `page`, `line`, `quote`, `text`,
`state` (`draft` or `sent`), `created_at`, `updated_at`, and nullable
`sent_message_id` (foreign key to messages, set null on deletion). Coordinates
are normalized to 0–1. Page and line numbers start at 1. Text is 1–2,000 UTF-8
bytes; quotes are at most 2,000 bytes. Drafts live in the console and expire with
their attachment. Sent notes are immutable. Database copies include annotations.

Changes emit `annotation.created`, `annotation.updated`, `annotation.deleted`,
or `annotation.sent`, with owner actor, console subject, annotation ID,
attachment ID and (for sent) message ID; never text, quotes or filenames.

## Message work item

Migration 0063 adds nullable `messages.item TEXT`, `messages.item_project_id TEXT REFERENCES projects(id)` and a partial index on `(item_project_id, item, created_at) WHERE item IS NOT NULL` in both dialects. The project is captured at send time and remains fixed. Nullable `sessions.work_item_project_id TEXT`, `work_item_generation INTEGER` and `work_item_ref TEXT` capture progress provenance. Project or task changes clear eligibility; implicit sends require the current project, generation and item to match a fresh progress report. Existing messages remain unlinked. New items follow the request item validation (200 bytes, UTF-8, one line).
