# Proposal 0003: trackers and the Work view

- **Status:** accepted for A5 (W2 to W5, specified in [work.md](../specs/work.md)); W1 GitHub specified by E1 in [work.md](../specs/work.md#github), GitLab by E5 in [work.md](../specs/work.md#gitlab); other API trackers deferred
- **Date:** 2026-12-21
- **Builds on:** [proposal 0001](./0001-portable-deployments.md) ([Trackers and memory](./0001-portable-deployments.md#trackers-and-memory), phase E), phase A1 (`projects.tracker_kind` and `tracker_ref`, `sessions.issue_ref`, `LAB_ISSUE`, the split brief), and proposal 0002 (branch `spec/0002-resume`: session handles, `markdown.js`, the shared path check of [owner requests](./0002-schedules-handles-terminals.md#files-and-artifacts), follow-up F2)
- **Amends:** proposal 0001's non-goal "Calling tracker APIs from the console" ([Where the data comes from](#where-the-data-comes-from)), and its phase E
- **Affects:** [data-model.md](../specs/data-model.md), [coordinators.md](../specs/coordinators.md), [console-api.md](../specs/console-api.md), [worker-protocol.md](../specs/worker-protocol.md), [terminal.md](../specs/terminal.md), [security.md](../specs/security.md), [architecture.md](../specs/architecture.md), and a new spec, `work.md`

Projects track work in different places. CodeATC names a project's tracker in its brief today, but the owner cannot see the work itself: what is in progress, which session is on it, and what is ready next. Beads has no interface of its own at all.

This proposal adds:

| Part | What the owner gets |
|---|---|
| [Trackers](#trackers) | Eight tracker kinds, chosen per project in its Settings dialog: none, Beads, task files, GitHub, GitLab, Linear, YouTrack, Jira (GitLab added by E5; Jira added on 2026-12-23 at the owner's request) |
| [The Work view](#the-work-view) | A board and a list of the project's items on its page, with the sessions on each item, the ready queue and an item's detail; a summary on the project list |
| [`lab_progress`](#lab_progress) | Agents say which item they are on and how it goes, in one call, for every tracker, `none` included |
| [Brief fragments](#brief-fragments) | How the coordinator and its workers claim, progress and close items, per tracker |

The design in one paragraph: **`labd` reads the tracker, read-only, on one machine the owner picks, and only while someone looks.** It reads Beads with `bd --readonly --json` and task files from the project's checkout, as the planned file browser (F2) will read files; for GitHub, GitLab, Linear, YouTrack and Jira it calls their APIs with a credential that stays on that machine. The console stores no tracker credential and no item, only a small summary per project, written when it changes. Agents keep changing items with their own tools, and add one `lab_progress` call so the console knows which session works on what.

## Findings

What the projects on the owner's machines used to track work, read on December 21, 2026. The public record leaves out the names of the owner's private projects; the formats are what the design rests on.

### How the projects track work

| Project | Where work is tracked | Conventions |
|---|---|---|
| This repository, before it was published | `odd/tasks/*.md`, one file per task or release (`T9-coordinators.md`, `v0.2.3-mobile-terminal.md`, `F1-multi-repo-projects.md`) | Prose records: a `# <ID> <title>` heading, the branch and base on the first lines, then Scope, Decisions, Test evidence, Deferred. No status line and no checkboxes: Git is the record (the ODD rule "a commit per task"). Those records stay in the private repository's history; the public repository keeps the workflow, with records written for a public reader ([odd/README.md](../../odd/README.md)) |
| RopeShift | `odd/tasks/*.md` and `odd/resume.md` ("the current state of the work") | A task file holds `## Tasks` with checkbox items, each `- [x]` or `- [ ]` followed by an ID (`B4`), a branch, a pull request, the model, and the merge commit once merged. Unchecked items are what is left |
| RopeShift and two private projects | `plan/*.md` in RopeShift's plan format | TOML front matter between `+++` lines: `kind = "milestone"`, `id`, `title`, `priority`, `depends_on = [...]`, `[[exit_criteria]]` |
| A private application project | `docs/development/ledger.md`, the work ledger, "the only place that says where the work stands"; `odd/tasks/*.md` for each unit's record and plan | One table per session (`## <session>`) with columns Unit, Contract, Waits on, State, Head, Next. The Unit cell starts with the unit's ID in bold. States: `queued`, `ready`, `building`, `in review`, `fix round`, `approved`, `approved on condition`, `landed`, `blocked`; no `cancelled`, a retired row keeps its state with a dated note. Waits on lists unit IDs, `(approved)` relaxing a dependency. One writer: the design session. In the ledger that day: 702 `landed`, 188 `queued`, 29 `blocked`, 17 `ready`, 6 `building` rows. Task records carry a `**Status: <word>.**` line on line 3 when they have one (`Proposed`, `in progress`, `Done November 17, 2026`, `paused`), and chunk checklists `- [x] C4.1: ...` |
| A private study project | Nothing tracked | — |

Beads is configured in two projects and used in neither:

- The ledger project's `.beads` points at a shared Dolt server (server mode), and its `AGENTS.md` says Beads is paused: "never create, claim, or change an issue. The work ledger is the only status."
- Another project's `.beads` holds only a `config.yaml` with the same server; it was never initialized.

GitHub carries pull requests only: RopeShift has 454 pull requests and no issue, and this project's repositories 37 and none. The machine's `gh` login lacks the `read:project` scope, so it cannot list Projects v2 today (`gh auth refresh -s read:project` adds it).

**What follows:** the tracker the owner actually uses is markdown in the workspace. A Work view that reads only Beads and APIs would show nothing for any project on this machine. Task files ship with Beads, first.

### Beads

Read with `bd` 1.3.4 on this machine, against a disposable embedded database in a scratch directory:

- **Reads with JSON.** `bd list --json` (filters by status, assignee, label, priority, type, parent, `--ready`, `--all`; `--brief` drops the free-form text), `bd show <id> --json` (the whole issue with its dependencies), `bd ready --json` (open issues with no active blocker), `bd status --json` (counts by status, `ready_issues` included), `bd count --json`, `bd where --json` and `bd context --json` (which database a directory resolves to). `bd schema` prints the JSON Schema of the issue and dependency records, reflected from bd's own types.
- **Statuses:** `open`, `in_progress`, `blocked`, `deferred`, `closed`, `pinned`, `hooked`, and custom ones from `status.custom`, each in a category (`active`, `wip`, `done`, `frozen`) that decides whether it is ready work (`bd statuses --json`).
- **An issue** has `id`, `title`, `status`, `priority` (0 highest to 4), `issue_type` (bug, feature, task, epic, chore, decision, ...), `assignee`, `owner`, `labels`, `dependencies` (types `blocks`, `parent-child`, `waits-for`, `related`, `discovered-from`, `supersedes`, and more), `dependency_count`, `dependent_count`, `description`, `design`, `acceptance_criteria`, `notes`, `external_ref`, `created_at`, `updated_at`, `started_at`, `closed_at`, and a claim lease (`heartbeat_at`, `lease_expires_at`).
- **Claims name the actor.** `bd update <id> --claim` sets `status` to `in_progress` and `assignee` to the actor, which is `--actor`, else `$BEADS_ACTOR`, else Git's `user.name`, else `$USER`, with a five-minute lease that `bd heartbeat` renews and `bd reclaim` returns to ready. Every agent on a machine is the same Git user, so without `BEADS_ACTOR` the assignee says nothing about which session claimed the issue.
- **Where the database is.** A `.beads` directory in the repository, found from the working directory (`-C <dir>` sets it), in one of these modes: embedded Dolt in `.beads/embeddeddolt` (the default; each clone has its own database), a Dolt server (`dolt.mode: server` with host and port; `--database <name>` picks a database on it), an experimental proxied server, or JSONL only (`no-db`). A worktree redirects to its main checkout's `.beads`. `--global` uses a shared `beads_global` database on the server.
- **Cost of a read.** About 30 ms and 80 MB of memory per command on the embedded database, for `list --json --all`, `ready --json` and `show --json` alike. A server-mode read adds a network round trip to the Dolt server.
- **Safety.** `--readonly` blocks every write ("for worker sandboxes"). `bd sql` runs raw SQL and is never needed for reading. `bd serve` serves the same operations over loopback HTTP, with an OpenAPI document; it would save a process per read, but it is one more service to supervise, so this proposal does not use it.
- **Telemetry.** bd sends anonymous usage metrics (the command's name, the version and the platform) to its authors by default, and they are on for this machine. The binary reads `DO_NOT_TRACK`. A `labd` that ran `bd list` every few seconds would send an event each time, so `labd` sets `DO_NOT_TRACK=1` for its own reads.
- **Change journal.** `bd events` reads an ordered journal of mutations, off by default and per replica. It is not needed: a read is cheap enough to repeat and compare.

### GitHub Issues and Projects

- **Issues** come from REST or GraphQL, or `gh issue list --json` with fields such as `number`, `title`, `state`, `stateReason`, `assignees`, `labels`, `milestone`, `parent`, `blockedBy`, `blocking`, `projectItems`, `updatedAt`, `url` (the installed `gh` 2.106.0 lists them). Sub-issues give a parent, and issue dependencies give `blockedBy` and `blocking`.
- **Projects v2** are GraphQL only. A project has fields; the status is a single-select field, named `Status` by default, whose value on an item is a `ProjectV2ItemFieldSingleSelectValue` with the option's `name` and `optionId`. `gh project item-list <number> --owner <owner> --format json` lists items with their field values and filters with the Projects syntax (`-status:Done`); `gh project field-list` lists the fields and options. Reading needs the `read:project` scope. Writes go through `updateProjectV2ItemFieldValue` ([GraphQL reference: projects](https://docs.github.com/en/graphql/reference/projects), [gh project item-list](https://cli.github.com/manual/gh_project_item-list)).
- **Limits.** GraphQL allows a user 5,000 points an hour, at most 2,000 points a minute, and 100 concurrent requests; a small query costs one point ([GraphQL rate limits](https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api)). A REST request answered `304 Not Modified` to an `If-None-Match` does not count against the primary limit, provided it is authorized, and the ETag depends on the token ([REST best practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api)).
- **MCP.** GitHub's official MCP server enables the `repos`, `issues` and `pull_requests` toolsets by default; a `projects` toolset (`list_projects`, `list_project_fields`, `list_project_items`, `get_project_item`, `update_project_item`, ...) is opt-in. The remote server takes `X-MCP-Toolsets` and `X-MCP-Readonly` headers, and the local one `--read-only` ([toolsets](https://docs.github.com/en/copilot/how-tos/provide-context/use-mcp-in-your-ide/configure-toolsets), [projects changelog](https://github.blog/changelog/2025-10-14-github-mcp-server-now-supports-github-projects-and-more/)). Agents already have `gh`, which covers everything they need.
- **Webhooks** need a public HTTPS receiver, which CodeATC never is.

### YouTrack

Phase E3 specifies the implemented credential format, State mapping, dependency
direction, paging, and brief in [work.md, YouTrack](../specs/work.md#youtrack).

- **REST:** `GET /api/issues?query=project: <short name>&fields=idReadable,summary,updated,resolved,customFields(name,value(name,isResolved)),links(...)`. Fields are returned only when named in `fields`; `$top` pages (without it, the instance's export limit applies). The state is the `State` custom field, whose bundle values carry `isResolved`. Authentication is `Authorization: Bearer <permanent token>` ([issues with all values](https://www.jetbrains.com/help/youtrack/devportal/api-howto-get-issues-with-all-values.html), [custom fields](https://www.jetbrains.com/help/youtrack/devportal/api-concept-custom-fields.html)).
- **MCP:** a remote server built into YouTrack since 2025.3, at `<instance>/mcp` over Streamable HTTP. OAuth per user (client registration by CIMD, which an administrator allows, or a manual client; no dynamic registration), or a permanent token with the YouTrack scope as a Bearer header. Read tools include `search_issues` (YouTrack query syntax), `get_issue`, `get_issue_comments` and `get_issue_fields_schema`; write tools include `update_issue`, `change_issue_assignee`, `add_issue_comment` and `link_issues`; `readOnlyTools=true` on the URL keeps only the read tools ([remote MCP server](https://www.jetbrains.com/help/youtrack/server/model-context-protocol-server.html), [2025.3 announcement](https://blog.jetbrains.com/youtrack/2025/10/youtrack-introduces-a-remote-mcp-server-and-new-apps/), [permanent tokens](https://www.jetbrains.com/help/youtrack/server/manage-permanent-token.html)).
- A permanent token has one scope, YouTrack, never expires, and acts as its account, so a read-only reader needs an account whose permissions are read-only.

### Jira

Added on 2026-12-23. The API facts below were rechecked against Atlassian documentation for E4 on 2026-12-25.

- **REST (Cloud):** `GET /rest/api/3/search/jql?jql=project = <KEY> AND (statusCategory != Done OR resolved >= -14d)&fields=summary,status,assignee,priority,parent,labels,issuelinks,updated,resolution`. It replaced the offset-paged `/rest/api/3/search`, and pages with a `nextPageToken` cursor rather than `startAt`. Paging runs in order. Forum reports show `isLast` not always set and tokens that repeat a page, so the reader rejects repeated tokens and stops at the 500-item cap ([JQL search](https://confluence.atlassian.com/display/JIRAKB/Run+JQL+search+query+using+Jira+Cloud+REST+API), [nextPageToken reports](https://community.developer.atlassian.com/t/jira-cloud-rest-api-v3-search-jql-slower-fetching-with-nextpagetoken-no-totalissues-any-workarounds/90176)). Jira may return fewer results than `maxResults` asks for.
- **Authentication:** an API token with the account's email, as Basic `base64(email:token)`. A read-only reader uses an account with read permissions or a scoped token limited to the endpoint's read scopes. Scoped tokens use `https://api.atlassian.com/ex/jira/<cloud-id>`, as the [API token documentation](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/) requires; `read:jira-work` is the documented classic OAuth read scope. Data Center uses a personal access token as `Bearer` and `/rest/api/2/search`.
- **Limits:** a per-endpoint burst limit per second, and points-based quotas. The quotas apply to Forge, Connect and OAuth apps, not to API-token traffic. The reader handles `429` with `Retry-After` whatever the cause ([rate limiting](https://developer.atlassian.com/cloud/jira/platform/rate-limiting), [evolving limits](https://www.atlassian.com/blog/platform/evolving-api-rate-limits)).
- **MCP:** Atlassian's Rovo MCP server at `https://mcp.atlassian.com/v2/mcp`, with OAuth 2.1, or API tokens once an organization admin allows them. Read tools need `read:jira:agent-interface` and write tools `write:jira:agent-interface`, so a read-scoped token keeps an agent to reads ([Rovo MCP](https://developer.atlassian.com/cloud/rovo-mcp/), [authentication](https://developer.atlassian.com/cloud/rovo-mcp/guides/authentication-and-authorization/), [supported tools](https://support.atlassian.com/atlassian-rovo-mcp-server/docs/supported-tools/)).
- **Webhooks** need a public URL, so they are out ([Non-goals](#non-goals)).

### Linear

- **GraphQL** at `https://api.linear.app/graphql`. A personal API key goes in `Authorization` without `Bearer`; an OAuth token with `Bearer`. A key can be created with the Read permission only ([GraphQL](https://linear.app/developers/graphql)).
- **States:** each team's workflow states have a type: `triage`, `backlog`, `unstarted`, `started`, `completed`, `canceled`; teams name their own states within the types ([issue status](https://linear.app/docs/configuring-workflows)). Issues have `identifier` (`ENG-123`), `title`, `state`, `assignee`, `priority` (0 none, 1 urgent to 4 low), `parent`, `labels`, relations (blocks, blocked by, related), `branchName`, `url`, `updatedAt`.
- **Limits:** per user and hour, 2,500 requests and 3,000,000 complexity points for an API key, 5,000 requests and 2,000,000 points for an OAuth app; one query at most 10,000 points; `429` with `RATELIMITED` and `Retry-After` ([rate limiting](https://linear.app/developers/rate-limiting)).
- **MCP:** `https://mcp.linear.app/mcp` over Streamable HTTP, OAuth 2.1 with dynamic client registration, or an API key or token as `Authorization: Bearer`; `https://mcp.linear.app/mcp/readonly` exposes read tools only ([Linear MCP](https://linear.app/docs/mcp)).
- **Webhooks** exist for issue changes but need "a publicly accessible HTTPS, non-localhost URL" ([webhooks](https://linear.app/developers/webhooks)).

## Goals

1. **One view of the work** for every tracker kind, on the project's page, usable on a phone.
2. **Which session is on what**, for managed and observed sessions, from the console's own data and what agents report.
3. **A usable view of a Beads database**, since Beads has none.
4. **No load while nobody looks.** No tracker read without a viewer, no database write unless a value changed.
5. **No new place for credentials.** The console's database and settings hold none, as proposal 0001's threat model promises.

## Non-goals

- Editing items from the console. The view is read-only; agents and the owner change items with the tracker's own tools. A later proposal can add writes, through the same `labd` path.
- Webhooks. CodeATC is never reachable from the internet.
- Azure DevOps and other trackers. GitLab was added by E5 with project issues and optional board label states, as [work.md](../specs/work.md#gitlab) specifies. The model and the reader interface leave room for them. (Jira was a non-goal until 2026-12-23, when the owner asked for it.)
- Replacing Beads, a tracker's own interface, or an agent's MCP server for its tracker.

## Trackers

| Kind | `tracker_ref` | Item IDs (`issue_ref`) | Default branch for an item |
|---|---|---|---|
| `none` | — | as today: `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` | `lab/<issue>` |
| `beads` | the database: a name on a Dolt server, or empty for the checkout's own `.beads` | `<prefix>-<hash or number>`, as today | `lab/<issue>` |
| `files` | a glob relative to the home repository's checkout, such as `odd/tasks/*.md`, or one file in table form, such as `docs/development/ledger.md` | the file's stem, or the table's ID cell, with the same pattern as `none` | `lab/<issue>` |
| `github` | `owner/repo`, optionally with a project: `owner/repo` plus `users/<login>/projects/<n>` or `orgs/<org>/projects/<n>` | `#123`, or `owner/repo#123` for another repository: `^([A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100})?#[1-9][0-9]{0,9}$` | `lab/issue-123` |
| `linear` | the team key, such as `ENG`, optionally with a project | `ENG-123`: `^[A-Z][A-Z0-9]{0,9}-[1-9][0-9]{0,9}$` | `lab/eng-123` (Linear links a branch that holds the identifier) |
| `youtrack` | the project's short name, such as `PRJ`; `tracker_config` holds the HTTPS instance URL and `token_file` | `PRJ-12`, the same pattern as Linear | `lab/prj-12` |
| `gitlab` | project path, optional board ID and exact HTTPS API base | `#123` or `example/group/repo#123` | `lab/issue-123` |
| `jira` | the site URL and the project key, such as `https://example.atlassian.net` and `PRJ` | `PRJ-123`, the same pattern as Linear | `lab/prj-123` (Jira's development panel links a branch that holds the key) |

`tracker_kind` keeps its column, and its `CHECK` widens in a migration. `tracker_ref` stays the one reference the brief names. What else a kind needs goes in a new `tracker_config` column, JSON validated in Go per kind ([Settings](#settings)), and `tracker_machine_id` names the machine whose `labd` reads ([Where the data comes from](#where-the-data-comes-from)).

## The work item

Every reader returns the same shape. The console never stores it; it lives in `labd`'s last snapshot and in the console's memory while a view is open.

| Field | Meaning |
|---|---|
| `id` | The tracker's key: `bd-42`, `T9-coordinators`, `#123`, `ENG-123`, `PRJ-12` |
| `title` | One line, at most 300 bytes |
| `state` | The normalized category: `backlog`, `todo`, `in_progress`, `in_review`, `blocked`, `done`, `canceled` |
| `state_label` | The tracker's own name for the state (`fix round`, `In Review`, `deferred`) |
| `ready` | True when the item is `todo` and nothing it waits on is open: the ready queue |
| `priority` | 0 (highest) to 4, or null; each tracker's scale maps onto it |
| `type`, `labels` | The tracker's type and labels, when it has them |
| `assignee` | The tracker's assignee: a login, a name, or a session handle |
| `parent`, `blocked_by`, `blocks` | Item IDs; `blocked_by` lists only open blockers when the tracker says which are open |
| `progress` | `{done, total}` of an item's checklist, for task files |
| `url` | The item in the tracker's own interface (GitHub, Linear, YouTrack); for Beads and task files, none until F2, then the file browser's link to the file |
| `created_at`, `updated_at`, `closed_at` | When the tracker says |
| `body` | Markdown, at most 64 KiB, sent only for one item's detail, never in a list |

The console adds `sessions`: the lanes on the item ([Sessions on an item](#sessions-on-an-item)).

### How each tracker maps

| Tracker | `state` from | `ready` | Dependencies and parent |
|---|---|---|---|
| Beads | `open` → `todo`; `in_progress`, `hooked` → `in_progress`; `blocked` → `blocked`; `deferred` → `backlog`; `closed` → `done` (`canceled` when its close reason starts with "won't" or names a duplicate or a superseding issue); `pinned` → `todo`; a custom status by its category (`active` → `todo`, `wip` → `in_progress`, `done` → `done`, `frozen` → `backlog`) | `bd ready --json` | `blocks` and `waits-for` dependencies to `blocked_by`; `parent-child` to `parent` |
| Task files | The file's declared state, mapped by the state table ([Task files](#task-files)) | `todo`, and every ID in `depends_on` is `done` | `depends_on`, `parent` |
| GitLab | Open → `todo`, assigned → `in_progress`, closed → `done`; optional board label lists and owner mappings supply open states ([work.md](../specs/work.md#gitlab)) | Mapped `todo`; agents inspect dependencies in GitLab | Not fetched |
| GitHub | With a project: the `Status` field's option, mapped by name (`Todo` → `todo`, `In Progress` → `in_progress`, `In Review` → `in_review`, `Done` → `done`; an unknown option → `todo`, editable in Settings), and a closed issue is `done`, or `canceled` when its `stateReason` is `NOT_PLANNED` or `DUPLICATE`. Without a project: open → `todo`, open with an assignee → `in_progress`, closed as above | `todo` with no open `blockedBy` | `blockedBy`, `blocking`, `parent` (sub-issues) |
| Linear | The state's type: `triage`, `backlog` → `backlog`; `unstarted` → `todo`; `started` → `in_progress`, or `in_review` when the state's name contains "review"; `completed` → `done`; `canceled` → `canceled` | `todo` with no open "blocked by" relation | relations, `parent` |
| Jira | The status's category: `new` → `todo` (`backlog` when the status is named "Backlog"; search alone cannot infer sprint membership); `indeterminate` → `in_progress`, or `in_review` when the status's name contains "review", `blocked` when it contains "block" or "wait"; `done` → `done`, or `canceled` when the resolution is "Won't Do", "Duplicate" or "Cannot Reproduce". Mapped by name, editable in Settings | `todo` with no unresolved "is blocked by" link | issue links (Blocks), `parent` |
| YouTrack | The `State` field: a resolved value → `done` (`canceled` for a name such as "Won't fix", "Duplicate", "Obsolete"); otherwise mapped by name (`Submitted`, `Open` → `todo`, `In Progress` → `in_progress`, a name containing "review" or "verif" → `in_review`, a name containing "block" or "wait" → `blocked`), editable in Settings | `todo` with no unresolved "depends on" link | "depends on", "subtask of" |

Name-based mappings are defaults. The Settings dialog lists the states the tracker reported and lets the owner set each one's category ([Settings](#settings)).

### Task files

Two layouts, because the projects use both:

**One file per item** (`odd/tasks/*.md`, `plan/*.md`). The ID is the file's stem; the title is the first `# ` heading, else the stem. The state comes from the first of these that the file has:

1. Front matter, YAML between `---` lines or TOML between `+++` lines: `status`, and optionally `owner`, `depends_on`, `parent`, `priority`, `labels`, `id` (which replaces the stem). RopeShift's plan files already have `id`, `priority` and `depends_on`.
2. A status line among the first 10 lines: `Status: <word>`, `**Status:** <word>` or `**Status: <word>.**`, case ignored; the first word or words before a date or a period are the state (`Done November 17, 2026` is `done`).
3. Checkboxes (`- [ ]` and `- [x]`): none checked → `todo`, some → `in_progress`, all → `done`. They also give `progress`, and the detail lists them as the item's checklist with each item's leading ID (`B4`, `C4.1`).
4. Nothing: the state is `unknown`, shown in its own column. The codeatc and lab-console records land here; the brief asks coordinators to add a status ([Brief fragments](#brief-fragments)).

**One table** (a ledger). The file holds markdown tables whose header has a `State` or `Status` column. Each row is an item: the ID is the first bold text of the first column (else the first cell's first word), the title the rest of that cell's first sentence, the state the State cell without backticks, `depends_on` the IDs in a `Waits on` or `Depends on` column (split on `;` and `,`, `—` for none), and the heading above the table becomes `assignee` (the ledger of the findings heads each table with the session that owns it). Rows under a heading named `Landed` or `Done` are `done` whatever their cell says. The owner names the columns in Settings when they differ.

**The state table** maps a declared word to a category. Its default, which the owner extends in Settings: `todo`, `open`, `queued`, `ready`, `proposed`, `planned`, `not started` → `todo`; `backlog`, `paused`, `deferred`, `icebox` → `backlog`; `in progress`, `building`, `doing`, `started`, `fix round`, `wip` → `in_progress`; `in review`, `review`, `approved`, `approved on condition` → `in_review`; `blocked`, `waiting`, `hold`, `on hold` → `blocked`; `done`, `landed`, `merged`, `closed`, `complete`, `shipped` → `done`; `canceled`, `cancelled`, `retired`, `dropped`, `won't do` → `canceled`. A word the table does not know is `unknown`, shown with its own label so the owner can map it. `queued` maps to `todo`, and `ready` is computed from `depends_on`, which reproduces the ledger's rule that a unit becomes `ready` when what it waits on has landed. A dependency written with `(approved)` is met when its item's label is `approved` or it is `done`.

## Where the data comes from

### The choices

| Source | Credentials | Freshness | Cost | Offline machine | Fits 0001's non-goal |
|---|---|---|---|---|---|
| **`labd` reads on a machine that has the data** | None for Beads and files. For APIs, a token already on that machine, used by `labd` | Seconds, while a view is open | A `bd` process or a directory scan locally; one API request a minute while viewed | The view shows the last summary with its age | For Beads and files, yes: the console calls nothing. For APIs, an amendment |
| **The console calls the API** | A token in the console's database or environment, on the control plane | The same | The same | Works for APIs; impossible for Beads and files, which live on the machines | No |
| **Agents report with `lab_progress`** | None | Only as fresh as the last report, and only for items an agent touches | One small write per report | Works | Yes |

### Recommendation: a mix, with `labd` reading

- **Item truth comes from the tracker, read by `labd`** on the project's **tracker machine** (`tracker_machine_id`). For `beads` and `files` that is the only possible reader: an embedded Beads database and a checkout's files exist only on a machine. For APIs it keeps credentials where they already are.
- **Which session is on which item comes from the console** (`sessions.issue_ref`, branches, handles) **and from `lab_progress`**, which agents call. The tracker cannot know it: every agent on a machine is the same tracker user.
- **The console stores neither credential nor item.**

**Why not the console calling APIs.** Proposal 0001 promises a local install whose database "holds the token's hash only, never the token, and no other credential", and a console that "connects only to its own database, its `labd`s and, when the owner configures one, an OTLP collector". A Linear or YouTrack token in the console would be the first third-party credential on the control plane, readable by any agent on a local install, and would make the console's database worth stealing. The machines already hold these credentials for the agents (`gh`'s login, the MCP servers' tokens), so `labd` using them adds no new holder.

**Why not `lab_progress` alone.** It shows only what agents touch and say. The owner wants the board: the untouched backlog, what is ready, what a human changed in the tracker. And reports cost tokens and are only as reliable as the agent.

**The tracker machine** defaults to the project's coordinator machine, else `default_coordinator_machine`, else the machine where the home repository's checkout was last seen. The owner can change it. For an embedded Beads database or task files it must be a machine with the checkout; for a Dolt server or an API, any machine that reaches it.

### The non-goal, amended

Proposal 0001 says: "Calling tracker APIs from the console. Agents use their own tools (`bd`, `gh`, the Linear MCP server); the console names the tracker and the issue." This proposal replaces it with:

> The console holds no tracker credential and calls no tracker API, and nothing in CodeATC changes an item. Agents change items with their own tools. To show the work, `labd` reads the project's tracker, read-only, on the one machine the owner picks, only while the owner looks at it, with a credential that stays on that machine.

**For Beads and task files** nothing leaves the machine but the snapshot, so the old non-goal's intent holds fully.

**For GitHub, GitLab, Linear, YouTrack and Jira** the change is real, and the owner should accept it knowingly:

- **`labd` connects out** to `api.github.com`, `api.linear.app`, the GitLab API base, the YouTrack instance or the Jira site. Today CodeATC connects to nothing outside the fleet. A local install promised "nothing connects out"; with an API tracker, it does, while the Work view is open. The README and the Settings dialog say so.
- **A credential is read by `labd`.** It is a file the owner writes on the tracker machine; agents on that machine, running as the same user, can read it, as they can read `gh`'s login today. The risk is a read token in reach of an agent tricked by what it read. The mitigations: a read-only token is the documented default (a Linear key with the Read permission, a fine-grained GitHub token with read access to issues and projects, a YouTrack account with read permissions, a Jira token with read scopes, a GitLab token with `read_api`), and the file binds the token to one host, so a compromised console cannot send it elsewhere ([Security](#security)).
- **A compromised console** could open a Work view's reads on a machine, but only with the credentials and hosts that machine's files name, only reads that `labd` compiles in, and only into the console it already controls.

### How a read runs

The console already has the pattern: the `live` relay, opened while a browser shows the dashboard and closed 30 seconds after the last viewer leaves ([worker-protocol.md](../specs/worker-protocol.md#on-demand-relay-websocket)). The Work view adds a relay kind, `work`:

1. A browser opens a project's Work view. The console adds a `work` relay for the project to the tracker machine's desired state, with the project's tracker kind, reference and configuration (never a credential).
2. `labd` opens the relay socket and reads at once, then again every **5 seconds for Beads and task files** and every **60 seconds for GitHub, GitLab, Linear, YouTrack and Jira**. It hashes each normalized snapshot and sends a `work_snapshot` frame only when the hash differs from the last one sent, so an unchanged tracker costs no traffic.
3. The console keeps the latest snapshot in memory per project, joins sessions onto items ([Sessions on an item](#sessions-on-an-item)), and pushes it to the project's viewers on the watch stream they already hold.
4. A **Refresh** button and a session's `lab_progress` or `issue_ref` change send a `refresh` frame, which reads at once (at most one read every 2 seconds per relay).
5. The console closes the relay 30 seconds after the last viewer leaves. Nobody looking means no read.

Detail reads go over the same relay: `item {req_id, id}` answers `item_result` with the item and its `body`, read once, not cached beyond the open view.

**Reads per kind.** Beads: `bd --readonly --json list --all --brief --closed-after <today minus 14 days> --limit 2000`, with `bd --readonly --json ready` for the ready set; `bd show <id> --json` for a detail; `-C <checkout>` for the checkout's own database or `--database <ref>` on a server; environment `DO_NOT_TRACK=1`. Task files: a directory scan of the glob's matches by size and modification time, parsing only changed files (on Linux and macOS `labd` may watch the directory instead; the scan is the fallback). GitHub: one GraphQL query of open items and items closed in the last 14 days (a project's items, or a repository's issues), at most 500, sent through the shared HTTPS transport using a local token retrieved by `gh auth token --hostname github.com`, else the credential file. GitLab: bounded REST project issues and optional board label lists, as [work.md](../specs/work.md#gitlab) specifies. Linear, YouTrack and Jira: one paged query, at most 500 items, under the same 14-day rule for closed ones.

**Larger trackers.** At most 2,000 items reach the console; beyond that the snapshot keeps every open item first, says how many it dropped, and the view says so.

**Offline machine.** The view shows the project's last summary with "as of" and the machine's state, and no board. The owner can pick another tracker machine.

**Failures** come back as an `error` frame with a code: `bd_missing`, `bd_failed`, `database_not_found`, `checkout_missing`, `glob_matched_nothing`, `parse_failed` (with the file), `credential_missing`, `credential_refused` (mode or host), `unauthorized`, `scope_missing` (GitHub's `read:project`), `not_found`, `rate_limited` (with the retry time; `labd` backs off), `unreachable`. The view shows the message and keeps the last good snapshot.

## Sessions on an item

The console joins sessions onto items from data it already has, in this order, and marks where each link came from:

1. **`issue_ref`**: a managed launch's issue, or the item a session last named with `lab_progress`.
2. **The tracker's assignee equals a session's handle.** At a launch `labd` sets `BEADS_ACTOR` to the session's handle, so a Beads claim names the session; a task file's `owner` or a ledger table's heading may name a handle too.
3. **The branch.** A live session's branch, as discovery reports it, matches the tracker's branch for an item (`lab/bd-42`, `lab/issue-123`), or the coordinator brief's older form `<issue-id>-<slug>`.

Live sessions come first, then ended ones of the last 7 days, from `sessions` by project, which the project page already reads. An item can have several sessions (a worker and its reviewer); a session is on one item at a time.

The Work view also lists **live sessions on no item**, so untracked work shows.

## `lab_progress`

One tool, for every session with a lane, whatever the tracker:

| Tool | `lab` | Body |
|---|---|---|
| `lab_progress {item?, state?, note?}` | `lab progress [--item <id>] [--state <state>] [<note>]` | `item` in the tracker's ID shape; `state` one of `in_progress`, `in_review`, `blocked`, `done`; `note` one line of at most 200 bytes |

- It sets what the session says about its own work: `sessions.issue_ref` when `item` is given (the session moved to another item), and new columns `work_state`, `work_note` and `work_at`. It **never writes to the tracker**; the brief tells the agent to do that with the tracker's tools as well.
- The Work view shows the note and the state on the item's card, beside the tracker's state, as the session's word: "worker-a3: in review — PR #41 open".
- A note is redacted like a message body ([security.md](../specs/security.md)), and its event records sizes only.
- **Writes only on change.** A call that repeats the stored values writes nothing and answers `200` with `changed: false`. At most 60 calls an hour per lane (`429 limit_reached`), counted in memory.
- Only a session with a lane calls it, and only for itself; the owner at a shell is refused (`403`), as for `lab_ask`. An observed session that never calls it still joins items by its branch.

## The Work view

### On the project page

A **Work** tab beside Sessions. Its header shows the tracker (kind and reference), the tracker machine and its state, "as of" the last snapshot, **Refresh**, and a link to the tracker's own interface when it has one.

- **Ready queue**, at the top: the ready items by priority, then age, at most 10, with "Launch a worker" on each (the launch form, filled with the item as `issue_ref`). This is what `bd ready` shows for Beads and what a coordinator should pick next.
- **Board**: columns Backlog, To do, In progress, In review, Blocked, Done (the last 7 days), and Unknown when any item is. Canceled items are hidden unless a filter asks. A card shows the ID, the title, the priority, labels, the assignee, the sessions as chips (handle, provider, a state dot; a link to the session), the latest `lab_progress` note, a checklist bar for task files, and "waits on N" when blocked. On a phone the columns scroll sideways one at a time.
- **List**: the same items as rows, sortable by ID, priority, state, updated and session, the default on a phone.
- **Filters**: text (ID and title), state, label, assignee, priority, "has a session" or "no session", "ready only", and type. The choices persist in `localStorage` (`lab-ui-project-work`), as the Sessions panel's do.
- **Item detail**, a side sheet (a bottom sheet on a phone): the title, the tracker's state and the category, priority, type, labels, assignee, parent, children, what it waits on and what waits on it (each a link within the view), the checklist, the body as safe markdown, the sessions on it, live and recent, with their notes, and a link to the item in its tracker. For Beads and task files the link appears when the file browser (F2) ships.
- **Sessions on no item**, a closed section below.

### On the project list

Each project's row gains one line: "3 in progress · 5 ready · 1 blocked · 2 sessions on items", its age when older than an hour, and a mark when the last read failed. The counts come from the project's stored summary ([Database cost](#database-cost)); the session count from the sessions the list already loads. Opening the list triggers no read. A summary refreshes whenever a Work view of the project has a snapshot, and when the owner presses Refresh on the list, which runs one read per project with a tracker (a `work` relay that closes after its first snapshot).

## Settings

The project's Settings dialog, browser only as today ([security.md](../specs/security.md): no `lab` command or MCP tool changes a tracker):

| Kind | Fields |
|---|---|
| None | — |
| Beads | Database: "this checkout's `.beads`" or a database name on the server the checkout's `.beads` names; the tracker machine |
| Task files | The glob, or the table file; the layout (one file per item, or a table); for a table, the ID, state, depends-on and owner columns when they are not the defaults; the state table's additions; the tracker machine |
| GitHub | `owner/repo`; optionally the project (owner kind, login, number) and its status field (`Status` by default); the credential: "`gh`'s login on the machine" or a named credential; the tracker machine |
| Linear | The team key; optionally a project; the named credential; the tracker machine |
| YouTrack | The instance URL; the project's short name; the named credential; the tracker machine |

- **Validation** on save, in Go, per kind: reference shapes as in [Trackers](#trackers); a glob that is relative, has no `..`, ends in `.md`, and names no path the shared path check refuses; a URL that is `https`; a credential name of `[a-z0-9-]{1,32}`; a machine that exists and is not revoked. A bad field is `400 invalid` with the field's name. Saving with a kind other than `none` and no tracker machine picks the default above.
- **Test connection** runs one read on the tracker machine, through a `work` relay with `test: true`, and shows what `labd` found: the item count by category, three sample items, and the states it saw with the category each maps to, where the owner can change the mapping before saving. Or the error code and its fix ("Run `gh auth refresh -s read:project` on <machine>", "Create `<name>.toml` on <machine>", "No file matches `odd/tasks/*.md` in <checkout>"). A save does not need a passing test, but the dialog warns.
- **Mappings** (`state_map` in `tracker_config`) are stored per project, only the owner's overrides of the defaults.
- **Credentials** are named, never entered. The dialog explains where the file goes on the tracker machine and what it holds ([Security](#security)), and the test says whether `labd` found it.

## Brief fragments

Each kind gets a fragment file, `tracker_<kind>.tmpl`, defining the same templates as today (`tracker.goal`, `tracker.project`, `tracker.launch_arg`, `tracker.find`, `tracker.launch`, `tracker.progress`, `tracker.close`, `tracker.rule`), plus one new template, `tracker.report`, that every fragment defines: how a worker calls `lab_progress`. The core calls it in the worker's instructions. The rule for every kind: **the coordinator claims and closes; workers report.** It keeps one writer per item, as the ledger of the findings does, and works when workers run in worktrees whose files the coordinator never sees.

| Kind | Find and claim | Progress | Close |
|---|---|---|---|
| `none` | As today: the goal, the owner's messages, the repository's own plans; settle the task with the owner | `lab_progress` with a short item name | `lab_progress --state done` |
| `beads` | `bd ready`; `bd update <id> --claim` (the assignee is the coordinator's handle, because `labd` sets `BEADS_ACTOR`); launch the worker with the issue | The worker: `bd note <id>` for durable findings, `lab_progress` at each milestone | `bd close <id> --reason "<PR>"` after the merge or the owner's report |
| `files` | Read the records in `<glob>`; a record is ready when its status is a to-do word and what it depends on is done; set its `status: in progress` and `owner: <worker handle>` in front matter (or the ledger's State cell), commit on the default branch's checkout, and launch | The worker: `lab_progress`, and keeps its record's checklist on its branch | Set `status: done` with the merge commit. A record without a status gets one when it is first taken |
| `github` | `gh issue list` (or the project's Todo items with `gh project item-list --query "status:Todo"`), no open `blockedBy`; assign it and set the project's Status to In Progress, and comment "Taken by <handle>" since every agent is the same GitHub user | The pull request says `Fixes #123`; `lab_progress` | The merge closes it; otherwise `gh issue close` |
| `linear` | The team's unstarted issues with no open blocker, through the Linear MCP server or its API; move it to the team's first started state; comment with the handle | Branch `lab/<id in lowercase>`, which Linear links; `lab_progress` | A completed state after the merge |
| `youtrack` | `search_issues` with the project and an unresolved state; `update_issue` to In Progress, `add_issue_comment` with the handle | `lab_progress` | A resolved state after the merge |

The golden tests of [coordinators.md](../specs/coordinators.md#the-brief) gain a case per kind, and the `beads` and `none` cases change only by the `tracker.report` sentence.

**Launch environment.** `labd` sets `BEADS_ACTOR=<handle>` on every launch whose project's tracker is `beads`, beside `LAB_ISSUE`. Nothing else changes in [terminal.md](../specs/terminal.md#launch-command).

## Security

| Concern | Rule |
|---|---|
| Where tokens live | On the tracker machine only, in `~/.config/labd/trackers/<name>.toml` (under `labd`'s configuration directory; `atcd`'s after phase D): `kind`, `url` (the API host, fixed per kind for GitHub and Linear, the instance for YouTrack) and `token`. Mode 0600 in a 0700 directory, else `credential_refused`. `labd` reads it at each read and never sends, logs or reports the token |
| Who can read them | The owner's account on that machine, agents included, as `gh`'s login is today. A read-only token is the documented default |
| Where a token goes | Only to the file's `url`, over HTTPS, with redirects to another host refused. The console names a credential, never a host for it, so it cannot redirect a token |
| What `labd` runs | Fixed argument vectors, no shell: `bd --readonly` with read subcommands only (never `sql`, `serve` or a write), `gh auth token --hostname github.com` only to retrieve a local credential; GitHub requests use the shared HTTPS transport with compiled queries. The console's fields are validated against the patterns in [Trackers](#trackers) before they reach a command line |
| The refused paths | A task-file glob is relative to the home repository's checkout; `labd` expands it, resolves each match's real path, and reads it only when it is inside the checkout, ends in `.md`, is not under `.git`, and passes the shared path check of proposal 0002 (the `add_dirs` refusals and `.env*`, `*.key`, `*.pem`, `auth.json`, `.credentials.json`, `id_*`), opened with `O_NOFOLLOW` and the device and inode it checked. At most 1,000 files, 256 KiB each, 8 MiB a read. This is the same reader the file browser (F2) will use |
| Untrusted text | Titles and bodies are attacker-influenced (an issue on a public repository). Titles render as text. Bodies render through `markdown.js` from proposal 0002: text nodes only, `http`/`https` links opening in a new tab with `rel="noopener noreferrer"` and the host shown, no raw HTML, no images (a remote image is a beacon), other schemes as text |
| What reaches agents | Nothing from the Work view. "Launch a worker" passes the item's ID, never its body; the worker reads the item with its own tools |
| Events and logs | Counts, codes and sizes only: no title, body, label, assignee or path |
| Owner-only | Tracker settings and Test connection need the owner's browser session, as every phase A project setting does (decision A13). `lab_progress` changes only the console's view of its own session |

## Database cost

| What | Stored | Written when |
|---|---|---|
| Items, bodies, snapshots | Nothing: `labd` and the console's memory only | — |
| `project_work` (new; one row per project with a tracker) | `summary` (counts per category, `ready`, `unknown`, `dropped`), `error_code`, `machine_id`, `changed_at` | Only when the summary or the error differs from the stored row. The time of the last read stays in memory |
| `projects.tracker_config`, `projects.tracker_machine_id` (new) | The kind's settings and mappings, the reading machine | On a Settings save that changes them, as every project field |
| `sessions.work_state`, `work_note`, `work_at` (new), `issue_ref` | What `lab_progress` set | On a `lab_progress` call that changes a value; one event `session.work_changed` (sizes only) |

| Operation | Database cost |
|---|---|
| A Work view open | One read of the project's sessions, as the project page does; then nothing while snapshots arrive, unless the summary changes |
| A snapshot that changes nothing | Nothing: `labd` sends no frame |
| The project list | The `project_work` rows by key with the projects it already reads |
| `lab_progress` | One read of the lane by key; one update and one event when a value changes |
| Nobody looking | Nothing, and no tracker read |
| Heartbeats, reports, desired state | One more relay kind in desired state; nothing per heartbeat |

The migration is the next free number after proposal 0002's (`0017` today); with phase B, it also gets its SQLite twin.

## Phasing

| Release | Scope | Done when |
|---|---|---|
| **A4** | The stats panels, as decided; nothing of this proposal | — |
| **A5 Work** | The work item model and `labd`'s reader interface; the `work` relay; `beads` (with `BEADS_ACTOR`, `DO_NOT_TRACK`) and `files` (both layouts) readers, and `none`; `lab_progress`; the Work tab, the ready queue, the detail sheet, the list's summary; Settings with Test connection; the `files` brief fragment and `tracker.report`; migration and specs | On this machine: a project on `files` shows the units of a ledger in table form with their states and owners, another shows `odd/tasks`; a Beads project on an embedded database shows a worker's claim under its handle within 10 seconds; a session's `lab_progress` note appears on its card; with every view closed, `labd` runs no `bd` and the database sees no write for an hour |
| **F2 File browser** | Proposal 0002's follow-up, built on A5's read-only file reader and its path checks | Item links of Beads and task files open the file in the browser |
| **E1 GitHub** | Credential files; the GitHub reader (issues, and Projects v2 with the status field); its brief fragment and branch shape | A GitHub project with a Projects v2 board runs a supervised coordinator cycle, and the board matches GitHub's within a minute |
| **E2 Linear** | The Linear reader and fragment | The same, on a Linear team |
| **E3 YouTrack** | The YouTrack reader and fragment | The same, on a YouTrack project |

**Why this order.** Beads and task files need no credential and amend nothing, and task files are what every project on this machine uses; Beads is the one tracker with no view of its own. Proposal 0001 wants `none` and `beads` before publishing, and `files` belongs with them, because a new user is more likely to have markdown task lists than Beads. A5 builds the read-only file reader that F2 needs, so F2 follows it and reuses it. The API trackers stay in phase E, after publishing, as proposal 0001 planned, GitHub first because most users have it and `gh` is already logged in on their machines; Linear and YouTrack follow, each a reader and a fragment on the same path.

## Tests

- Mapping tables: each tracker's states, priorities and dependencies to the item, from recorded fixtures (`bd` JSON captured from a disposable database, GraphQL and REST answers captured by hand and redacted).
- Task files: front matter in YAML and TOML, every status-line form, checkboxes, `unknown`; a ledger table with bold IDs, `Waits on` with `(approved)`, a `Landed` section, a retired row; the state table and the owner's additions.
- `labd`'s reader against a real disposable directory: each refused path (`..`, an absolute glob, a symbolic link out of the checkout, `.git/`, `.env.md`, a file over the limit), the inode check, the file and byte limits.
- Beads against a real `bd` in a disposable directory: `--readonly` refuses a write, `DO_NOT_TRACK` is set, a claim under `BEADS_ACTOR` joins the session.
- The relay: no read without a viewer; a frame only on a changed hash; Refresh at most every 2 seconds; closing 30 seconds after the last viewer; an `error` frame keeps the last snapshot.
- Store: `project_work` writes only on a changed summary or error, counted with a counting store; `lab_progress` writes only on change.
- UI: the board, list, filters and detail on a phone width; `markdown.js` against hostile bodies (script, `javascript:` links, images, HTML).

## Open decisions

| ID | Question | Recommendation |
|---|---|---|
| W1 | Amend proposal 0001's non-goal so `labd` reads GitHub, GitLab, Linear, YouTrack and Jira with a credential on the tracker machine, and local mode connects out while an API tracker's view is open | Yes, as written in [The non-goal, amended](#the-non-goal-amended), from phase E. Beads and task files need no amendment. The alternative, the console holding tokens, breaks the local threat model |
| W2 | Make `files` a tracker kind, with both layouts, and ship it in A5 with Beads | Yes: every project on this machine tracks work in markdown, and Beads is used by none |
| W3 | Add `lab_progress` | Yes: it is the only source of "which session is on what" for tracker `none`, task files and observed sessions, and it costs a write only on change |
| W4 | One writer per item: the coordinator claims and closes, workers report | Yes, in every fragment. The alternative, workers editing their own task records, conflicts across worktrees |
| W5 | Where A5 sits | After A4 and before F2 and phase D, as [Phasing](#phasing) says |

## Sources

- Beads: `bd` 1.3.4 on this machine: `bd --help`, `bd list --help`, `bd ready --help`, `bd statuses --json`, `bd schema`, `bd where --json`, `bd context --json`, `bd serve --help`, `bd events --help`, `bd metrics`, and reads timed against a disposable database.
- GitHub: [GraphQL reference: projects](https://docs.github.com/en/graphql/reference/projects); [gh project item-list](https://cli.github.com/manual/gh_project_item-list); `gh issue list --help` (gh 2.106.0); [GraphQL rate limits](https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api); [REST best practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api); [MCP toolsets](https://docs.github.com/en/copilot/how-tos/provide-context/use-mcp-in-your-ide/configure-toolsets); [MCP server projects support](https://github.blog/changelog/2025-10-14-github-mcp-server-now-supports-github-projects-and-more/).
- YouTrack: [Remote MCP server](https://www.jetbrains.com/help/youtrack/server/model-context-protocol-server.html); [YouTrack introduces a remote MCP server](https://blog.jetbrains.com/youtrack/2025/10/youtrack-introduces-a-remote-mcp-server-and-new-apps/); [Get issues with all values](https://www.jetbrains.com/help/youtrack/devportal/api-howto-get-issues-with-all-values.html); [Custom fields in REST](https://www.jetbrains.com/help/youtrack/devportal/api-concept-custom-fields.html); [Permanent tokens](https://www.jetbrains.com/help/youtrack/server/manage-permanent-token.html).
- Linear: [MCP server](https://linear.app/docs/mcp); [GraphQL API](https://linear.app/developers/graphql); [Rate limiting](https://linear.app/developers/rate-limiting); [Webhooks](https://linear.app/developers/webhooks); [Issue status](https://linear.app/docs/configuring-workflows).

E4 implements the Jira contract in [work.md, Jira](../specs/work.md#jira), including credential files, conservative link blockers, and the Cloud gateway correction.
