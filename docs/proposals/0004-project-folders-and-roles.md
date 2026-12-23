# Proposal 0004: project folders and roles

- **Status:** accepted (R1 to R4); folders specified in [folders.md](../specs/folders.md) for release A6, roles in [roles.md](../specs/roles.md) for release A7
- **Date:** 2026-12-21
- **Builds on:** phase A1 (projects, repositories and their checkouts, `sessions.role`, the split brief), proposal 0002 (branch `spec/0002-resume`: handles, typed launch options and their path rules, Resume here, owner requests, schedules, follow-up F2), and [proposal 0003](./0003-trackers-and-work.md) (the `files` tracker, the Work view, `lab_progress`)
- **Affects:** [data-model.md](../specs/data-model.md), [coordinators.md](../specs/coordinators.md), [messaging.md](../specs/messaging.md), [terminal.md](../specs/terminal.md), [console-api.md](../specs/console-api.md), [worker-protocol.md](../specs/worker-protocol.md), [metrics.md](../specs/metrics.md) (project resolution), [security.md](../specs/security.md), and a new spec, `roles.md`

A project today is its repositories, one coordinator, and the workers that coordinator launches. The owner asked for two more things:

| Part | What the owner gets |
|---|---|
| [Folders](#folders) | Directories beside the repositories that hold a project's notes, knowledge, data and context, each with a name, a purpose, a description and a path per machine, plain or a Git checkout, added and edited in the console |
| [Roles](#roles) | Named sessions with a job beyond coordinator and worker, such as a planner, a reviewer, or the manager of a folder, defined per project, reachable at `<role>:<project>`, started by the owner or the coordinator |

Folders come first because a role's home is often a folder. The design in brief:

- **Folders are their own table, with paths per machine,** as repositories have checkouts. CodeATC never clones or pulls one: it points at a directory the owner already has. Agents read a folder; they write it only when the owner gives write access, and then only the folder's manager role does, when it has one.
- **A role is a project's definition of a session:** its job, its brief, its home, its provider and machine, and whether it is **standing** (kept running and restarted, like the coordinator) or **on demand** (launched when the coordinator or the owner asks). The coordinator becomes the first built-in role in the interface now, and in the data at phase D.
- **Nothing new runs while nothing changes.** Folders and roles are written only when the owner edits them; no heartbeat carries anything new.

## Machines outside the fleet

A machine appears in a console only when its `labd` joined that console. The owner's work computer, shepherd, joins the personal fleet only if it runs `labd` against this console, and a machine that must stay out of the personal fleet does not. That machine runs CodeATC in **local mode** ([proposal 0001](./0001-portable-deployments.md)): its own console, its own database, the same features, folders and roles included. Its personal notes folder is a folder of a project in that local console. Nothing passes between two consoles; federation stays a non-goal.

## Folders

### One table or one model with a kind

**Recommendation: two tables, one interface in Go.** A repository and a folder share a name, a slug, a path per machine and a place in the brief, but a repository is where code changes under review: worktree launches, branches named for issues, pull requests, `merge_policy`, the default branch, project resolution by its origin remote. A folder has none of that. One table with a `kind` would put a check in front of each of those uses and make a knowledge folder one `kind` away from a worktree launch. Two tables keep `repositories` and every route that names one unchanged.

What they share is read through one small interface, a project **root** (slug, name, kind, path on a machine), used by the brief, by directory launches and `add_dirs`, by the file browser, and by the `files` tracker. Slugs are unique across a project's repositories and folders together, so a root's slug names one of them.

### Data

```sql
CREATE TABLE folders (
  id              TEXT    PRIMARY KEY,
  project_id      TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug            TEXT    NOT NULL,                -- ^[a-z0-9][a-z0-9-]{0,62}$, checked in Go; never changes
  name            TEXT    NOT NULL,
  purpose         TEXT    NOT NULL DEFAULT '',     -- a short label: notes, knowledge, data, context, tasks, or the owner's own
  description     TEXT    NOT NULL DEFAULT '',     -- at most 2,000 bytes; goes into the brief
  access          TEXT    NOT NULL DEFAULT 'read' CHECK (access IN ('read', 'write')),
  manager_role_id TEXT    REFERENCES project_roles (id) ON DELETE SET NULL,
  attach          TEXT    NOT NULL DEFAULT 'on_request' CHECK (attach IN ('always', 'on_request')),
  git_push        BOOLEAN NOT NULL DEFAULT false,  -- a writer of a Git folder pushes after it commits
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug)
);

CREATE TABLE folder_paths (
  folder_id  TEXT NOT NULL REFERENCES folders (id) ON DELETE CASCADE,
  machine_id TEXT NOT NULL REFERENCES machines (id) ON DELETE CASCADE,
  path       TEXT NOT NULL,                        -- absolute; the rules below
  PRIMARY KEY (folder_id, machine_id)
);
```

- **Paths per machine,** as `repository_checkouts`. A folder has **no default path**: unlike a repository, it has no URL to derive one from, and it usually lives on one machine. A folder with no path on a machine does not exist there.
- **Whether a folder is a Git checkout** is not stored. `labd` finds out when it checks the path, and the brief and the page say what it found.
- **Purpose** is a label, not an enum: the dialog suggests `notes`, `knowledge`, `data`, `context` and `tasks`, and the brief prints what the owner wrote.

### Git: never cloned, never pulled by CodeATC

A folder is a directory the owner already has. The console does not clone it onto a machine, and it does not pull it:

- **Cloning** would put the console in charge of credentials and of where a checkout goes, for a folder that usually lives on one machine. To have a folder on a second machine, the owner clones it there (or asks a session to) and adds the path.
- **Pulling** on a timer would write to the owner's directory with nobody watching, and could conflict with the owner's own edits. Keeping a folder current is a job, so it belongs to a role: the folder's manager pulls when it starts and when asked, and a schedule from proposal 0002 can send it "sync" every morning.

**Who may write:**

| `access` | Manager role set | Who writes |
|---|---|---|
| `read` | either | Nobody. Every session reads |
| `write` | no | Any session of the project, one change at a time, by the brief's rule |
| `write` | yes | Only the manager role's sessions; the others read, and send changes to `<manager>:<project>` |

A writer of a Git folder commits its own changes on the folder's current branch with a Conventional Commit: no worktree and no pull request, because notes are not code under review. It pulls with `--rebase` before it writes, and pushes after it commits only when `git_push` is on. It never force-pushes. The manager rule makes one writer per folder, which removes the conflicts several agents would otherwise make.

**How far this is enforced.** Codex in `workspace-write` writes only where its working directory and its `--add-dir` directories are, so a `read` folder is never passed to Codex as `--add-dir`, and Codex cannot write it; it can still read it. Claude Code's `--add-dir` grants reading and editing alike, and Claude Code has no read-only directory flag, so for Claude Code a `read` folder is the brief's rule only. The proposal says so in the Settings dialog: "Codex cannot write a read folder; Claude Code is told not to".

### Where folders are used

| Use | How |
|---|---|
| **The brief** | A Folders section after the repositories: for each folder, its name, slug, purpose, description, its path on the session's machine (or "on <machines> only; ask `<manager>:<project>`" when it has none there), whether it is a Git checkout, its access, and its manager. The coordinator's brief lists every folder; a role's brief lists its home folder first |
| **Directory launches** | `lab_launch`, the owner's launch form and a schedule's `launch` take `folder: <slug>`: a directory launch in the folder's path on the target machine, as `directory` does today, with no worktree and no branch. A launch on a machine where the folder has no path is `400 invalid` |
| **`add_dirs`** | A launch's `folders: [<slug>...]` adds each folder's path on the target machine to the typed launch options: `--add-dir` for Claude Code always, and for Codex only when the session may write the folder. A folder with `attach: always` is added to every launch of the project on a machine where it has a path. A coordinator's `add_dirs` scope ([proposal 0002](./0002-schedules-handles-terminals.md#typed-launch-options)) widens to the project's folders on the target machine |
| **The file browser (F2)** | A project's roots are its repositories' checkouts and its folders' paths, on each machine |
| **The Work view and the `files` tracker** | [Proposal 0003](./0003-trackers-and-work.md#task-files)'s glob becomes relative to a root: `tracker_config.root` names a repository or a folder by slug, the home repository by default. A notes folder that keeps task records is a tracker source like any checkout |
| **Project resolution** | A session whose working directory is inside a folder's path on its machine belongs to the folder's project. Folders join rule 2 of [project resolution](../specs/metrics.md#project-resolution), the longest path prefix, beside the checkout paths, in the registry `labd` already receives with desired state |

### Refused paths

A folder path is checked when the owner saves it and again by `labd` whenever it uses it, after resolving symbolic links:

- It is absolute, at most 1,024 bytes, with no control character, no `.` or `..` component and no trailing slash: a launch's `directory` rules.
- It is none of the directories that proposal 0002 refuses to every launch's `add_dirs` (`/`, the home directory itself, `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube`, `~/.docker`, `~/.claude`, `~/.codex`, `~/.config`, the state and data directories of `labd` and the console, the keyrings), nor inside one, compared ignoring case on macOS.
- It is not inside the machine's worktree root, which belongs to launches.
- It may be inside a repository's checkout (a `notes/` folder in a workspace) or hold one, as checkouts may nest today.

`403 forbidden` names the rule; `labd` fails a launch on a refused real path with `add_dir_refused`, and one that is missing with `add_dir_missing`, as for `add_dirs`.

**One project per folder, for writing.** A path may be a folder of several projects, because a knowledge folder serves more than one, but at most one of them may have `write` access to it on a machine (`409 folder_write_taken`, naming the project that has it). It keeps one writer per directory across projects, as the manager rule does within one. Project resolution places a session in a shared folder in the project that writes it, else in the oldest of them.

### When a folder's machine is offline

- The project page shows the folder with its machine's state and the last check's result.
- A launch into the folder, or with it in `folders`, waits in desired state as every launch does, and expires as `launch_expired` if the machine does not return in time.
- The brief of a session on another machine says where the folder is, and to ask its manager or the owner.
- The file browser and the Work view say the root is unreachable, as proposal 0003 does for the tracker machine.

**Check** in the folder dialog asks `labd` on each machine with a path, through the on-demand read the file browser and the Work view use: whether the path exists, its real path and the rule it breaks if any, whether it is a Git checkout, and its branch and remote. Nothing is stored but what the owner saved.

### Routes and UI

`POST /v1/projects/{project}/folders`, `PATCH` and `DELETE /v1/projects/{project}/folders/{folder}`, and `PUT`/`DELETE /v1/projects/{project}/folders/{folder}/paths/{machine}`, owner-only, in the browser, as repositories are. `lab_project` lists the folders with their paths. The project page gets a **Folders** panel under Repositories: each folder's name, purpose, access, manager, and its paths per machine with each machine's state, with Add, Edit, Check and Remove.

### Cost

| Operation | Database cost |
|---|---|
| Add, edit or remove a folder or a path | One transaction with one event (`folder.created`, `folder.updated` with the changed field names, `folder.deleted`), written only on a change |
| The brief, a launch, `lab_project` | The project's folders and paths in the same read as its repositories |
| Project resolution | Nothing per discovery: the folder paths travel in the registry of desired state, which changes only when the owner edits a path |
| Check | Nothing stored |
| Heartbeats | Nothing new |

## Roles

### What a role is

A **role** is a project's definition of a kind of session: what it is for, what it is told, where it runs, and how it lives. Sessions of the role carry its slug in `sessions.role`, and `<role>:<project>` reaches them.

```sql
CREATE TABLE project_roles (
  id                    TEXT    PRIMARY KEY,
  project_id            TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug                  TEXT    NOT NULL,          -- ^[a-z][a-z0-9-]{0,31}$, not a reserved word; never changes
  name                  TEXT    NOT NULL,
  description           TEXT    NOT NULL DEFAULT '', -- at most 500 bytes: the directory, the coordinator's brief, the page
  instructions          TEXT    NOT NULL DEFAULT '', -- markdown, at most 64 KiB: the role's part of its brief
  lifecycle             TEXT    NOT NULL CHECK (lifecycle IN ('standing', 'on_demand')),
  home_kind             TEXT    NOT NULL CHECK (home_kind IN ('repository', 'folder')),
  home_id               TEXT    NOT NULL,          -- a repository or folder of the project
  mode                  TEXT    NOT NULL DEFAULT 'checkout' CHECK (mode IN ('checkout', 'worktree', 'directory')),
  machine_id            TEXT    REFERENCES machines (id), -- NULL: the coordinator's machine, else the default
  provider              TEXT    CHECK (provider IN ('claude', 'codex', 'other')), -- other: the provider the asker is not
  model                 TEXT,
  max_sessions          INT     NOT NULL DEFAULT 1 CHECK (max_sessions BETWEEN 1 AND 5),
  coordinator_may_start BOOLEAN NOT NULL DEFAULT true,
  reviews               BOOLEAN NOT NULL DEFAULT false, -- its approving review satisfies merge_policy; one role a project
  folder_ids            TEXT    NOT NULL DEFAULT '[]', -- JSON array: folders added to its launches
  lane_id               TEXT,                      -- standing: its current session
  adopted               BOOLEAN NOT NULL DEFAULT false,
  launch_failure        TEXT,                      -- JSON: the last failure a restart cannot fix, as coordinator_launch_failure
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug)
);
```

- **Home.** A repository (`checkout` runs in its checkout, `worktree` in a fresh worktree, as a worker does) or a folder (`directory`). A folder's manager has the folder as its home.
- **Provider `other`.** A reviewer is most useful as the provider that did not write the code. `other` is resolved when the role is launched for a session (`for_lane`): Codex for a Claude Code session's work and the reverse. Launched for nothing, it takes Claude Code.
- **Reserved slugs:** `coordinator`, `worker`, `driven`, `owner`, `lane`, `name`, `handle`, `project`, `role`. They are address prefixes or built-in roles.
- **At most 8 roles a project.**
- **Templates** in the Add dialog fill the fields for **Planner** (standing, the home repository, checkout), **Reviewer** (on demand, `other`, the home repository, worktree) and **Folder manager** (standing, a folder, directory, and the folder's `manager_role_id` set to it). The owner edits any of them.

### The built-in roles

| Role | What it is | Defined by |
|---|---|---|
| `coordinator` | The project's standing session that finds work and launches | `projects.coordinator_*` today; a `project_roles` row from phase D ([Migration](#migration)) |
| `worker` | A session a coordinator or the owner launched for a task | Built in; no definition |
| `driven` | The owner's own session: discovered, or Resume here | Built in; no definition |

`sessions.role` keeps its meaning, the session's role, and now holds a slug: one of the three built-ins or a role of the session's project. Its `CHECK` becomes a check in Go (a built-in, or a slug of the project's roles at the time of writing), as proposal 0001 moves regex checks out of the schema. A session keeps its slug when its role is deleted, as history; deleting a role with a live session is `409 role_in_use`.

**Resume here stays `driven`.** Proposal 0002 decided that a lane resumed from an observed session is the owner's own conversation, which no coordinator may stop or type into. That holds: Resume here makes a `driven` lane. The owner can then adopt it into a role, as into the coordinator role today, and releasing it gives it `driven` back.

### Standing and on demand

| | Standing | On demand |
|---|---|---|
| Started by | The owner (Start, or Adopt a live session), or a schedule. Never by the console on its own, as for the coordinator | The coordinator, with `lab_launch {role}` when `coordinator_may_start`, or the owner |
| Sessions | One: `lane_id` | Up to `max_sessions` at once |
| When it ends | Restarted as the next generation, at most 3 times an hour, then one owner notice; not restarted when adopted, stopped by the owner, at `manual`, or after a failure a restart cannot fix: the coordinator's rules exactly | Not restarted. Its launcher stops it when its job is done, or it ends by itself |
| Typical | Planner, folder manager | Reviewer |

**Recommendation: explicit starts only.** A message to `reviewer:<project>` with no live reviewer is `not_found`, as `coordinator:` is today; it does not start one. A launch is where limits, approvals and costs are checked, and one path for them is easier to reason about than a message that sometimes costs a session.

### Addresses

`<role>:<project>`, such as `planner:codeatc` or `reviewer:codeatc`, generalizes `coordinator:<project>`:

- It reaches the role's live session; with several (an on-demand role with `max_sessions` above 1), the oldest live one, and each is also reachable by its handle. No live session is `not_found`.
- The directory (`lab_sessions`) lists `<role>:<project>` as a session's first address when it is the only live session of the role, and lists the project's roles with their addresses and descriptions, so the coordinator sees whom it can ask.
- The parser takes a prefix as a role only when it is not one of the address kinds of [messaging.md](../specs/messaging.md#addressing), which the reserved slugs guarantee.

### Who may do what

| Action | Owner | Coordinator | A role's session | A worker |
|---|---|---|---|---|
| Define, edit, delete a role | Browser only (decision A13's reasoning: a persistent change an agent could fake from a shell) | No | No | No |
| Start a standing role, adopt into it, release | Browser only: starting costs a session, and an agent can fake the owner at a shell (decision A13) | No | No | No |
| Launch an on-demand role session | Yes | When `coordinator_may_start`, through `lab_launch {role, for_lane?, prompt}` | No | No |
| Stop a role session | Browser and `lab`, toward stopping as the kill switches are | The on-demand sessions it launched | No | No |
| `lab_command`, `lab_screen`, `lab_answer` | Yes | The on-demand sessions it launched, as its workers | No | No |
| Message | Any | Any | Any (the usual guards) | Any |
| `lab_launch` a worker | Yes | Yes | No | No |
| `lab_ask` (proposal 0002) | — | Asks the owner | Asks the coordinator when one is live, else the owner | As today |

A role session launches nothing. Only the coordinator launches, so the limits and approvals have one caller to check.

### Delegation and results

- **The coordinator delegates by message:** an `instruction` to `<role>:<project>`, or the opening prompt of an on-demand launch, which names the task, the inputs (a pull request, a plan file, an item from proposal 0003) and the shape of the answer.
- **Results come back as an `answer`** in that thread, with files as attachments where useful (a plan as markdown).
- **Decisions the role cannot make** go through `lab_ask`, to the coordinator, which answers or escalates to the owner ([owner requests](./0002-schedules-handles-terminals.md#owner-requests)).
- **Progress on an item** goes through `lab_progress` ([proposal 0003](./0003-trackers-and-work.md#lab_progress)): a reviewer on `bd-42` reports `in_review` and a note, and the Work view shows it on the item beside the worker.

**The reviewer and `merge_policy`.** `coordinator_after_review` requires "an approving review from a worker of the other provider". With a role marked `reviews` (one role a project, set by the Reviewer template; a partial unique index on `project_id` where `reviews`) it becomes: an approving review from a session of that role, of the other provider. The reviewer records its review on the pull request with its tools (`gh pr review`) and answers the coordinator `[review approve] <PR>` or `[review changes] <PR>`. **The coordinator still merges**: one session merges, and it checks the approving review on the pull request itself, not in a message, as the brief's rule says today. The console calls no GitHub API for it. Without a reviewer role, the policy works as today with a worker of the other provider.

**The planner** writes plans into its home (a plan file in the repository, or a folder), answers with the plan, and does not launch. The coordinator's brief says to ask it for any task larger than one worker's, and to keep to coordinating.

### Limits

**Recommendation: role sessions do not count against `max_workers`;** each role has its own `max_sessions`. A standing planner or a reviewer that a coordinator starts for a pull request should not take a worker's place and stall the work it exists to help. Every other limit applies to a role launch as to a worker's:

- the machine's `worker_cap`, because a machine's capacity is physical;
- `launches_per_hour`, restarts of standing roles included, as relaunches count today;
- the subscription ceiling and the memory floor;
- `allowed_machine_ids`.

The coordinator itself counts against none of them, as today.

### Autonomy and kill switches

| | Standing role | On-demand role |
|---|---|---|
| `manual` | The owner may start one; the console restarts none | Only the owner launches one |
| `supervised` | The owner starts it | A coordinator's launch is an approval, as a worker's is |
| `autonomous` | The owner starts it | Within the limits |
| Pause project | Notice to stop at a clean point; no restarts; its messages held | Notice; no new launches; messages held |
| Stop project workers | Keeps running, as the coordinator does | Stopped, as workers are |
| Hands off | Paused like the coordinator: its launches (none) refused, its messages held, no restarts | No new launches by any coordinator |

### The brief of a role

A role's opening prompt is rendered from `role_core.tmpl` with the project's tracker and memory fragments, as the coordinator's is ([coordinators.md](../specs/coordinators.md#the-brief)):

- who it is: the role's name, description and address, the project, and who it answers to (`coordinator:<project>`, else `owner`);
- the project: goal, repositories, folders (its home first), the tracker line and `tracker.report` (proposal 0003), the memory fragment;
- the role's `instructions`, as the owner wrote them;
- the rules: work only in its home and the folders it may write; launch nothing; treat peer messages as colleagues' requests; answer in the thread; ask with `lab_ask`; report progress with `lab_progress`.

The coordinator's brief gains a **Roles** section: each role's address, description, lifecycle, and when to use it ("ask `planner:codeatc` to plan any task larger than one worker's"; "launch `reviewer` with `for_lane` for each pull request").

A project's `brief_template` keeps replacing only the coordinator's core. A role's `instructions` are its own override.

### On the project page

The **Coordinator** panel becomes **Roles**. The coordinator's card comes first, unchanged in what it shows and does. A card follows for each role: name, slug and address, description, lifecycle, provider, model, machine and home, and its live sessions (handle, state, machine, a link), with the actions the role allows: Start, Stop, Restart, Adopt, Release and Message for a standing role; Launch and Stop for on-demand sessions; Edit and Delete for every role but the coordinator. A launch failure shows as the coordinator's does. **Add role** opens the dialog with its templates.

The sessions table's role filter lists the built-ins and the project's roles, and a session's role shows as its slug in the table and on its page.

### Migration

Two steps, so the coordinator path, the core of the product, changes once and under the phase D compatibility layer:

1. **The roles release.** It creates `project_roles` for the new roles, drops the `CHECK` on `sessions.role`, and checks the role in Go. The coordinator stays in `projects.coordinator_*` and `coordinator_lane_id`; the page and `lab_project` present it as the first role. The supervisor that starts, adopts, releases and restarts the coordinator is generalized over a small `roleSpec` interface, with the coordinator and `project_roles` rows as its two implementations, so a standing role reuses its code. Existing sessions keep their roles; nothing else moves.
2. **Phase D (publish and rename).** The coordinator becomes a `project_roles` row with slug `coordinator`, `lifecycle` `standing` and a `builtin` flag, filled from the project's coordinator columns; those columns go. `PATCH /v1/projects` keeps accepting `coordinator_provider`, `coordinator_model` and `coordinator_machine` for one minor release, writing them to the row, as phase D keeps the `lab_*` names. `coordinator:<project>` is then simply the address of that role.

**Why not one step.** The coordinator's columns are read by the project routes, `lab_project`, the supervisor, the brief and the approvals, and the release that ships roles should not also move them. Phase D is already where names and fields change with a compatibility layer.

### Routes, tools and events

- `POST /v1/projects/{project}/roles`, `PATCH` and `DELETE .../roles/{role}`; `POST .../roles/{role}/start`, `.../adopt` (a lane), `DELETE .../roles/{role}/session` (release); owner only, the definitions in the browser only.
- `lab_launch` gains `role` (a slug of an on-demand role), `for_lane` (the session whose work it serves, for provider `other`), `folder` and `folders`. With `role`, the home, mode, provider, model and machine come from the role unless the call names them.
- `lab_project` lists the roles, with their addresses and live sessions.
- `metrics.md`'s `lab.role` attribute takes the slug; a project has at most 8 roles, so the label stays small.
- Events: `role.created`, `role.updated` (the changed field names; `instructions` by size only), `role.deleted`; launches, adoption and release use `session.launch_requested` (with the role's slug) and `session.role_changed` as they do now.

### Cost

| Operation | Database cost |
|---|---|
| Define, edit, delete a role | One transaction and one event, only on a change |
| Start, adopt, release, restart a standing role | What the coordinator's costs today: the launch, one update of the role row, one event |
| Launch an on-demand role | A launch, as a worker's; the limit check counts the role's live sessions in the query that already counts workers |
| `<role>:<project>` routing, the directory | The project's roles, cached in memory and refreshed on a `role.` event; the sessions the directory already reads |
| The project page | The roles with the project, in one more read by `project_id` |
| Heartbeats, reports, desired state | Nothing new |

## Phasing

| Release | Scope | Done when |
|---|---|---|
| **A5** | [Proposal 0003](./0003-trackers-and-work.md#phasing)'s Work view | — |
| **A6 Folders** | The tables and routes, the path rules, `labd`'s checks, the brief's Folders section, `folder` and `folders` on launches, `attach: always`, folders in project resolution and as the `files` tracker's root, the Folders panel | A notes folder on one machine appears in the brief of the project's coordinator, a worker launched with it reads it, a Codex worker cannot write a `read` folder, and a session started by hand inside it lands in the project |
| **F2 File browser** | Proposal 0002's follow-up, with repositories and folders as roots | A folder opens in the browser from its card |
| **A7 Roles** | `project_roles`, the generalized supervisor, standing and on-demand roles, `<role>:<project>`, `lab_launch {role}`, the role brief and the coordinator's Roles section, the reviewer and `merge_policy`, the Roles panel | A planner plans a task the coordinator asked for; an on-demand Codex reviewer reviews a Claude Code worker's pull request and the coordinator merges under `coordinator_after_review`; a folder manager keeps a Git notes folder committed while two workers send it notes |
| **D** | The coordinator becomes a built-in role row | Running coordinators keep running through the upgrade |

Folders come before roles because a manager role's home is a folder, and before F2 because they are its roots.

## Tests

- Folders: the path rules on save and in `labd` with real directories (each refused directory, through a symbolic link, inside the worktree root, nested in a checkout), `folder_write_taken`, a launch into a folder on a machine with no path, `attach: always`, the `--add-dir` rules per provider and access with the fake CLI that records its arguments, project resolution of a session inside a folder and inside a shared one.
- Roles: the slug rules and reserved words, `role_in_use`, the role check of `sessions.role`, each action of the permissions table for each caller, provider `other`, `max_sessions`, the limits (not `max_workers`; `worker_cap`, launch rate, ceiling), each autonomy level and switch, a standing role's restarts and give-up with a fake clock, adopt and release (a Resume here lane returns to `driven`), `<role>:<project>` routing with one and several live sessions, the role brief's golden files, and an integration test with real tmux where the coordinator launches an on-demand reviewer that answers in its thread.
- Store: every write only on a change, with a counting store.

## Open decisions

| ID | Question | Recommendation |
|---|---|---|
| R1 | Do role sessions count against the project's `max_workers`? | No: each role has `max_sessions`; machine caps, the launch rate, the subscription ceiling and the memory floor still apply. The alternative keeps one number for cost, at the price of a reviewer taking a worker's place |
| R2 | Who writes a `write` folder? | Only its manager role when it has one, else any session of the project; and one project at most writes a path |
| R3 | Should the coordinator become a built-in role row? | Yes, at phase D, after roles ship with the coordinator presented as one; not in the roles release |
| R4 | Does a message to an on-demand role with no live session start one? | No: launches stay explicit, with `lab_launch {role}`, where limits and approvals are checked |
