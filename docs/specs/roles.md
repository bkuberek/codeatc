# Roles

A project's **roles** are named kinds of session with a job beyond coordinator and worker: a planner that plans, a reviewer that reviews pull requests or branches, the manager of a folder. The coordinator asks the planner to plan and the reviewer to review, so it can keep to coordinating. Each role is defined per project, reachable at `<role>:<project>`, and started by the owner or, for an on-demand role, by the coordinator. This spec is release A7 of [proposal 0004](../proposals/0004-project-folders-and-roles.md#roles), with the owner's decisions R1 to R4.

| Part | What it gives |
|---|---|
| [Data](#data) | `project_roles`, migration 0020, and the role check of `sessions.role` |
| [Built-in roles](#built-in-roles) | `coordinator`, `worker` and `driven`, and the coordinator presented as a role |
| [Standing and on demand](#standing-and-on-demand) | How each kind starts, ends and restarts; adopt and release |
| [Role launches](#role-launches) | Where a role session runs, with what, and what `atcd` needs |
| [Addresses](#addresses) | `<role>:<project>` and the directory |
| [Who may do what](#who-may-do-what) | The owner, the coordinator, a role's session and a worker |
| [Limits](#limits), [Autonomy and kill switches](#autonomy-and-kill-switches) | What binds a role launch (R1) |
| [Folders and their manager](#folders-and-their-manager) | `manager_role_id` and who writes a `write` folder (R2) |
| [The brief](#the-brief) | The role brief, the coordinator's Roles section, the reviewer and `merge_policy` |
| [`atc_launch {role}`](#atc_launch-role) | The coordinator's launch of an on-demand role |
| [Routes](#routes), [UI](#ui), [Events](#events), [Database cost](#database-cost) | The owner's side |

## Launch effort

Roles store `effort` beside `model` (empty means the CLI's default); create, update and start expose it. Effort follows the chosen provider's values in terminal.md. A role with `other` or `random` stores only values accepted by both providers; a provider selected at launch validates again. Like model, coordinator effort overrides require `coordinator_chooses`; absent overrides use the role's effort. The role dialog places effort beside model and hides both when the coordinator chooses.


## Tiers

Proposal 0011, slice E1 ([coordinators.md](./coordinators.md#tiers)). Migration `0058_tier_reason.sql` adds `project_roles.tier` (text, not null, empty by default): a role may be bound to one of the project's tiers, `light`, `standard` or `deep`, instead of a model and an effort of its own; anything else is `400 invalid`. Create, update and the role's JSON carry `tier`; `atc_project` shows it, and the role dialog has a **Tier** select beside Model and Effort, hidden with them while the coordinator chooses. A role whose provider the coordinator chooses has no tier.

A role's **binding** for the provider a launch resolves is its own model and effort, field by field, then its tier's entry for that provider; so a tier's change in Settings reaches a role bound to it. A launch resolves:

- **A bound role** (`coordinator_chooses` false) keeps its binding. A coordinator's launch that names a tier other than the role's, whose entry differs from the binding in model or effort, is refused `400 invalid`, naming the role's binding and the tier's; a tier that matches it is accepted, so a coordinator that always names a tier is not refused for it. A model or effort that differs from the binding is refused as before.
- **A `coordinator_chooses` role**, and every owner's launch, resolves the launch's explicit `model` and `effort` first, then the tier it names, then the role's binding. A model or effort it names that differs from the named tier's entry, or, with no tier named, from the binding of a role bound to a tier, is recorded as `tier_override`. With `tier_choice` `fixed`, a coordinator's launch of such a role that names a model or effort other than the default tier's entry is refused `400 invalid` ([coordinators.md](./coordinators.md#tiers)).
- **The reviewer, with `review_sizing` on** ([coordinators.md](./coordinators.md#review-sizing)): a launch of the role marked `reviews` with `for_lane` that names no tier, or names the `for_lane` session's own, takes the `for_lane` session's tier (`light`, `standard` or `deep`), by the rules above: a `coordinator_chooses` role runs at it, a role bound to a tier runs at it in place of its own tier (so a coordinator's model, effort or tier is checked against that tier's entry), and a role bound to its own model and effort keeps them. A launch that names a model and no tier is not sized: the named model wins, and the rest comes from the role as before. Sizing comes before the bound-role checks, and a supervised launch's approval holds the sized tier with the model and effort, so approving it sizes it again the same way. The owner's start and `atc launch --role` are sized by the same rules. With the setting off, or a `for_lane` session with no such tier, nothing changes.

The session records the tier the launch named, else the role's (empty for neither), and the coordinator's `tier_reason`. A tier's effort is a default: on a machine whose `atcd` cannot apply an effort, the role's launch runs at the CLI's default effort and `session.launch_requested` records `tier_effort_dropped` (the role's own effort is refused there as before).

## Data

```sql
CREATE TABLE project_roles (
  id                    TEXT    PRIMARY KEY,
  project_id            TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug                  TEXT    NOT NULL,          -- ^[a-z][a-z0-9-]{0,31}$, not a reserved word, checked in Go; never changes
  name                  TEXT    NOT NULL,
  description           TEXT    NOT NULL DEFAULT '', -- at most 500 bytes: the directory, the coordinator's brief, the page
  instructions          TEXT    NOT NULL DEFAULT '', -- markdown, at most 64 KiB: the role's part of its brief
  lifecycle             TEXT    NOT NULL CHECK (lifecycle IN ('standing', 'on_demand')),
  home_kind             TEXT    NOT NULL CHECK (home_kind IN ('repository', 'folder')),
  home_id               TEXT    NOT NULL,          -- a repository or folder of the project, checked in Go
  mode                  TEXT    NOT NULL DEFAULT 'checkout' CHECK (mode IN ('checkout', 'worktree', 'directory')),
  machine_id            TEXT    REFERENCES machines (id) ON DELETE SET NULL, -- configured + NULL: coordinator; choose + NULL: no fixed machine
  machine_choice        TEXT    NOT NULL DEFAULT 'configured' CHECK (machine_choice IN ('configured', 'choose')), -- migration 0034
  provider              TEXT    NOT NULL DEFAULT 'claude' CHECK (provider IN ('claude', 'codex', 'other', 'random')),
  effort                TEXT    NOT NULL DEFAULT '', -- migration 0026; the launch effort
  model                 TEXT    NOT NULL DEFAULT '', -- empty: the CLI's default
  max_sessions          INT     NOT NULL DEFAULT 1 CHECK (max_sessions BETWEEN 1 AND 5),
  coordinator_may_start BOOLEAN NOT NULL DEFAULT true,
  coordinator_chooses   BOOLEAN NOT NULL DEFAULT false, -- on-demand only
  reviews               BOOLEAN NOT NULL DEFAULT false, -- its approving review satisfies merge_policy; one role a project
  folder_ids            TEXT[]  NOT NULL DEFAULT '{}',  -- folders of the project added to its launches
  lane_id               TEXT,                      -- standing: its current session; NULL: none
  adopted               BOOLEAN NOT NULL DEFAULT false, -- standing: the owner adopted lane_id, which the console does not restart
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug)
);

CREATE UNIQUE INDEX project_roles_reviewer ON project_roles (project_id) WHERE reviews;
```

Migration `0020_roles.sql` creates the table, empty, drops the `CHECK` on `sessions.role` (`sessions_role_check`), and gives `folders.manager_role_id` its foreign key (`REFERENCES project_roles (id) ON DELETE SET NULL`), which every existing row passes, since no route set the column before. No existing row changes. Migration `0024_role_provider_choice.sql` adds `coordinator_chooses` with default false and widens the provider check to include `random`. SQLite rebuilds the table while preserving rows, indexes, and incoming and outgoing foreign keys; Postgres replaces the provider check.

- **Slug.** `^[a-z][a-z0-9-]{0,31}$`, never one of the reserved words `coordinator`, `worker`, `driven`, `owner`, `lane`, `name`, `handle`, `project` and `role` (address prefixes and built-in roles), unique within the project, and never changes (`400 invalid`). A project has **at most 8 roles** (`400 invalid`).
- **Name** is 1 to 200 bytes on one line; **description** at most 500 bytes on one line; neither holds a control character (Unicode category Cc: the C0 and C1 controls, tab and DEL included); **instructions** at most 64 KiB of text. Each is stored trimmed.
- **Home.** `home_kind` `repository` names one of the project's repositories, with `mode` `checkout` (its checkout on the machine) or `worktree` (a fresh worktree, as a worker's); `folder` names one of its folders, with `mode` `directory` (the folder's path on the machine). Any other pairing is `400 invalid`. A home the project lacks, or a folder in `folders` it lacks, is `404 not_found`. Deleting a role's home repository or folder is `409 role_in_use`, naming the role.
- **Machine choice.** Migration `0034_role_machine_choice.sql` adds `machine_choice`, default `configured`, preserving every existing role. `configured` uses `machine_id` when set and the coordinator’s machine otherwise. `choose` requires `machine_id` NULL and is independent of the provider’s `coordinator_chooses`. The API accepts `machine_choice` on create and patch and returns it in role views. Settings offers a Machine select: The coordinator’s machine, Coordinator chooses, then each named machine. Switching to Coordinator chooses clears `machine`; switching back sets `machine_choice` to `configured`.
- **Machine.** `machine_id` in configured mode names where a role session runs unless the launch names another; `NULL` with `machine_choice=configured` is the coordinator's machine (the project's `coordinator_machine_id`, the `default_coordinator_machine` setting, or the only live machine), as a coordinator's start resolves it.
- **Provider.** `claude`, `codex`, `random`, or `other`. `other` means the provider that did not write the work the session serves. `other` is resolved at each launch: with `for_lane` ([atc_launch {role}](#atc_launch-role)), Codex for a Claude Code lane and Claude Code for a Codex lane; launched for nothing, Claude Code.
- **Random provider.** `random` resolves independently at each new launch to `claude` or `codex`, each with probability 1/2, using an injectable random source. While the project's [budget guard](./coordinators.md#budget-guard) is on with `provider_by_headroom`, it resolves instead to the provider furthest behind pace on the machines the project may use, and draws only when that cannot tell them apart. Launches record the resolved provider. Supervised approvals store this choice and do not draw again when approved. A standing role with `random` matches either provider of its ended lane: a restart keeps that lane and its provider.
- **`coordinator_chooses`** defaults to false and is valid only for on-demand roles. True on a standing role is `400 invalid`, including a lifecycle change to standing unless the same patch clears it. When true, the coordinator may choose `claude` or `codex` and a model per launch; omitted values fall back to the role. When false, an explicitly named provider must equal the resolved role provider, and an explicitly named model must equal the role model, or the launch is `400 invalid` with a message naming the bound field. For a `random` role, an explicitly named provider is always `400 invalid`, before any random draw, with a message saying the role picks its provider at random; only an approval’s already-resolved provider is accepted. Owner launches are unaffected.
- **`max_sessions`** (1 to 5) bounds the role's live sessions at once, whoever launches them. A standing role has one session at a time, whatever it says.
- **`reviews`** marks the project's reviewer: at most one role a project (`409 conflict` from the index, as `400 invalid` naming the role that has it).
- **`folder_ids`** are folders of the project, at most 8, no two alike, added to each launch of the role as a launch's `folders` ([folders.md](./folders.md#launches)). Deleting a folder removes it from every role's list in the same transaction.
- **`lane_id` and `adopted`** are a standing role's current session, as `coordinator_lane_id` and `coordinator_adopted` are the coordinator's. Only the console writes them: a start, an adoption, a release, and letting go of an adopted session that ended. An on-demand role keeps neither: its sessions are the live sessions with its slug.
- **No launch failure column.** A standing role's last launch failure is read from the events once per generation and kept in memory, as the coordinator's is ([coordinators.md](./coordinators.md#how-the-console-applies-this), Restart): nothing is written for it.

**The role of a session.** `sessions.role` holds a slug: one of the three built-ins, or a role of the session's project. The `CHECK` becomes a check in Go when the role is written (a launch, an adoption, a release): a built-in, or the slug of one of the project's roles at the time of writing (`400 invalid` otherwise). A session keeps its slug when its role is deleted, as history; deleting a role with a live session is `409 role_in_use`.

## Built-in roles

| Role | What it is | Defined by |
|---|---|---|
| `coordinator` | The project's standing session that finds work and launches | `projects.coordinator_*`, as today ([coordinators.md](./coordinators.md)); a `project_roles` row from phase D (decision R3) |
| `worker` | A session a coordinator or the owner launched for a task | Built in; no definition |
| `driven` | The owner's own session: discovered, or Resume here | Built in; no definition |

The coordinator stays in `projects.coordinator_*` and `coordinator_lane_id` in this release (R3). The project page and `atc_project` present it as the first role, and the coordinator's brief lists the other roles. Resume here makes a `driven` lane, as before; the owner can adopt it into a standing role, and releasing it gives it `driven` back.

## Standing and on demand

| | Standing | On demand |
|---|---|---|
| Started by | The owner, from the project page (Start, or Adopt a live session). Never by the console on its own judgment | The owner, from the project page or with `atc launch --role`, and the coordinator with `atc_launch {role}` when `coordinator_may_start` |
| Sessions | One: `lane_id` | Up to `max_sessions` at once |
| When it ends | Restarted as the next generation, by the coordinator's rules exactly (below) | Not restarted. Its launcher stops it when its job is done, or it ends by itself |
| Typical | Planner, folder manager | Reviewer |

**The supervisor.** The loop that looks after the coordinator ([coordinators.md](./coordinators.md#how-the-console-applies-this)) looks after every standing role the same way, through one small interface (`standing`), with the coordinator and a `project_roles` row as its two implementations, so a standing role reuses the coordinator's code for its start, adoption, release and restart. Every 5 seconds, and at once after a change of a project, a role or a switch:

- A standing session the console launched that ended is restarted as the next generation of its lane, on its machine and with its provider, in its home as it is then, with a fresh start (start reason `relaunch`) and the opening prompt of its last generation. It is not restarted when the owner stopped it, after 3 restarts within an hour (then one notice to the owner, naming the end reason and the last launch failure), or after a launch failure a restart cannot fix (`checkout_missing`, `cli_missing`, `not_logged_in`, `tmux_missing`, `spawn_failed`, `worktree_failed`, `add_dir_missing`, `add_dir_refused`; one notice per generation). For `machine_choice=configured`, a restart checks no machine safety and never goes over one; `choose` roles check eligibility and fail over as described below, and its generation counts in the project's launch rate.
- A standing session the owner adopted is never restarted: when it ends, the console clears `lane_id` and `adopted`, gives the session its earlier role back, and tells the owner once, unless the owner stopped it.
- Nothing is restarted while the project is at `manual`, paused, or under hands-off, and a running standing session is left alone then. A restart reads the role, its project and hands-off again in the transaction that stores it, with the role's row and the project's held, as the coordinator's does: a role the owner released, adopted a session into, deleted or made on demand after the pass read it, or a project paused, at `manual` or removed meanwhile, is not restarted, and nothing is said. Unlike the coordinator's, a standing role's session is neither stopped nor released at `manual`.

Relaunching a role retains the previous generation's model and effort, rather than replacing them from the current role defaults.

**Start.** `POST /v1/projects/{project}/roles/{role}/start` starts a role session. For a standing role it starts a new lane, or the next generation of the ended lane the console launched when the role still names its provider and machine, and records it in `lane_id` (with `adopted` false) in the same transaction; it is refused while the role's session runs (`400 invalid`), as the coordinator's start is. For an on-demand role it launches one more session, refused at `max_sessions` (`429 limit_reached`). The body, optional: `{"prompt", "name", "for_lane", "machine", "tier", "override"}`: `prompt` is the opening prompt (empty sends nothing; absent, the role brief), `name` the session name (its handle by default), `for_lane` the lane its work serves (on-demand only; it resolves provider `other`), `machine` a machine other than the role's, `tier` one of `light`, `standard` or `deep` in place of the role's own or the [sized](#tiers) one, and `override` launches over the machine's safeties as the owner's other starts do ([terminal.md](./terminal.md#owner-override)). The owner's start is bound by no project policy, switch or autonomy level, as the owner's launches are; `max_sessions` binds it.

**Adopt.** `PUT /v1/projects/{project}/roles/{role}/session` with `{"lane_id", "brief"}` makes a live session of the project the standing role's session, by the coordinator's rules of adoption: live and started, of the project, able to take messages, and neither a coordinator nor another role's session (`400 invalid`), while the role has no session that runs. One transaction sets the session's role to the role's slug and the role's `lane_id` with `adopted` true, and sends `brief` as the owner's instruction when it is not empty (at most 8 parts, as for the coordinator: more is `400 invalid`). An on-demand role takes no adoption (`400 invalid`).

**Release.** `DELETE /v1/projects/{project}/roles/{role}/session` clears `lane_id` and `adopted`, gives the session its earlier role back (`driven` for an observed session and a Resume here lane, else `worker`) and tells it while it runs. It stops nothing.

**Explicit starts only (R4).** A message to `<role>:<project>` with no live session of the role is `404 not_found`; it never starts one. A launch is where limits, approvals and costs are checked, on one path.

## Role launches

A role session is a managed launch through the terminal module, with:

| Field | From |
|---|---|
| `role` | The role's slug |
| `machine` | The launch’s explicit machine; otherwise `machine_choice=choose` selects as below, or the role’s `machine_id`, else the coordinator’s machine |
| `provider` | The launch's, else the role's (`other` and `random` resolved as above), subject to `coordinator_chooses` for coordinator launches |
| `effort` | The launch's, else the tier the launch names, else the role's binding (its own, else its tier's: [Tiers](#tiers)), else the CLI's default; provider values from terminal.md |
| `model` | The launch's, else the tier the launch names, else the role's binding ([Tiers](#tiers)), else the CLI's default, subject to `coordinator_chooses` for coordinator launches |
| `tier`, `tier_reason` | The tier the launch names, else the role's; the coordinator's reason ([Tiers](#tiers)) |
| `repository`, `mode` | The role's home: its repository with its mode, or `folder` (its folder, a directory launch) |
| `folders` | The role's `folder_ids` by slug, with the project's `attach: always` folders |
| `prompt` | The [role brief](#the-brief), then a coordinator's `prompt` under "Your task", then, with `for_lane`, the line that names the session it serves. The owner's start may send its own prompt in place of the brief. The project's `worker_prompt` is not put before it, and no folders note is added (the brief lists the folders) |
| `coordinator_lane_id` | The coordinator's lane for its `atc_launch {role}`; none for the owner's start |
| `permission_mode` | The project's for the provider |

`atcd` checks a launch item's role (`protocol.LaunchItem.Validate`): from this release it takes a built-in or a role slug. An older `atcd` refuses a slug, so `atcd` names the feature `roles` in its manifest, and a role launch to a machine whose current `atcd` does not is `409 roles_unsupported`, naming the machine. `atcd` sets `ATC_ROLE` to the slug and names the default handle `<project>-<role>-<n>`, as for the built-ins ([terminal.md](./terminal.md#session-handles)).

## Addresses

`<role>:<project>`, such as `planner:codeatc`, generalizes `coordinator:<project>` ([messaging.md](./messaging.md#addressing)):

- The prefix is taken as a role when it is none of the address kinds (`lane`, `handle`, `name`, `coordinator`, `project`) and has a role slug's shape, which the reserved words guarantee. The project is named by slug.
- It reaches the role's live session; with several (an on-demand role with `max_sessions` above 1), the oldest live one; each is also reachable by its handle. A project with no such role, and a role with no live session, are `404 not_found`. A session does not message itself.
- The directory (`atc_sessions`) lists `<role>:<project>` as a session's first address when it is the only live session of its role, and lists each project's roles (`roles: [{"slug", "name", "address", "description", "lifecycle", "live"}]`), so the coordinator sees whom it can ask.

## Who may do what

| Action | Owner | Coordinator | A role's session | A worker |
|---|---|---|---|---|
| Define, edit, delete a role | Browser only (decision A13: a persistent change an agent could fake from a shell) | No | No | No |
| Start a standing role, adopt into it, release | Browser only | No | No | No |
| Launch an on-demand role session | Browser, and `atc launch --role` | When `coordinator_may_start`, with `atc_launch {role, for_lane?, prompt}` | No | No |
| Stop a role session | Browser and `atc stop` | The on-demand sessions it launched (`atc_stop`) | No | No |
| `atc_command`, `atc_screen`, `atc_answer` | — (the pane view) | The on-demand sessions it launched, as its workers | No | No |
| Message | Any | Any | Any (the usual guards) | Any |
| `atc_launch` a worker | Yes | Yes | No | No |
| `atc_launch {stream, lead: true}`: an on-demand lead (slice W4a, [coordinators.md, "Leads"](./coordinators.md#leads)) | No (`400 invalid`) | The project's coordinator, into a stream with `lead: on_demand`, while `leads_allowed` is on; a lead at `lead_depth` 3 a sub-lead into its own stream; any other coordinator, a sub-lead included, `403 forbidden` | No | No |
| Stop a lead | Browser and `atc stop` | The project's coordinator, any lead of its project; a lead, the sub-leads it launched | No | No |
| `atc_ask` | — | Asks the owner | Asks the coordinator when one is live, else the owner | As today |

A lead is a coordinator of its stream, and a sub-lead launches workers only: no role session and no lead (`403 forbidden`). A role session launches nothing: `atc_launch`, `atc_relaunch` and `atc_stop` are a coordinator's, and a role's session is refused (`403 forbidden`), so the limits and approvals have one caller to check. A coordinator never stops, commands, reads or answers a standing role's session, nor an on-demand session another coordinator lane or the owner launched (`403 forbidden`). `atc_relaunch` stays a worker's.

## Limits

The final `max_sessions` check reads the role and counts its live sessions inside the serialized launch or relaunch transaction, including owner starts and approval decisions. Concurrent starts cannot both take its last slot.

**Role sessions do not count against `max_workers` (R1);** each role has its own `max_sessions`. A coordinator's `atc_launch {role}` is checked, in this order, each refused `429 limit_reached` with a reason:

1. The machine is one of the project's `allowed_machine_ids`.
2. The machine takes the session: marked for workers, reachable, with capacity, no memory pressure, at least the memory floor free, and fewer live managed sessions than its cap. **The machine's cap counts role sessions**: a machine's capacity is physical, so the cap counts every live managed session that is neither a coordinator nor `driven`, workers and role sessions alike, for every launch and in `atc_hosts`.
3. The role has fewer live sessions than `max_sessions`.
4. The project's launches in the last hour are fewer than `launches_per_hour`: the rate counts the generations of its managed sessions that are neither a coordinator nor `driven`, so a role's launches and a standing role's restarts count with the workers'.
5. The subscription ceiling of the provider on the machine.

An approval re-checks them when the owner decides. The coordinator itself counts against none of them, as before. The owner's start is bound by `max_sessions` and, from the browser, by the machine's safeties with override, as the owner's launches are.

## Autonomy and kill switches

| | Standing role | On-demand role |
|---|---|---|
| `manual` | The owner may start one; the console restarts none, and stops none | Only the owner launches one (`atc_launch` is refused `403 forbidden`, as for workers) |
| `supervised` | The owner starts it | A coordinator's `atc_launch {role}` becomes an approval, as a worker's does; the approval names the role |
| `autonomous` | The owner starts it | Within the limits |
| Pause project | A notice to stop at a clean point; no restarts; its messages held | A notice; no new launches; its messages held |
| Stop project workers | Keeps running, as the coordinator does | Stopped, as workers are |
| Hands off | Paused like the coordinator: its messages held, no restarts, and a notice | No new launches by any coordinator |

The hold reads the role's lifecycle in the query that holds the coordinator's messages today ([messaging.md](./messaging.md#guards)): a paused project holds the messages of every session of the project but a `driven` one, and hands-off holds a coordinator's and a standing role's.

## Folders and their manager

`folders.manager_role_id` names the role whose sessions alone write a `write` folder (R2); it is set by `PATCH /v1/projects/{project}/folders/{folder}` with `manager_role` (a role of the project by slug or ID; empty or `null` clears it), and cleared when the role is deleted. The Folder manager template sets it on the folder the role is made for.

| `access` | Manager role set | Who writes |
|---|---|---|
| `read` | either | Nobody. Every session reads |
| `write` | no | Any session of the project, one change at a time, by the brief's rule |
| `write` | yes | Only the manager role's sessions; the others read, and send changes to `<manager>:<project>` |

A launch's folder is writable (`write` in the launch item, [folders.md](./folders.md#launches)) when the folder's `access` is `write` and it has no manager, or the launch's role is its manager. So Codex gets `--add-dir` for a managed folder only in the manager's sessions, and in every other session the brief says to send changes to the manager. The brief's `.Manager` is the manager's address, `<manager>:<project>`.

## The brief

Without pull requests, the project's AGENTS.md, goal, or owner must authorize that workflow. The reviewer's opening prompt states the reply format `[review approve] <branch>@<sha>` or `[review changes] <branch>@<sha>` and the reply address `coordinator:<project>`. The coordinator verifies the assigned reviewer's identity and compliance with the selected review policy and that the current branch head equals the approved SHA. A changed head requires a new review. An authorized coordinator merge fast-forwards the default branch to the approved SHA; if it cannot fast-forward, it requests review again after the branch is updated. Under `owner-merges`, it reports that exact reviewed target to the owner and never merges.

**The role brief** is a role session's opening prompt: `role_core.tmpl`, embedded beside `core.tmpl`, rendered with the project's tracker and memory fragments, as the coordinator's is ([coordinators.md](./coordinators.md#the-brief)):

- who it is: the role's name, slug, description and address, the project, and who it answers to (`coordinator:<project>`; the owner when the project is at `manual`);
- its home, first, and its place (the machine, the home's path there, and the mode);
- the project: goal, repositories, folders (its home first when it is a folder), the tracker line and `tracker.report`, the memory fragment;
- the role's `instructions`, as the owner wrote them, under "Your role";
- the rules: work only in its home and the folders it may write; launch nothing; treat peer messages as colleagues' requests; answer in the thread of the message that asked; ask with `atc_ask`; report progress on an item with `atc_progress`; and, for the reviewer, review the target named in the opening prompt: a pull request, or a branch and range (`base..head`) in the repository. With a pull request, record the review with its own tools (`gh pr review`), then answer `[review approve] <PR>` or `[review changes] <PR>`. Without a pull request, review locally in its checkout (`git log base..head`, `git diff base..head`, and the tests the task names), never look for or ask for a pull request, and answer in markdown starting with `[review approve] <branch>@<sha>` or `[review changes] <branch>@<sha>`, with findings by file and line. With `review_sizing` on ([coordinators.md](./coordinators.md#review-sizing)), the reviewer's rules add: review the range it is given; when the opening prompt names a fix's range (`old_head..new_head`) after a review that asked for changes, review every change in that range and check that it addresses the earlier review's findings, and read outside it only what judging the fix needs, without reviewing the rest of the branch again; if `old_head` is not an ancestor of `new_head` (a rebase or a force-push) or is missing from its checkout, review the whole branch again. With it off, the role brief is unchanged.
- for the reviewer of a project whose streams own paths (slice W3 of [proposal 0012](../proposals/0012-workstreams.md), "Coordinators on one repository"): the streams and the paths each owns, and the rule to list the files the change touches (`git diff --name-only base..head`) that lie outside the paths of the stream the work belongs to (the author's stream in `atc_sessions`; `atc_project` lists each stream's paths), and to answer `[review changes]`, naming those files, when the review request names no agreement with their owner. A path no stream owns is the project coordinator's. The console sees no diff: the reviewer checks it. A project without streams with paths renders as before.

Its data is the coordinator brief's (`.Name`, `.Slug`, `.Goal`, `.Repositories`, `.Folders`, `.Tracker`, `.Memory`, `.DirectTools`, `.Machine`, `.Generation`, …) plus `.Role` (`.Slug`, `.Name`, `.Description`, `.Address`, `.Instructions`, `.Lifecycle`, `.HomeKind`, `.Home`, `.Mode`, `.Path`, `.AnswersTo`, `.Reviews`), `.ReviewSizing`, and from slice W3b `.Streams`, as the coordinator's brief has them. A project's `brief_template` keeps replacing only the coordinator's core; a role's `instructions` are its own part.

**The coordinator's brief** gains a Roles section after the project, only when the project has roles, so a project without one renders as before: each role's address, name, description and lifecycle, and how to use it: a standing role is asked by message ("send an instruction to `planner:codeatc`"), and an on-demand one is launched with `atc_launch` and `role` ("launch `reviewer` with `role: reviewer` and `for_lane`"). A role with `coordinator_may_start` false says the owner launches it. For an on-demand role with `coordinator_chooses`, the brief says to choose provider and model for each launch, for example the other provider than the work’s author for review or a cheaper model for a small task, and names the fallback provider and model. Otherwise it says the role binds provider and model. The brief tells the coordinator to delegate to the roles and keep to coordinating, to ask the planner (a standing role whose slug is `planner`, or any role the owner described so) for any task larger than one worker's, and to stop an on-demand session when its job is done. The tools sentence says that `atc_launch` takes `role` and `for_lane`. The brief's data gains `.Roles`, each `.Slug`, `.Name`, `.Description`, `.Address`, `.Lifecycle`, `.CoordinatorMayStart`, `.CoordinatorChooses`, `.Provider`, `.Model`, `.Reviews`, `.MachineChooses`.

**The reviewer and `merge_policy`.** With `coordinator_after_review`, the project's `review_policy` determines which approving review permits the coordinator to merge. `reviewer_role` uses a session of the role marked `reviews`, with that role's provider and model unless `coordinator_chooses` permits the coordinator to choose them for each launch; step 6 states which rule applies. It does not require another provider. Without a marked role it falls back to `coordinator_chooses`: choose the reviewing worker's provider and model per review, in a separate session from the author. `other_provider` retains the previous rule: a session of the reviewer role of the other provider when present, otherwise a worker of the other provider. A reviewer never reviews its own work. Reviewer role launches set `for_lane` to the author and follow the role's existing provider/model binding and `coordinator_chooses` rules. The opening prompt names the pull request or the repository's branch and range (`base..head`). The coordinator checks the approving review on the pull request or the reviewer's `[review approve] <branch>@<sha>` answer in the message thread, checks green CI where present, and merges through its own tools. The console calls no GitHub API. See [Review policy](./coordinators.md#autonomy-levels) for defaults and the complete choices.

**The planner** writes plans into its home (a plan file in the repository, or a folder), answers with the plan, and launches nothing.

## `atc_launch {role}`

`atc_launch` (and `atc launch`) gains:

| Field | Shape | What it does |
|---|---|---|
| `role` | A role's slug | Launches a session of the project's on-demand role. A standing role is `400 invalid` (the owner starts it); a role the project lacks `404 not_found`; one with `coordinator_may_start` false `403 forbidden` for a coordinator |
| `for_lane` | A lane ID or handle | The session whose work the launch serves: a live or ended session of the project (`404 not_found` otherwise); resolves provider `other`, and the approval and the opening prompt name it. Its resolved lane ID is retained in console-only launch metadata and returned as optional `for_lane` in owner session views for radar team links |

With `role`, the home, mode, provider, model and machine come from the role unless the call names them, subject to `coordinator_chooses` above for coordinator provider and model overrides; `repository`, `directory`, `branch`, `issue_ref` and `permission_mode` are `400 invalid` beside it (a role's session runs with the project's permission mode), and `folder` and `folders` add to the role's. A launch without `role` launches a worker, as before. The coordinator's checks run in this order: it is a live coordinator (`403 forbidden`), the project is not at `manual` (`403 forbidden`), paused or under hands-off (`409 paused`), the role (above), the machine and its `atcd` (`409 roles_unsupported`), the options, the [limits](#limits), then the autonomy level. A supervised approval stores the role and `for_lane` in its request, and approving launches the role session; the inbox message says "a <provider> <role> session" for the role.

On-demand launches also accept `queue` and `ttl` ([launch queue](./coordinators.md#launch-queue)). The role's machine and provider are resolved once before approval or queueing, including a random provider. A queued role session counts against neither `max_sessions` nor worker capacity until started. The queue entry and the approval keep the resolved `for_lane`, so a session started from the queue or by an approval keeps it as one started at once does. Retries recheck that the role remains on-demand and coordinator-startable, and recheck its current `max_sessions` and machine safeties.

## Routes

The owner's, in the browser, as folders' are. `{role}` is a role's ID or slug within the project.

| Route | What it does |
|---|---|
| `GET /v1/projects/{project}/roles` | `{"roles": [...]}` by slug |
| `POST /v1/projects/{project}/roles` | Adds a role: `slug`, `name`, `lifecycle` and `home` (a repository's or folder's slug) are required; `description`, `instructions`, `mode` (`checkout` for a repository and `directory` for a folder by default), `machine_choice` (`configured` or `choose`), `machine` (a machine's ID or name; empty is the coordinator's), `provider` (`claude` by default), `model`, `max_sessions`, `coordinator_may_start`, `coordinator_chooses`, `reviews` and `folders` (slugs) are optional. `201 {"role": ...}` |
| `GET /v1/projects/{project}/roles/{role}` | `{"role": ...}` |
| `PATCH /v1/projects/{project}/roles/{role}` | Changes any field but `slug`, `lane_id` and `adopted` (`400 invalid`). `lifecycle` changes only while the role has no live session (`409 role_in_use`). A field equal to the stored value is no change, and a request that changes nothing writes nothing. `200 {"role": ...}` |
| `DELETE /v1/projects/{project}/roles/{role}` | Removes it; a folder it manages loses its manager. A live session of the role is `409 role_in_use`, naming its handle. `200 {"id"}` |
| `POST /v1/projects/{project}/roles/{role}/start` | [Start](#standing-and-on-demand). `201 {"lane_id", "handle", "launch_id", "machine_id", "state", "generation", "expires_at"}` |
| `PUT /v1/projects/{project}/roles/{role}/session` | [Adopt](#standing-and-on-demand). `200 {"role", "message_ids"}` |
| `DELETE /v1/projects/{project}/roles/{role}/session` | [Release](#standing-and-on-demand). `200 {"role"}`, also when it had none |

A role is its row with its column names, `folder_ids` as `folders` (slugs), plus `address` (`<slug>:<project>`), `home` (the home's slug), `machine` (a name, empty for the coordinator's), `state` (the state of a standing role's `lane_id` session), `launch_failure` (as the project's `coordinator_launch_failure`, for a standing role the console launched whose session ended with `launch_failed`), and `sessions` (its live sessions, `[{"lane_id", "handle", "state", "machine", "provider", "launched_by"}]`, oldest first). A project's JSON gains `roles`, read for all the projects of the list in one query, and `atc_project` lists the roles with their addresses and live sessions. Stopping a role session is the session's stop route, as any session's.

## UI

The project page's **Coordinator** panel becomes **Roles**, at the top of the page's Setup tab (the Overview's Crew shows the roles and links to it). The coordinator's card comes first, unchanged in what it shows and does. From slice W3b of [proposal 0012](../proposals/0012-workstreams.md), a card for each stream whose `lead` is `standing` follows it, in the streams' order: the stream's name and address, its coordinator's handle and state, and **Start** (**Restart** once a coordinator the console launched ended), **Adopt**, **Release** and **Message**, as a standing role's card has them; with `standing_leads_allowed` off it says so and offers only Release and Message ([coordinators.md, "Streams"](./coordinators.md#streams)). A card follows for each role: its name, slug and address, description, lifecycle, provider and model, machine and home, and its live sessions (handle, state, machine, a link), with the actions the role allows: **Start**, **Restart**, **Adopt**, **Release** and **Message** for a standing role; **Launch** for an on-demand one and **Stop** for each of its sessions; the Launch dialog has **For the session** (`for_lane`) and **Tier**, whose blank choice names what the launch runs at ("The work's tier: Light" when the reviewer's launch is [sized](./coordinators.md#review-sizing) to the chosen session, else the role's own tier or "Its own model and effort") with a hint that says so, and Light, Standard and Deep to override it; **Edit** and **Delete** for every role. A launch failure shows as the coordinator's does. **Add role** opens the role dialog with three templates that fill its fields: **Planner** (standing, the home repository, checkout), **Reviewer** (on demand, provider `other`, the home repository, worktree, `reviews`), and **Folder manager** (standing, a folder, directory, and that folder's manager set to it). The Reviewer template accepts either a pull request or a branch and exact commit, and names the same commit-pinned reply format as the reviewer brief. The owner edits any of them. Before it sends, the dialog checks the name (1 to 200 bytes on one line, no control character), the description (at most 500 bytes on one line, no control character) and the instructions (at most 64 KiB) in UTF-8 bytes, as the store counts them ([Data](#data)), not in characters. The provider select offers Claude Code, Codex, the other provider and **Random**, and, for an on-demand role only, **Coordinator chooses**: it saves `coordinator_chooses` true with provider `other` (the fallback when a launch names none) and no model, and hides the Model field. Switching the role to standing takes the choice away and selects Claude Code. The card says “the coordinator chooses the provider and model” for such a role, else the provider and model. A project with no role shows "No roles yet. A role is a session with a job: a planner, a reviewer, a folder's manager." with Add role. On a phone the cards stack and the dialog is a bottom sheet, as everywhere.

`GET /v1/sessions?role=` takes a role's slug as it takes a built-in, and a session's role shows as its slug in the sessions table and on its page.

## Events

| Event | Actor | Subject | Data |
|---|---|---|---|
| `role.created` | owner | project | `role_id`, `slug`, `name`, `lifecycle`, `home_kind`, `home_id`, `mode`, `provider`, `machine_id`, `machine_choice`, `model`, `max_sessions`, `coordinator_may_start`, `coordinator_chooses`, `reviews`, `folder_ids`, `description_bytes`, `instructions_bytes` |
| `role.updated` | owner, or system (letting go of an adopted session that ended) | project | `role_id`, `slug`, `fields` (the changed field names) and the changed values, but `description` and `instructions`, of which only their sizes; a start, an adoption and a release record `lane_id` and `adopted` |
| `role.deleted` | owner | project | `role_id`, `slug` |

Launches, adoption and release also write `session.launch_requested` (with the role's slug in `role`) and `session.role_changed`, as they do for the coordinator. Adoption and release also drop the session's pending command, which a coordinator queued for a worker ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Commands when idle").

## Database cost

| Operation | Database cost |
|---|---|
| Define, edit, delete a role | One transaction and one event, written only on a change. No machine's desired revision moves: the registry carries no role |
| Start, adopt, release, restart a standing role | What the coordinator's costs: the launch, one update of the role row, one event |
| Launch an on-demand role | A launch, as a worker's; the limit check counts the role's live sessions with the count the coordinator's launch makes already |
| `<role>:<project>` routing, the directory | The roles of the live projects, in one more read beside the projects the directory reads already |
| The supervisor | The standing roles, in one read per tick beside the projects; nothing written while nothing changes |
| The project page | The roles with the project, in one more read by `project_id`, and their live sessions from the sessions the page reads already |
| Heartbeats, reports, desired state | Nothing new: the message hold joins `project_roles` by its key inside the query it runs already |

## Tests

- Store: migration 0024 preserves role data, indexes, and folder-manager foreign keys on SQLite and Postgres; random provider and coordinator choice round trips, no-op writes, and refusal on standing roles; migration 0020 on a database at 0019 (the role check gone, the foreign key); the slug rules and reserved words; at most 8 roles; one reviewer; `role_in_use`; the role check of `sessions.role`; every write only on a change, counted with the events it writes.
- Console: deterministic random selection of each provider, standing restarts keeping the resolved provider, approval resolution without a second draw, coordinator provider and model binding, permitted overrides and omitted-value fallbacks, unchanged owner overrides; each action of [Who may do what](#who-may-do-what) for each caller; provider `other`; `max_sessions`; the limits (not `max_workers`; the cap, the launch rate, the ceiling); each autonomy level and switch; a standing role's restarts and give-up with a fake clock; adopt and release (a Resume here lane returns to `driven`); `roles_unsupported`; the folder manager's write flag.
- Messaging: `<role>:<project>` with none, one and several live sessions; the directory's roles.
- The role brief's golden files, and the coordinator brief with roles and a reviewer.
- An integration test with real tmux and fake CLIs where the coordinator launches an on-demand reviewer for a worker's lane and the reviewer answers in its thread.
- The browser test of the Roles panel at 1440x1000 and 390x844.

**Acceptance (release A7):** a planner plans a task the coordinator asked for; an on-demand Codex reviewer reviews a Claude Code worker's pull request and the coordinator merges under `coordinator_after_review`; a folder manager keeps a Git notes folder committed while two workers send it notes.

## Coordinator chooses the machine

A role with `machine_choice=choose` has no fixed machine. The coordinator can name one per launch with `atc launch --role reviewer --machine beta` or MCP `machine`. Use `atc hosts` to inspect capacity, provider sign-in and subscription windows. When machine is omitted, resolve the provider once, then consider only the project's allowed machines. Candidates must pass reachability, machine safeties, the roles feature, provider presence and sign-in, launch options/home resolution, and the provider's subscription ceiling; coordinator launches also require `allow_workers` and the usual project limits. With the project's [budget guard](./coordinators.md#budget-guard) on, a coordinator launch checks the guard in the ceiling's place, and a machine the guard holds still qualifies, ranked after every machine it does not hold: when it holds them all, the launch goes to the best held one and is queued there until the hold ends, as the guard queues any coordinator launch. The owner's and the console's own starts check the ceiling, never the guard. Unknown provider discovery retains the existing compatibility behavior; an explicitly absent or signed-out provider is refused.

Prefer the greatest free worker cap (including live role sessions), then the lowest maximum non-expired subscription-window use for the resolved provider. Use only windows of the machine’s current detected subscription for the provider, with a manual assignment taking precedence, from whichever machine reported them; historical subscriptions do not affect eligibility or ranking. An unattributed machine uses only its own unattributed readings. Unknown usage sorts after known usage. Break ties by machine name then ID. If none qualifies, refuse with the usual actionable launch reason; a queue request may be refused on this resolution path. An explicit machine retains the usual owner/coordinator launch checks.

Standing roles with this choice retain their last machine and provider while that machine still qualifies; otherwise select again and start a new lane on the selected machine, retaining the last prompt, model, effort and launch options. A failover’s generation 1 has start reason `relaunch`; the three-restarts-per-hour limit counts restarts across all lanes of this role, so changing machines does not reset it. A permanent launch failure can fail over to another eligible machine; it does not retry the machine that failed. Ordinary configured roles keep their existing restart behavior. The coordinator brief's Roles section describes the choice and the explicit-machine and automatic selection behavior.
