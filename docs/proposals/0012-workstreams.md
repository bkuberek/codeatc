# Proposal 0012: workstreams

- **Status:** accepted on 2026-12-28, with the decisions below
- **Built:** slice W1 on 2026-12-30, now in [data-model.md, "Workstreams"](../specs/data-model.md#workstreams) and [work.md, "Streams"](../specs/work.md#streams); slice W2 on 2026-12-31, now in [coordinators.md, "Streams"](../specs/coordinators.md#streams) and [messaging.md, "Addressing"](../specs/messaging.md#addressing); the first half of W3 (a stream coordinator's rights, launches, cap and ask routing) on 2026-12-31, in [coordinators.md, "Streams" and "Limits"](../specs/coordinators.md#streams) and [owner-requests.md](../specs/owner-requests.md#who-asks-and-where-it-goes); the second half of W3 (standing stream coordinators: start, adopt, release, the supervisor, their brief, and the path and clash rules) on 2026-12-31, in [coordinators.md, "Streams", "Rules in the coordinator brief" and "The brief"](../specs/coordinators.md#streams) and [roles.md, "The brief" and "UI"](../specs/roles.md#the-brief); the first half of W4 (on-demand leads: settings, launch, caps, depth and approval) on 2026-12-31, in [coordinators.md, "Leads"](../specs/coordinators.md#leads) and [roles.md, "Who may do what"](../specs/roles.md#who-may-do-what); the rest of W4 follows
- **Date:** 2026-12-28
- **Builds on:** coordinators ([coordinators.md](../specs/coordinators.md)), roles and the standing-session supervisor ([roles.md](../specs/roles.md#standing-and-on-demand)), trackers and the Work page ([work.md](../specs/work.md)), addressing ([messaging.md](../specs/messaging.md#addressing)), nested sessions ([session-discovery.md](../specs/session-discovery.md#nested-sessions)), the radar ([console-api.md](../specs/console-api.md#the-radar))
- **Affects:** [data-model.md](../specs/data-model.md), [coordinators.md](../specs/coordinators.md), [roles.md](../specs/roles.md), [work.md](../specs/work.md), [messaging.md](../specs/messaging.md), [owner-requests.md](../specs/owner-requests.md), [session-discovery.md](../specs/session-discovery.md), [console-api.md](../specs/console-api.md), and requirement R13 of the [PRD](../PRD.md)
- **Depends on:** task E6 for a Linear scope and each Linear item's project (slice W1); proposal 0011, "economy", whose budget guard binds leads when a project turns it on (slice W4)

**Recommendation in one paragraph.** Add one optional concept, the **workstream** (a stream): a named part of a project's work, selected by a tracker project (a Linear project first), by a label, or by paths in the repository, with an optional notes file, an optional cap of workers, and optionally a coordinator of its own. A stream with no coordinator is handled by the project's coordinator. With that one concept the three ways of running a project are three values of one setting: one coordinator that uses streams as views, a standing coordinator per stream, and a stream lead that the project's coordinator starts when a stream has work and stops when it is done. A project with no streams behaves exactly as it does today, and every automatic behaviour streams add is a project setting with a stated default. For a monorepo with several Linear projects on a limited budget, run the first way: one coordinator, one stream per Linear project, short notes per stream, and paths that say which service each stream owns. Build all four slices: streams as views (W1 and W2), then per-stream coordinators (W3) and on-demand leads (W4), each behind settings the owner controls.

## Why

An owner runs one CodeATC project for a monorepo of three services (`api`, `worker`, `web`), in local mode, on a limited Claude Code and Codex budget. The work assigned to him is spread across several Linear projects of one team: say Billing, Search and Onboarding. He wants to see and steer the work by Linear project, and to choose between one coordinator for everything, a coordinator per Linear project, or a coordinator that hands each Linear project to a lead who starts its own workers. He wants all three to be possible, nothing that works today to break, and no more machinery than that needs.

Today a project has one tracker scope, one coordinator and one pool of workers:

- At most one coordinator per project ([coordinators.md, "Coordinator sessions"](../specs/coordinators.md#coordinator-sessions)), held in `projects.coordinator_lane_id` ([data-model.md, "Projects"](../specs/data-model.md#projects)), and the PRD's users table says the same.
- The Linear reader reads one team, optionally filtered by one project UUID ([work.md, "Linear"](../specs/work.md#linear)). A work item has no field for its Linear project ([work.md, "The work item"](../specs/work.md#the-work-item)).
- The Work page groups items into lanes by assignee ([work.md, "The Work page"](../specs/work.md#the-work-page)). When every item is assigned to the owner, that is one lane.
- The Sessions radar has two sector modes, Machines and Projects (`web/app/sessions.js`, `radarBlips` and the `-sectors` preference; [console-api.md, "Sector mode"](../specs/console-api.md#the-radar)). The Work radar's sectors are first labels.
- A worker's question goes to the project's live coordinator (`internal/console/requests/ask.go`, `route`). `coordinator:<project>` resolves to the project's one live coordinator (`internal/console/messaging/send.go`, `resolveCoordinator`).

## The concept

A **stream** belongs to one project and has:

| Part | What it is | Required |
|---|---|---|
| Name and slug | "Billing", `billing` | Yes |
| Scope | Which tracker items are its own: a **tracker project** (a Linear project) or a **label** | Scope or paths, or both |
| Paths | Which parts of the repository it owns: `services/api/billing/`, `services/worker/` | Scope or paths, or both |
| Notes | A markdown file the stream's sessions read first and its coordinator keeps current | No |
| Worker cap | At most this many of the project's live workers work for it at once | No: the project's cap binds it |
| Lead | `none` (the project's coordinator handles it), `standing` (a coordinator of its own, which the owner starts or adopts) or `on_demand` (a lead the project's coordinator may start), as the project's [delegation settings](#settings) allow | `none` by default |

A session carries at most one stream. Everything a stream adds is read from these rows and from `sessions.stream_id`; `atcd` learns nothing new.

### Three shapes, one setting

| Shape | Setting | Coordinators live | Who handles a stream's items |
|---|---|---|---|
| **A. One coordinator, streams as views** | Every stream `lead: none` | One | The project's coordinator |
| **B. A coordinator per stream** | Streams `lead: standing` | One per such stream, plus the project's when the owner starts it | The stream's coordinator while it is live, else the project's |
| **C. Delegating leads** | Streams `lead: on_demand` | The project's, plus a lead while a stream has work | The lead while it is live, else the project's |

The shapes mix: a project can give its largest stream a lead and leave the rest with the project's coordinator.

## Data model

One migration, `<n>_workstreams.sql`, taking the next free number when W1 is built (task P7 takes 0045 and task E6 takes 0046). It adds a table, one nullable column on `sessions` and the project's stream settings, and changes no existing row:

```sql
CREATE TABLE workstreams (
  id                  TEXT    PRIMARY KEY,
  project_id          TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
  slug                TEXT    NOT NULL,          -- ^[a-z][a-z0-9-]{0,31}$, checked in Go; never changes
  name                TEXT    NOT NULL,          -- 1 to 200 bytes, one line
  position            INT     NOT NULL,          -- the owner's order; the first stream whose scope matches an item has it
  scope_kind          TEXT    NOT NULL DEFAULT 'none' CHECK (scope_kind IN ('none', 'tracker_project', 'label')),
  scope_ref           TEXT,                      -- tracker_project: the tracker's project ID (a Linear project UUID); label: the label; NULL for none
  paths               TEXT[]  NOT NULL DEFAULT '{}', -- at most 16 prefixes in the home repository, or <repository slug>:<prefix>
  notes_root          TEXT,                      -- the slug of one of the project's repositories or folders
  notes_path          TEXT,                      -- a .md file relative to notes_root; the console never reads it
  max_workers         INT     CHECK (max_workers BETWEEN 0 AND 20), -- NULL: the project's cap alone
  lead                TEXT    NOT NULL DEFAULT 'none' CHECK (lead IN ('none', 'standing', 'on_demand')),
  coordinator_lane_id TEXT    REFERENCES sessions (lane_id) ON DELETE SET NULL, -- standing: its current session
  coordinator_adopted BOOLEAN NOT NULL DEFAULT false,
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
  UNIQUE (project_id, slug),
  CONSTRAINT workstreams_scope_ref_check CHECK ((scope_kind = 'none') = (scope_ref IS NULL))
);

ALTER TABLE sessions ADD COLUMN stream_id TEXT REFERENCES workstreams (id) ON DELETE SET NULL;
CREATE INDEX sessions_stream ON sessions (stream_id) WHERE stream_id IS NOT NULL;

ALTER TABLE projects ADD COLUMN streams_from_tracker   TEXT    NOT NULL DEFAULT 'propose' CHECK (streams_from_tracker IN ('propose', 'create'));
ALTER TABLE projects ADD COLUMN stream_skip            TEXT[]  NOT NULL DEFAULT '{}'; -- tracker project IDs `create` leaves alone
ALTER TABLE projects ADD COLUMN leads_allowed          BOOLEAN NOT NULL DEFAULT true;
ALTER TABLE projects ADD COLUMN lead_depth             INT     NOT NULL DEFAULT 2 CHECK (lead_depth BETWEEN 2 AND 3);
ALTER TABLE projects ADD COLUMN max_leads              INT     NOT NULL DEFAULT 3 CHECK (max_leads BETWEEN 1 AND 12);
ALTER TABLE projects ADD COLUMN max_leads_per_stream   INT     NOT NULL DEFAULT 1 CHECK (max_leads_per_stream BETWEEN 1 AND 4);
ALTER TABLE projects ADD COLUMN standing_leads_allowed BOOLEAN NOT NULL DEFAULT true;
```

The project's settings are stored and validated from W1 and take effect with the slice that reads them: `streams_from_tracker` and `stream_skip` with W1, `standing_leads_allowed` with W3, the rest with W4.

- **Rules checked in Go** (`400 invalid` naming the field): at most 12 streams a project; a slug unique in the project and none of the reserved words of [roles.md](../specs/roles.md#data); scope `none` with no paths is refused; `tracker_project` only while the project's tracker is `linear`, with a UUID; `label` only with a tracker other than `none`, 1 to 64 bytes, matched ignoring case; a path is relative, without `..`, a backslash or a control character, at most 256 bytes; `notes_path` follows the `files` reference's rules ([work.md, "Trackers"](../specs/work.md#trackers)) and `notes_root` names a repository or folder of the project; `coordinator_lane_id` and `coordinator_adopted` are written only by the console, as a standing role's are.
- **A tracker change** keeps the streams. A `tracker_project` stream of a project that no longer reads Linear matches no item, and Settings says so beside it.
- **Deleting a stream** with a live session of it (its coordinator, or a session whose `stream_id` names it) is `409 stream_in_use`, naming the session, as deleting a role is. Ended sessions keep their history through `ON DELETE SET NULL`.
- **Events** `stream.created`, `stream.updated` and `stream.deleted`, with the owner as actor, or `system` for a stream the console creates from the tracker, with the changed field names, never the notes path's file contents. A start, an adoption and a release record the lane, as `role.updated` does.

## Where streams come from

**Linear projects first.** E6 adds a Linear scope: the issues assigned to the reader (`mine`) or explicit Linear projects, grouped on the Work page by Linear project. Each Linear project in that scope is a natural stream. Streams need one fact per item that the work item does not carry today: its tracker project. W1 adds an optional `project` field to `protocol.WorkItem`, `{"id", "name"}` (the name at most 200 bytes), filled by the Linear reader, unless E6 has added the same fact under another name, in which case the stream rule reads that.

The console assigns each item of a snapshot to a stream in memory, while it builds the snapshot event: the first stream, by `position`, whose scope matches (the item's project ID equals `scope_ref`, or the item carries the label). Linear projects are disjoint, since an issue has at most one project; labels can overlap, and the order settles it. Nothing about items is stored.

**Proposed or created, as the project says.** The project's `streams_from_tracker` decides what happens to a tracker project among a snapshot's items that no stream claims:

- **`propose`** (the default). The snapshot gains `stream_proposals`: those tracker projects, each with its ID, name and item count. The Work page shows them in one line above the filters ("2 Linear projects have no stream: Search (7), Onboarding (3)") with **Make a stream** beside each, which posts a stream with that scope and name in one click. The owner decides which Linear projects become streams; a one-off project never creates a row by itself.
- **`create`**. While it builds the snapshot event, the console creates a stream for each such tracker project, in one transaction: scope `tracker_project` with the project's ID, its name, a slug made from the name (lowercase, every run of other characters a `-`, at most 32 bytes, `s-` before one that does not start with a letter, and `-2`, `-3` and so on when the slug is taken or reserved), the next `position`, `lead` `none`, no paths, no notes and no cap. A tracker project in `stream_skip`, or one past the limit of 12 streams, is proposed instead. Deleting a stream the console created adds its tracker project to `stream_skip`, so it is not created again; **Make a stream** takes it off the list.

Either way the tracker is never written.

**Labels and paths** are the other kinds. A label stream suits a GitHub, GitLab or Jira project that tags its issues by area. A paths-only stream suits work that no tracker separates (the `web` service, say): its items are the sessions launched into it, and its paths still say what it owns.

## API

Owner routes, in the browser only, as roles' are ([roles.md, "Routes"](../specs/roles.md#routes)). `{stream}` is an ID or slug within the project.

| Route | Does |
|---|---|
| `GET /v1/projects/{project}/streams` | `{"streams": [...]}` in `position` order |
| `POST /v1/projects/{project}/streams` | Adds one: `name` and one of `scope` (`{"kind", "ref"}`) or `paths` are required; `slug`, `paths`, `notes` (`{"root", "path"}`), `max_workers`, `lead` and `position` are optional. `201 {"stream": ...}` |
| `GET`, `PATCH`, `DELETE /v1/projects/{project}/streams/{stream}` | As a role's: no change writes nothing; `slug`, `coordinator_lane_id` and `coordinator_adopted` are refused in a patch; `lead` changes only while the stream has no live coordinator (`409 stream_in_use`) |
| `POST /v1/projects/{project}/streams/{stream}/start` | Starts a standing stream's coordinator, with the body of a coordinator's start (provider, model, effort, machine, prompt) |
| `PUT`, `DELETE /v1/projects/{project}/streams/{stream}/session` | Adopts a live session of the project as the stream's coordinator, or releases it, by the coordinator's rules |

A stream's JSON is its row with `scope`, `notes`, `address` (`coordinator:<project>/<stream>`), `state` (its coordinator's), `live_coordinator` (the handle that answers the address now) and `sessions` (its live sessions). A project's JSON gains `streams`, read for every project of the list in one query, as roles are. Session views gain `stream` (`{"slug", "name"}`), and `GET /v1/sessions?stream=` filters by it. `atc_project` lists the streams with their scope, paths, notes file, lead and address; `atc_sessions` lists each stream's address beside the project's.

## Launches and workers carry their stream

- **`atc_launch {stream}`** (and `atc launch --stream`, and the owner's `POST /v1/launches`): a stream's slug. The project's coordinator may name any stream of the project, or none. A stream's coordinator launches into its own stream only: omitted means its own, and naming another is `403 forbidden`. An unknown stream is `404 not_found`. A supervised approval stores the stream, and the approval card names it.
- **Stored** as `sessions.stream_id` in the transaction that creates the pending session. A relaunch keeps it. A role session launched with `for_lane` takes the served lane's stream. A nested session takes its parent's stream where it takes its parent's project ([data-model.md, "Nested session parent"](../specs/data-model.md#nested-session-parent)). Resume here, discovery and adoption set none.
- **The item is not checked against the stream.** The console holds no items, so it cannot tell whether `ENG-42` is in Billing; the coordinator's brief says to launch each item into its stream, and the Work page shows a session under its item's stream either way.
- **The opening prompt** gains one stream block, after the project's `worker_prompt` and before the coordinator's prompt, by the same mechanism ([coordinators.md, "Opening prompts"](../specs/coordinators.md#how-the-console-applies-this)): the stream's name, its address to report to, its paths, and "read `<notes>` first". It is at most 600 bytes plus the paths; a project with no streams adds nothing.

## Notes

A stream's notes file is its memory between sessions: what the stream is for, decisions made, conventions, open threads, what is next. It replaces a long-lived context with a short file that each fresh session reads in a few thousand tokens.

- It lives in one of the project's roots: best a [folder](../specs/folders.md#who-writes) with `access: write`, so it changes without a pull request; a file in a repository changes through pull requests like any other.
- **One writer per stream:** the stream's coordinator, or the project's coordinator for a stream without its own, updates the file after it closes an item, and keeps it under about 2 KB. Workers read it and report; they do not write it. The console never reads or writes it.
- A project with Engram memory keeps saving decisions there as today; the notes file is the short summary that every launch reads, not the archive.

## Briefs

- **The project's coordinator brief** gains a Streams section after the project, only when the project has streams, so a project without one renders as before and its golden files do not change (as the Roles section does, [roles.md, "The brief"](../specs/roles.md#the-brief)): each stream's name, scope ("Linear project Billing"), paths, notes file, lead and address. Its rules gain: launch every worker with its item's `stream`; handle the items of every stream with no live coordinator; keep each such stream's notes; route a change that crosses streams by the rules of [Coordinators on one repository](#coordinators-on-one-repository).
- **A stream's coordinator brief** is the same core with `.Stream` set: its scope narrows `tracker.find` (the Linear fragment filters by the project UUID, the label fragment by the label), its paths and notes come first, it reports to the owner (standing), to `coordinator:<project>` (on demand) or to the lead that launched it (a sub-lead), and one rule joins the project's: work only on this stream's items and paths, and agree with the owning coordinator before touching another stream's paths.
- **The template data** gains `.Streams` (each `.Slug`, `.Name`, `.ScopeKind`, `.ScopeRef`, `.ScopeName`, `.Paths`, `.Notes`, `.Lead`, `.Address`, `.MaxWorkers`) and `.Stream` (the same, set only in a stream coordinator's brief), added and never renamed, as the contract requires ([coordinators.md, "The brief"](../specs/coordinators.md#the-brief)).

## The Work page and the radar

- **Work page, Columns and List.** When the project has streams, lanes group by stream (the first match, as above), with **No stream** last, and the filters gain **Any stream**; a **Group by** choice of Stream or Assignee keeps today's lanes one click away, remembered with the filters. A lane's heading adds the stream's lead state and address. Where E6 groups by Linear project, a stream whose scope is a Linear project is that group, named by the stream; Linear projects with no stream stay groups of their own, with **Make a stream**. A project without streams keeps today's lanes by assignee.
- **Work radar.** The sector control gains **Streams | Labels**, Streams by default when the project has streams: a sector per stream in order, then **No stream**. A project without streams keeps sectors by first label.
- **Sessions radar.** Sector mode gains **Streams** beside Machines and Projects, offered when a shown session has a stream: a sector per project and stream present (`SHOP · BILLING · 4`), each project's sessions without a stream in a sector named by the project. A stream's coordinator is a station like any coordinator, its plate's sub-line `billing · 3 workers`; hovering it lights its team through `coordinator_lane_id`, as today ([console-api.md, "Session roles"](../specs/console-api.md#the-radar)). Nothing new is drawn per frame, and the sessions list already carries the field.
- **Project page.** The Roles panel lists each stream's coordinator card after the project's coordinator, with Start, Adopt, Release and Message for a standing one; Settings gains a Streams section (order by drag or arrows, scope, paths, notes, cap, lead).

## Coordinators on one repository

Two coordinators on one repository can start work that collides: the same issue, the same files, or merges that race. Streams make ownership explicit, and each rule has one owner.

| What | Rule | Enforced by |
|---|---|---|
| Items | A coordinator claims only items of the streams it handles: its own, or, for the project's coordinator, every stream with no live coordinator. Linear projects are disjoint; overlapping labels resolve by stream order, which the brief spells out ("label `search`, without the labels of earlier streams") | The brief; the tracker's claim (moving the issue to a started state and commenting the handle) shows a second claimant the first |
| Sessions | A stream's coordinator stops, relaunches, commands, reads the screen of and answers only sessions of its stream. The project's coordinator keeps today's reach over every worker of the project, so it can act on what a stream's coordinator left | The console, in the checks of [coordinators.md, "Who may call a tool"](../specs/coordinators.md#how-the-console-applies-this), `403 forbidden` |
| Launches | Into its own stream only; the stream's `max_workers` and the project's limits both bind | The console, in the serialized launch transaction ([coordinators.md, "Limits"](../specs/coordinators.md#limits)) |
| Paths | A stream owns its paths; a path no stream owns (root configuration, lockfiles, CI, shared libraries) belongs to the project's coordinator, or to the owner when the project's coordinator is not live. Work that will touch another owner's paths is agreed first with a message to that owner's address, in a thread the coordinator names in the review request | The briefs; the reviewer lists the files a change touches outside its stream's paths (`git diff --name-only base..head` against `atc_project`'s paths) and answers `[review changes]` when no agreement is named. The console sees no diff |
| Merges | A coordinator merges only its own stream's targets. A merge fast-forwards the default branch to the approved commit or asks for a new review ([coordinators.md, "The brief"](../specs/coordinators.md#the-brief)), so two coordinators cannot overwrite each other's merges | Git and the existing rule |
| Clashes | Whoever finds one (a coordinator, a reviewer) tells both owners in one thread. The project's coordinator decides when it is live; otherwise the coordinator that found it asks the owner with `atc_ask` and both options. The console arbitrates nothing | The briefs |

## Delegation

A worker never launches: `atc_launch` stays a coordinator's, so the limits and approvals keep one kind of caller ([roles.md, "Who may do what"](../specs/roles.md#who-may-do-what)). The "worker per Linear project that starts its own workers" is the **on-demand lead**: a session the project's coordinator launches like a worker, which holds the `coordinator` role scoped to one stream. The owner controls delegation with the project's settings: whether leads are allowed (`leads_allowed`), how deep they go (`lead_depth`), how many run (`max_leads`, `max_leads_per_stream`), and whether a stream may have a standing coordinator (`standing_leads_allowed`).

- **When.** `leads_allowed` is on, the stream's `lead` is `on_demand`, the project is not `manual`, and the project's coordinator is live. It calls `atc_launch {stream, lead: true}` (supervised: an approval that names the stream). With `leads_allowed` off the call is `403 forbidden`, and the project's coordinator handles the stream's items itself; Settings says so beside each `on_demand` stream.
- **Caps.** At most `max_leads` live leads in the project (default 3) and `max_leads_per_stream` in one stream (default 1), sub-leads included; past either, `429 limit_reached`.
- **Depth.** `lead_depth` counts the levels of sessions below the project's coordinator. At 2, the default, a lead launches workers and on-demand roles into its stream and never a lead: project coordinator, lead, workers. At 3, a lead may launch one level of sub-lead into its own stream, for a batch of items its card names, under the same caps; a sub-lead reports to the lead that launched it and launches workers only.
- **What it may do.** What a stream's coordinator may: launch workers and on-demand roles into its stream, review, merge under the project's policy, keep the stream's notes.
- **What binds it.** The lead counts as a managed session on its machine's cap and in the project's launch rate, as a role session does ([roles.md, "Limits"](../specs/roles.md#limits)), and not against `max_workers`; its workers count against the stream's and the project's caps. When the project has proposal 0011's budget guard on, every launch by a lead or of a lead passes it, as a coordinator's launch does.
- **When it ends.** The project's coordinator stops it once the stream's batch is merged, and a lead stops its sub-leads the same way. The idle-worker safeguard watches it as a worker of the session that launched it, under the project's `stop_idle_workers_after_minutes`, and watches its workers with notices to it ([coordinators.md, "Idle-worker safeguard"](../specs/coordinators.md#idle-worker-safeguard)). A worker that outlives its lead reports to the project's coordinator through the address's fallback, and an unrequested end goes to the lead while it lives, else to the project's coordinator ([coordinators.md, "Unrequested ends"](../specs/coordinators.md#unrequested-ends)).
- **Standing coordinators.** With `standing_leads_allowed` off, a stream's `lead` cannot be set to `standing` (`400 invalid`), and a stream that has it keeps its live coordinator until the owner releases or stops it but starts no new one.
- **Nested sessions** (a Claude Code subagent, a CLI a worker runs) stay as they are: observed, drawn as satellites, never a worker of the caps ([session-discovery.md, "Nested sessions"](../specs/session-discovery.md#nested-sessions)). They take their parent's stream. Whether they count against a budget is proposal 0011's question, not this one's.

## Messages: who reports to whom

Two address forms extend existing ones. Both already pass `ValidAddressForm` (`internal/protocol/messaging.go`), since a project slug holds no `/`, so senders and older daemons need no change; only the console's resolver learns them.

| Address | Resolves to |
|---|---|
| `coordinator:<project>/<stream>` | The stream's live coordinator (standing or lead); without one, the project's live coordinator; without either, `404 not_found` |
| `project:<project>/<stream>` | Every live session of the stream but the sender, with the `project:` guards ([messaging.md, "Guards"](../specs/messaging.md#guards)) |

| Who | Reports to | Asks (`atc_ask`) go to |
|---|---|---|
| A worker of a stream | `coordinator:<project>/<stream>`, or a sub-lead's handle for the sub-lead's workers | The stream's live coordinator, else the project's, else the owner ([owner-requests.md, "Who asks, and where it goes"](../specs/owner-requests.md#who-asks-and-where-it-goes)) |
| A worker without a stream | `coordinator:<project>`, as today | As today |
| An on-demand lead | `coordinator:<project>` | The project's coordinator |
| A sub-lead | The lead that launched it, by handle | That lead |
| A standing stream coordinator | The owner, as a project's coordinator does | The owner |
| The project's coordinator | The owner, as today | The owner |

The owner's broadcast selection gains **Stream** beside role, project and machine ([messaging.md, "Owner broadcasts"](../specs/messaging.md#owner-broadcasts)).

## Limits, switches and autonomy

| Control | With streams |
|---|---|
| Autonomy level | The project's, for every coordinator of it. A stream has no level of its own |
| `max_workers` | The project's cap binds all its workers; a stream's cap binds its own as well |
| Launch rate, ceiling, machine safeties | Unchanged; a lead counts in the launch rate and on the machine's cap |
| Leads | `leads_allowed`, `max_leads`, `max_leads_per_stream` and `lead_depth` bind every lead launch |
| Pause project | Holds every session of the project, stream coordinators and leads included |
| Stop project workers | Stops workers and on-demand leads; standing stream coordinators keep running, as the project's coordinator does |
| Hands off | Pauses every session with the coordinator role, so every stream coordinator and lead too: the hold reads the role, as it does today ([roles.md, "Autonomy and kill switches"](../specs/roles.md#autonomy-and-kill-switches)) |

## Settings

Every automatic behaviour streams add is a setting with a stated default. Project settings, in the Streams section of the project's Settings:

| Setting | What it controls | Default |
|---|---|---|
| `streams_from_tracker` | `propose` shows **Make a stream** for each tracker project without a stream; `create` makes the stream | `propose` |
| `leads_allowed` | Whether the project's coordinator may start on-demand leads | On |
| `lead_depth` | Levels of sessions below the project's coordinator, 2 or 3 | 2 |
| `max_leads` | Live leads in the project at once, 1 to 12 | 3 |
| `max_leads_per_stream` | Live leads in one stream, sub-leads included, 1 to 4 | 1 |
| `standing_leads_allowed` | Whether a stream may have a standing coordinator | On |

Each stream's own settings: `lead` (default `none`), `max_workers` (default empty: the project's cap alone), and its notes file (default none). The views' choices, remembered with the filters: the Work page's **Group by** (Stream when the project has streams, else Assignee), the Work radar's sectors (Streams when the project has streams, else Labels), and the Sessions radar's sector mode (as today; Streams is offered, never chosen for the owner). The defaults start nothing: a stream gets a coordinator or a lead only when the owner sets its `lead`.

## What a project with no streams sees

Nothing new. The table is empty and `stream_id` is NULL everywhere; briefs render byte for byte as today (their golden files gain cases with streams and keep their current ones); the Work page groups by assignee and the Work radar by label; the Sessions radar offers no Streams mode; addresses, ask routing and tool rights take today's paths; and R13's "at most one coordinator per project" holds. The PRD's wording becomes "one per project, and one per stream the owner gives its own".

## Cost

Every coordinator turn reads the coordinator's whole context, and after an idle gap that read is a cache miss. So a coordinator's daily cost is roughly its context size times the turns it takes, inflated by how often the cache has gone cold. The shapes differ in how many contexts exist and how big each is; the total number of messages is about the same in all three, because it comes from the work.

**Assumptions** (all estimates; the worksheet that produced the numbers is kept with the review material outside this repository):

| Assumption | Value | Why |
|---|---|---|
| Unit | Input-equivalent tokens (IET): uncached input ×1, a 5-minute cache write ×1.25, a cache read ×0.1, output ×5 | Anthropic's API multipliers ([prompt caching, "Pricing"](https://platform.claude.com/docs/en/build-with-claude/prompt-caching)) and a 1:5 input-to-output price. Subscription windows do not publish their weighting; this is a proxy for comparing shapes, not a price. Some models read cache at ×0.05, which lowers every row alike |
| Work | 6 worker tasks a day, 2 per stream, 3 streams | A limited budget |
| A coordinator turn | 4 model calls; 5k new tokens written; 1.5k output | One message handled with a few tool calls (read the tracker, launch, reply) |
| Turns per task | 5 (claim and launch, the worker's report, the review request, the review's answer, merge and report) | The work cycle ([coordinators.md, "Work cycle"](../specs/coordinators.md#work-cycle)) |
| Other turns | A: 10 (owner 5, console notices 5). B: 6 per stream (owner 2, notices 2, cross-stream 2). C: the project's coordinator 8 plus 3 per lead (launch it, its two reports); a lead 2 beyond its tasks | Overhead that each extra coordinator duplicates |
| Average context | A: 80k (three streams' state in one conversation). A': 55k (the same coordinator with notes files and compaction). B: 55k each; the project's coordinator 40k. C: 50k, leads 45k | Brief about 30k, plus conversation |
| Cold turns (cache expired) | A 70%, B 85%, the project's coordinator in B 90%, C 80%, leads 75% | Turns wait on workers for longer than 5 minutes; fewer messages per coordinator means more cold turns |
| A start | 1.25 × 30k brief per coordinator a day; a lead also reads 5k of notes | |
| Workers | 1.2M IET a task (0.9M implementation, 0.3M review): 7.2M a day, the same in every shape | 60 mostly warm calls at a 70k average context |

**Arithmetic.** One turn costs `f × 1.25C + (1 − f) × 0.1C + 3 × 0.1C + 1.25 × 5k + 5 × 1.5k`, where C is the context and f the share of cold turns. A shape's day is its turns times that, plus its starts.

- A: one turn is 0.7 × 100k + 0.3 × 8k + 24k + 6.25k + 7.5k = 110k; 40 turns = 4.41M, plus a 37.5k start = **4.44M**.
- A': one turn at C = 55k is 80k; 40 turns = 3.20M + 0.04M = **3.24M**.
- B: one turn at C = 55k, f = 0.85 is 89.5k; 16 turns = 1.43M + 0.04M = 1.47M a stream; three streams = **4.41M**. With the project's coordinator as well (8 turns of 71k + 0.04M = 0.61M): **5.02M**.
- C: the project's coordinator, 17 turns of 79.75k + 0.04M = 1.39M; each lead, 12 turns of 70.6k + 1.25 × 35k = 0.89M; three leads = 2.67M; together **4.06M**.

| Shape | Coordinators a day | With workers | Coordinators' share | All turns warm | All turns cold |
|---|---|---|---|---|---|
| A, one coordinator at 80k | 4.44M | 11.64M | 38% | 1.87M | 5.55M |
| **A', one coordinator at 55k, with notes** | **3.24M** | **10.44M** | **31%** | 1.47M | 4.00M |
| B, three stream coordinators | 4.41M | 11.61M | 38% | 1.83M | 4.86M |
| B with the project's coordinator too | 5.02M | 12.22M | 41% | 2.10M | 5.51M |
| C, project coordinator and leads | 4.06M | 11.26M | 36% | 1.89M | 4.73M |

**What the estimate says.**

1. Coordinators are a third of the spend or more at this size, so their shape matters; their context size and cold turns matter more than their count. The cheapest row is one coordinator that keeps its context small with notes and compaction (A'), about 35% below B with a project coordinator.
2. More coordinators do not save tokens: B costs the same as A at a larger context and more than A' at the same one, because every coordinator repeats the overhead (the owner's messages, notices, the tracker reads, the coordination between streams) and takes more cold turns.
3. Leads (C) cost about a quarter more than A' and less than B, because a lead lives only while its stream has work and starts with a small context; they pay off when a stream's batch is large enough that the project's coordinator would otherwise carry its detail all day.
4. If Claude Code keeps a longer cache for subscription sessions (unverified), every row falls toward the "all turns warm" column and the shapes come within about 0.6M a day of each other.

So the recommended setup for a limited budget is A' (one coordinator, streams with notes), with a lead for a stream only when its batch is large.

## Not now

- A milestone as a scope (the work item has no milestone field), and tracker projects of other trackers (GitHub Projects v2, Jira epics, GitLab milestones) until each reader returns a project per item.
- An autonomy level, a pause or a budget per stream: the project's controls and proposal 0011 cover them.
- Setting a stream on an observed or driven session from its page.
- Checking a change's files against a stream's paths in the console: the console sees no diff, and the reviewer does.

## Migration in slices

All four slices are built. Each is one pull request with its spec change, its tests and a task record. W1 and W2 are views and labels: they change no rights and nothing about coordinators.

| Slice | Changes | Specs |
|---|---|---|
| **W1. Streams as views** | The migration (the whole table and every project setting, `lead` accepted only as `none` until W3); the routes and Settings' Streams section; `project` on the work item from the Linear reader (unless E6 has it); each item's stream and `stream_proposals` in the snapshot; `streams_from_tracker` with Make a stream, `create` and `stream_skip`; lanes and the Work radar's sectors by stream | data-model.md ("Workstreams", the migration); work.md ("The work item", "Linear", "The Work page", "Owner routes", "Database cost"); console-api.md (project JSON) |
| **W2. Launches carry their stream** | `sessions.stream_id` set by `atc_launch {stream}`, the owner's launch, relaunch, `for_lane` and nested sessions; the stream block in the opening prompt; the project coordinator's Streams section and `.Streams`; `coordinator:<project>/<stream>` (resolving to the project's coordinator, since no stream has one yet) and `project:<project>/<stream>`; the Sessions radar's Streams mode; the broadcast's Stream selection; `?stream=` | coordinators.md ("Tools", "The brief", "Opening prompts"); messaging.md ("Addressing", "Owner broadcasts"); console-api.md ("The radar", sessions); session-discovery.md ("Nested sessions") |
| **W3. A coordinator per stream** | `lead: standing` under `standing_leads_allowed`: start, adopt and release through the `standing` interface (`internal/console/coordinators/standing.go`) as a third implementation; a stream coordinator's brief; its scoped tool rights and launches; the stream's `max_workers`; ask routing to the stream's coordinator; the path and clash rules in both briefs and in the reviewer's; R13's wording | coordinators.md ("Coordinator sessions", "Who may call a tool", "Limits", "Rules in the coordinator brief"); roles.md ("The brief", reviewer); owner-requests.md ("Who asks, and where it goes"); PRD R13 |
| **W4. On-demand leads** | `lead: on_demand`; `leads_allowed`, `lead_depth` with sub-leads, `max_leads` and `max_leads_per_stream`; `atc_launch {stream, lead: true}` with its checks and approval; the lead on the machine cap and in the launch rate; the idle safeguard and unrequested-end fallbacks for leads and sub-leads; proposal 0011's budget guard on every lead launch and every launch a lead makes, when the project has it on | coordinators.md ("Tools", "Limits", "Idle-worker safeguard", "Unrequested ends", "Kill switches"); roles.md ("Who may do what") |

W1 needs E6's scope to be useful for Linear, and works for label and path streams without it. W3 and W4 are independent of each other after W2.

## Decisions for the owner

1. **Ship streams as views (W1, W2) now, and per-stream coordinators (W3) and leads (W4) only when wanted.** *Recommended:* yes. Run the monorepo as A' for a week first: one coordinator, a stream per Linear project with a notes file and its service's paths. The estimate says it is the cheapest shape, and W3 and W4 then answer a need the owner has seen rather than one predicted.
2. **Streams from the Linear scope are proposed, not created.** Each Linear project in scope without a stream shows **Make a stream** on the Work page; nothing is created by a tracker read. *Recommended:* yes; a read never writes, and a one-off Linear project does not become a stream with a notes file and a lane the owner did not ask for.
3. **Delegation is by on-demand leads, two levels deep, not by workers that start sessions.** A lead is a managed session with coordinator rights over one stream, launched by the project's coordinator, under the same limits, approvals and switches, and proposal 0011's guard; workers keep never launching. *Recommended:* yes; a worker's own child sessions are observed and escape the caps, approvals and the idle safeguard, while a lead's workers are ordinary launches that every existing control already covers.

## Decision

Accepted by the owner on 2026-12-28, with these changes to the recommendations:

1. **All four slices are built**, W1 to W4, not only W1 and W2.
2. **Streams from Linear follow a project setting**, `streams_from_tracker`: `propose` (the default) shows **Make a stream** for each Linear project in scope without a stream, and `create` makes the stream automatically.
3. **Delegation is by on-demand leads, under the owner's control**: settings for whether leads are allowed, their depth (default 2), their caps, and whether a stream may have a standing coordinator.

Two further decisions:

4. **The owner always controls how CodeATC works.** Every automatic behaviour is a setting with a stated default, as [Settings](#settings) lists them.
5. **Migration numbers.** Task P7 takes 0045 and task E6 takes 0046; W1 takes the next free number when it is built.
