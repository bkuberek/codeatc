# Work

The owner sees a project's work on its page: what is in progress, which session is on it, and what is ready next. `atcd` reads the project's tracker, read-only, on one machine, and only while someone looks; agents say which item they are on with `atc_progress`. This spec is release A5 of [proposal 0003](../proposals/0003-trackers-and-work.md), which the owner accepted with decisions W2 to W5; Phase E adds GitHub, Linear, YouTrack, Jira, and GitLab.

| Part | Section |
|---|---|
| The trackers a project can name, and their settings | [Trackers](#trackers) |
| The one shape every reader returns | [The work item](#the-work-item) |
| How `atcd` reads, and when | [Reading](#reading) |
| Beads, task files and their mappings | [Beads](#beads), [Task files](#task-files) |
| Which session is on which item | [Sessions on an item](#sessions-on-an-item) |
| What agents report | [`atc_progress`](#atc_progress) |
| A project's work in streams | [Streams](#streams) |
| The owner's routes and pages | [Owner routes](#owner-routes), [The Work view](#the-work-view), [Settings](#settings) |
| What it costs and what it refuses | [Database cost](#database-cost), [Security](#security) |

The rule of the whole feature: **the console holds no tracker credential, calls no tracker and stores no item, and nothing in CodeATC changes an item.** Agents change items with their own tools (`bd`, `gh`, a text editor). The console keeps one small summary per project, written when it changes.

## Trackers

| Kind | `tracker_ref` | `tracker_config` | Item IDs (`issue_ref`) | Branch for an item |
|---|---|---|---|---|
| `none` | NULL | `{}` | `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` | `lab/<issue>` |
| `beads` | A database name on the Dolt server that the checkout's `.beads` names, or `.beads` for the checkout's own database | `state_map` | Beads IDs, as before | `lab/<issue>` |
| `gitlab` | A project path such as `example/repo` or `example/group/repo` | `url`, `board`, `token_file`, `state_map` | `#123`, or `example/repo#123` | `lab/issue-123` |
| `linear` | Team key, such as `ENG`; optional for `scope: mine` or explicit `projects` | `scope`, `projects`, `assigned_to_me`, `project`, `url`, `token_file`, `state_map` | `ENG-123` | `lab/eng-123` |
| `github` | `owner/repo`, or a Projects v2 reference as below | `project`, `url`, `token_file`, `state_map` | `#123`, or `owner/repo#123` for another repository | `lab/issue-123` |
| `youtrack` | Project short name, such as `PRJ` | `url`, `token_file`, `state_map` | `^[A-Z][A-Z0-9]{0,9}-[1-9][0-9]{0,9}$` | `lab/prj-12` (lowercase ID) |
| `jira` | Project key `^[A-Z][A-Z0-9_]{1,31}$` | `url`, `token_file`, `deployment`, `state_map` | `^[A-Z][A-Z0-9_]+-[1-9][0-9]*$` | `lab/<key in lowercase>` |
| `files` | A glob relative to the home repository's checkout (`odd/tasks/*.md`), or one file in the table layout (`docs/development/ledger.md`) | `layout`, `columns`, `state_map` | The same pattern as `none` | `lab/<issue>` |

Shared migration 0031 widens the `CHECK` for the first four API kinds; migration 0033 adds GitLab. Each kind has a reader in `atcd`, a registered protocol validator, and a coordinator brief fragment.

**`tracker_config`** is JSON, at most 16 KiB, validated in Go per kind (`protocol.ValidateTrackerConfig`), and holds only what the owner set:

| Key | Kinds | Value |
|---|---|---|
| `state_map` | `beads`, `files`, `github`, `linear`, `youtrack`, `jira`, `gitlab` | `{"<state as the tracker names it, in lowercase>": "<category>"}`, at most 64 entries, each key 1 to 64 bytes; a category is one of the seven of [The work item](#the-work-item). The owner's additions and overrides of the default mapping |
| `layout` | `files` | `files` (one file per item, the default) or `table` (one file of tables) |
| `root` | `files` | The slug of the repository or folder the reference is relative to, from release A6 ([folders.md](./folders.md#the-files-tracker)); absent: the home repository |
| `columns` | `files`, `table` layout | `{"id", "state", "depends_on", "owner", "owner_heading"}`, each a column's header text (1 to 64 bytes), only when it differs from the default ([Task files](#task-files)); `owner_heading` is the heading of the [owner items'](#owner-items) table, `Waiting on the owner` by default |
| `scope`, `projects`, `assigned_to_me` | `linear` | Optional `scope: "mine"`; up to 100 distinct project UUIDs in `projects`, intersected with mine when combined; `assigned_to_me: true` narrows to viewer-assigned issues |
| `project` | `github`, `linear` | GitHub: optional Projects v2 reference `users/<login>/projects/<n>` or `orgs/<org>/projects/<n>`; without it, read repository issues. Linear: optional project UUID; without it, read the whole team |
| `board` | `gitlab` | Optional positive numeric project issue-board ID; label lists supply state names without filtering project membership |
| `url` | API trackers | Exact HTTPS API base, validated per kind; GitHub defaults to `https://api.github.com`, Linear to `https://api.linear.app` |
| `deployment` | `jira` | Deployment mode: `cloud` or `data_center` |
| `token_file` | API trackers | Optional clean absolute path of the host-bound credential file on the tracker machine; never its contents |

**The tracker machine** (`tracker_machine_id`) is the machine whose `atcd` reads. NULL is the default, resolved whenever a read starts and never written: the project's `coordinator_machine_id`, else the `default_coordinator_machine` setting, else the first machine by name with a checkout path stored for the home repository (for a `files` tracker, the root's path), else the only live machine. A machine that is revoked counts as none. For `beads` and `files` it must hold the checkout; the owner picks another one in Settings.

Validation of a project change (the owner API, `400 invalid` naming the field):

- `gitlab`: a slash-separated project path of 2 or more segments, at most 256 bytes, each starting with a letter, digit, or underscore and containing only letters, digits, underscores, dots, or hyphens; no `.` or `..` segments. IDs are `#<positive iid>` or a qualified project path and `#<iid>`, with at most 10 digits. A qualified detail must name the configured project. `url` defaults to `https://gitlab.com/api/v4`; self-managed URLs must be clean HTTPS API bases ending in `/api/v4`, with no user information, query, fragment, escaped path, or traversal.
- `github`: a project reference as above, or a repository matching `^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`; issue IDs match `^([A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100})?#[1-9][0-9]{0,9}$`.
- `beads`: a reference of `.beads` or `^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`. An empty one is `.beads`.
- `files`: a reference of 1 to 256 bytes that is relative, has no `..` element, no backslash and no control character, ends in `.md`, and, for the `table` layout, has no glob character (`*?[`).
- A `tracker_config` that does not validate for the kind, or names a key of another kind; a `root` that is not a slug, or names neither a repository nor a folder of the project.
- A `tracker_machine_id` that names no machine or a revoked one.
- Changing the kind clears `tracker_config` unless the request names one.

## YouTrack

The `youtrack` reader implements proposal 0003's API tracker path. Settings takes the
project short name, an instance URL, a token file path, the tracker machine, and state
overrides. The instance URL must match the credential file on that machine; the
console cannot redirect a token to a different destination. Selecting this tracker permits
outbound HTTPS while the Work view is open. No database stores its credentials.

`tracker_config.url` is an HTTPS instance URL. `tracker_config.token_file` names
its credential file on the tracker machine. The file uses the shared API tracker
credential format and HTTPS transport, is bound to the configured instance, and
has mode 0600. The reader reloads the credential for each API request. Redirects are
refused and credentials never appear in errors, logs, events, or console data.
A permanent token acts as its account: use an account with read-only project
permissions. The URL may include an instance context path, but no user
information, query, fragment, or traversal.

The reader uses GET `/api/issues` with explicit `fields`, `$top=100`, `$skip`, and
`query=project: {PRJ} (#Unresolved or resolved date: <14 days ago> .. *) sort by: updated desc`.
It advances by the actual page length until an empty page, rejecting repeated IDs,
and retains at most 500 issues. At the cap it probes one extra issue: `dropped` is a lower bound of one if another issue exists, and zero for exactly 500. The cached snapshot retains that truncation count; positive counts set `dropped_lower_bound = true`. Detail uses GET `/api/issues/<ID>` with description,
validates the ID and project before requesting, and checks the returned project.
Responses are bounded to 8 MiB per page; each read has the relay's 30-second deadline.
Normal polling and refreshes are limited to once per 60 seconds for this kind.
The reader uses the shared API snapshot adapter and needs no local checkout; an
optional registered checkout still supplies local Git head information.
A 429 returns `rate_limited`; later reads honor `Retry-After` (seconds or HTTP date,
with a 60-second default). Other failures use `credential_refused`, `api_failed`,
or `parse_failed`, keeping the last good snapshot through the existing relay.

The `State` custom field supplies `state_label`. A normalized `state_map` override
wins. Otherwise resolved bundle values map to `done`, except Won't fix, Duplicate,
Obsolete, Canceled, and Cancelled map to `canceled`. Unresolved Submitted and Open
map to `todo`, In Progress to `in_progress`, names containing review or verif to
`in_review`, and names containing block or wait to `blocked`; others are `unknown`.
Type and Assignee come from their custom fields, tags become labels, and named
priorities map Show-stopper/Critical/Major/Normal/Minor to 0/1/2/3/4.

Directed links use `sourceToTarget` for OUTWARD and `targetToSource` for INWARD.
A `depends on` link contributes each unresolved target as a blocker, even outside
the fetched project or page; a resolved target never blocks. A `subtask of` link
supplies the parent. Inverse and unrelated links never block. Missing resolution
information is conservatively unresolved. An open `depends on` target whose ID the reader cannot use (an underscore or a short name over ten characters) is listed in `unresolved`, never skipped, and the item is not ready. Ready means `todo` with no open blockers and nothing `unresolved`.
List results omit descriptions; detail bodies and all metadata obey work item limits.

The `tracker_youtrack.tmpl` brief tells the coordinator to find unresolved issues
with no open dependencies, claim with its own YouTrack tools (In Progress and a
comment naming the worker), launch with the issue ID and lowercase `lab/<id>`
branch, and resolve only after merge. Workers report milestones with `atc_progress`.
The read-only daemon credential is never a writer credential for agents.

## The work item

Every reader returns the same shape. The console never stores it: it lives in `atcd`'s last snapshot and in the console's memory while a view is open (`protocol.WorkItem`).

| Field | Meaning |
|---|---|
| `id` | The tracker's key: `tst-7vi`, `T9-coordinators`, `B4` |
| `title` | One line, at most 300 bytes |
| `state` | The category: `backlog`, `todo`, `in_progress`, `in_review`, `blocked`, `done`, `canceled`, or `unknown` for a state the mapping does not know |
| `state_label` | The tracker's own name of the state (`fix round`, `deferred`, `in_progress`) |
| `ready` | True when the item is `todo` and nothing it waits on is open: the ready queue |
| `priority` | 0 (highest) to 4, or absent |
| `estimate` | The tracker's own size of the item, a number from 0 to 10000 in the tracker's unit, or absent: a task file's `estimate:`, Linear's estimate, or the Jira field `estimate_field` names. The coordinator's tier rubric uses it only to keep large work off the light tier ([coordinators.md](./coordinators.md#tiers)). GitHub Projects, GitLab, YouTrack, Beads and the one-table layout give none yet (proposal 0011, a later slice) |
| `type`, `labels` | The tracker's type and labels, when it has them (at most 20 labels of 64 bytes) |
| `project_id`, `project_name` | A Linear project UUID and its name (at most 128 bytes on one line), optional; used to group related issues across teams |
| `assignee` | The tracker's assignee: a name or a session handle (at most 128 bytes) |
| `kind` | `owner` for an [owner item](#owner-items), a decision or a task only the owner can settle; absent for every other item |
| `parent`, `blocked_by` | Item IDs; `blocked_by` lists only the blockers of the snapshot that are not `done` or `canceled` (at most 50), owner items included |
| `waits_on_owner` | The IDs of the open owner items the item waits on, a subset of `blocked_by` (at most 10) |
| `outside` | `[{"who", "what"}]`: what the item waits on outside the tracker, from a `the <who>: <what>` entry that names no owner item ("the native reviewer: round 9", "the owner: restart the build machine"); at most 10, `who` at most 64 bytes and `what` at most 200 |
| `unresolved` | What a task file's item waits on that the reader cannot place: a name no item has, or text in no form it knows; at most 10 of 200 bytes. The view shows them as a note, never as a count |
| `progress` | `{done, total}` of a task file's checklist |
| `head` | The optional head object described in [Head commit and stale review](#head-commit-and-stale-review) |
| `path` | A task file's path relative to the tracker's root (release F2), which the card and the detail link to in the Files view ([files.md](./files.md#links)); absent for Beads |
| `created_at`, `updated_at`, `closed_at` | Epoch milliseconds, when the tracker says |
| `body` | Markdown, at most 64 KiB, only in one item's detail, never in a snapshot |
| `checklist` | `[{"text", "done"}]`, at most 200, only in one item's detail |

A snapshot holds at most 2,000 items, and its frame fits one relay message (1 MiB). A tracker with more keeps every item that is not `done` or `canceled` first, then the most recently closed, and says how many it dropped (`dropped`); `dropped_lower_bound` is true when only a minimum count is known (absent means false). API readers can have a smaller 500-item budget. The view says so. Beads issues closed more than 14 days ago are not read at all. Task files carry no close time: a done record stays in the snapshot, and the board shows the most recent ones ([The Work view](#the-work-view)).

GitHub and GitLab branches `lab/issue-<number>` (optionally followed by a slug) associate only when that number names exactly one item in the snapshot. A project with the same issue number in multiple repositories needs an explicit `issue_ref` or progress report; the console does not guess.

## Head commit and stale review

A card, list row, radar card, and item sheet show the head commit when known, shortened to 12 characters with the full value in its tooltip. A ledger's `Head` column wins: a hexadecimal commit ID of 7 to 64 characters, optionally `branch@commit`; separate `Branch` and `Base` columns name the branch (when Head does not name one) and base branch. Markdown code and emphasis around these values are ignored. A malformed Head is omitted. Without a recorded head, use the tip of the newest associated session's branch (latest work report, then creation time, then lane ID); the existing session-to-item join rules still decide association. With no associated session, a ledger Branch can supply its tip. An owner item has no head.

The item's `head` is an optional object: `commit`, `source` (`ledger` or `branch`), `branch`, `tip`, `base`, `base_tip`, `stale`, and `reason`. The branch's repository comes from its session's last launch, else the tracker's repository root, else the project's home repository. Only local refs in that repository's checkout on the tracker machine count; no fetch, remote call, checkout, or worktree mutation occurs. A missing branch, non-Git root, unavailable object, old daemon, or failed Git read leaves the unknown fields absent and never claims the head is fresh.

A head is **stale** only while the item's declared state is `ready`, `approved`, or `approved on condition`: its recorded commit is no longer the branch tip, or the current base tip is not an ancestor of that commit. The base is the ledger Base column when supplied, otherwise the repository's configured default branch. The local default branch is preferred, with its locally available `origin` tracking ref as fallback. When the recorded branch is absent locally and the recorded head is already an ancestor of the current base, the stale explanation says the head is already merged and the branch is absent locally, rather than implying it still needs to catch up. This reverse ancestry comparison shares the same cache and budget as other comparisons. The badge says **stale** with a tooltip naming the branch-tip or base change; the sheet shows that explanation next to the head. A branch-derived head follows its current tip and can still be stale against its base. Other states show the head without a stale badge. A stale badge is evidence about local refs, not a review decision or a tracker edit.

The console sends item/branch/repository hints in the work relay's `refresh` frame, initially after the first snapshot and again when the associated sessions change. Hints use the existing batched session read, add no database query per item, and contain at most 2,000 entries. A Git-aware reader augments both snapshots and item results. While the relay is open, each tracker read runs at most one bounded `git for-each-ref` per relevant checkout, then at most 128 distinct ancestry comparisons, cached within that read. Commands share the read's 30-second deadline; each command has a 2-second timeout and bounded output. Comparisons past the budget remain unknown. Git results are reread even when the tracker file's parse is cached, and are part of the snapshot hash. The normal 5-second interval, refresh throttling, and 30-second idle close apply. Resolving a relay target reads the repository list and each repository's checkout path once; subsequent head reads reuse those roots and add no database reads. Without a viewer or an explicit or [scheduled summary](#scheduled-summaries) once read there is no background Git scan, and no item or commit data is stored.

## Reading

### The `work` relay

A new project hub becomes shared only after its initial session and owner-request read succeeds. Canceling or failing that read leaves no hub for another subscriber to join. Concurrent successful subscribers reuse one initialized hub and one relay; a quick reload must start a new read rather than show a silent empty tracker.

The console asks for reads with a relay of kind `work` ([worker-protocol.md](./worker-protocol.md#on-demand-relay-websocket)), as the pane view does:

1. A browser opens a project's Work view (`GET /v1/projects/{project}/work/stream`). The console adds a `work` relay for the project to the tracker machine's desired state, unless one is open, and counts the viewer on it.
2. `atcd` opens the relay socket, reads at once, then every **5 seconds** for local trackers or **60 seconds** for GitHub, Linear, YouTrack, and Jira. It hashes each snapshot (SHA-256 of its items, `dropped`, `dropped_lower_bound` and states seen) and sends a `work_snapshot` frame only when the hash differs from the last one sent, so an unchanged tracker costs no traffic. An item that does not validate on the wire (an ID or path with a control character, a field past its limit) is left out of the snapshot and counted in `dropped`, and `atcd` logs the first one; a snapshot that still does not validate is sent as a `parse_failed` error frame naming the fault, and an item request whose item does not validate is answered with a `parse_failed` error for its `req_id`. One bad item never leaves the relay silent.
3. The console keeps the latest snapshot in memory per project, joins sessions onto the items ([Sessions on an item](#sessions-on-an-item)) and sends it to the project's viewers as a server-sent event.
4. **Refresh** in the view, and an `atc_progress` of a session of the project, send a `refresh` frame; `atcd` reads at once, at most once every 2 seconds per relay (a refresh inside the 2 seconds runs at its end).
5. The console closes the live relay 30 seconds after the last Work viewer leaves. Explicit refreshes and [scheduled summaries](#scheduled-summaries) use separate bounded once reads; scheduled reads require a connected authenticated browser.

The relay item names the read, never a credential:

```json
{"relay_id": "01JF8...", "kind": "work", "project_id": "01JE0...", "read_only": true, "expires_at": 1765690020000,
 "work": {"kind": "files", "ref": "odd/tasks/*.md", "config": {"layout": "files"},
          "checkout_path": "/home/user/development/example/demo", "once": false}}
```

`checkout_path` is the root's path on the tracker machine: the home repository's checkout, as desired state's `projects` gives it, or from release A6 that of the repository or folder `tracker_config.root` names ([folders.md](./folders.md#the-files-tracker)). API trackers may omit `checkout_path`: their tracker machine needs credentials and API access, not a checkout. Optional local Git head reads use only registered checkouts. For a nonempty path, `atcd` refuses (`checkout_missing`) a relay whose `checkout_path` is not the checkout path of one of that project's repositories, or a path of one of its folders, in its own registry, or not a directory. `once` asks for one read: `atcd` sends the first `work_snapshot` or `error` and then `exit` with reason `detached`. Test connection and the project list's Refresh use it.

Frames, besides the relay's common `ack`, `error` and `exit`:

| Direction | `type` | Fields |
|---|---|---|
| Console to `atcd` | `refresh` | optional `branches`: item ID, branch, and repository slug hints |
| Console to `atcd` | `item` | `req_id`, `id` |
| `atcd` to console | `work_snapshot` | `at_ms`, `items` (without `body` and `checklist`), `dropped`, optional `dropped_lower_bound`, `states` (`[{"label", "state", "count"}]`, every state label the read saw with its category, for Settings) |
| `atcd` to console | `item_result` | `req_id`, `item` (with `body` and `checklist`) |
| `atcd` to console | `error` | `req_id` (for an `item`), `code`, `message` |

An `error` without `req_id` is a failed read; the console keeps the last good snapshot and shows the error beside it. `atcd` sends an error frame, like a snapshot, only when it differs from the last one sent. The codes: `bd_missing`, `bd_failed`, `database_not_found`, `checkout_missing`, `glob_matched_nothing`, `file_refused` (a match the path check refuses, with the file's path relative to the checkout, quoted with escapes when it is no valid path), `parse_failed` (with the file), `too_many_files`, `not_found` (an item), `invalid`.

The console waits 10 seconds for the socket to open (`machine_unreachable`), then 45 seconds for its first snapshot or error without `req_id`. A silent open relay is closed, the view stops reading and shows `machine_unreachable` with a message naming the tracker machine and the missing answer; the normal retry applies. Refresh after a failure immediately requests a new relay instead of waiting for the retry interval. The initial-answer deadline applies only to the live Work hub; folder checks and one-shot reads retain their own request deadlines. An answer already accepted is not relabeled as an initial-answer timeout if the timer fired concurrently. After that first answer, unchanged trackers may remain silent indefinitely. An `atcd` that knows no `work` relay ignores the item until it expires: the view then says the tracker machine's `atcd` must be upgraded (`atcd` names `work` in its manifest's `features`, and the console asks only a machine whose current session names it).

Tests inject the first-answer timer and fire it after observing an open silent relay. Each refreshed relay gets its own timer; a served read never depends on a short real deadline. Tests observe timer cancellation after a snapshot or unscoped error instead of waiting for elapsed time. The production deadline remains 45 seconds.

### The reader interface

`internal/daemon/work` is a `daemon.DesiredHandler` that serves the `work` relays, with one `Reader` per kind:

```go
type Reader interface {
    // Snapshot reads every item, without bodies.
    Snapshot(ctx context.Context) (protocol.WorkSnapshot, error)
    // Item reads one item with its body and checklist.
    Item(ctx context.Context, id string) (protocol.WorkItem, error)
}
```

API tracker subpackages return `protocol.WorkSnapshot` through `APIReader`; `AdaptAPIReader` preserves reported truncation and unused state options while enforcing the relay’s common size limits.

A reader is built from the relay’s `work` part and its optional checkout. Local readers never read credentials or open network connections. API readers connect only to their configured, credential-bound service, as below. No reader changes tracker items.

### Limits

At most one read runs per relay at a time; a read that takes longer than 30 seconds is canceled (`bd_failed` or `parse_failed` for local trackers, `unreachable` for an API tracker). A running read or item read never stops `atcd` reading the relay socket: it answers pings and takes `refresh` and `item` frames during the read. A `refresh` keeps only the latest `branches`, and the next read or item read hands them to the reader before it starts; hints that arrive during a read apply from the next one. A machine holds at most 4 `work` relays besides the terminal's relays: one per viewed project, plus the reads of Test connection and the list's Refresh.

## API tracker credentials and transport

The API readers share `internal/daemon/work/remote`. Each kind registers a protocol validator `(kind, ref, raw config) error`, with no daemon dependency. GitHub accepts a project reference directly as `tracker_ref`; then every issue ID is repository-qualified. `tracker_config.token_file` is a clean absolute path on the tracker machine. The file is regular, not a symlink, at most 16 KiB, mode 0600, inside a non-symlink mode 0700 directory. It contains `kind`, `url`, and `token`, plus optional `username` for Basic authentication (the Jira Cloud account’s email); `email` is an alias, and conflicting values are refused. Flat TOML with quoted string values is supported. The shared package validates the kind, and readers require an exact match to their own kind. `url` binds the token to the exact HTTPS API base; each reader also validates its permitted API endpoint and kind. The file is reread for each request. No raw token, response error body, or credential formatting reaches a log, event, or error frame.

The shared client allows only GET and POST read requests to that bound HTTPS host. Relative API paths retain the credential’s base path, including Jira Cloud’s gateway prefix; targets outside that base path are refused. Response headers remain available on errors for reader backoff. Requests have a 20-second deadline inside the relay’s 30-second read deadline, responses are at most 8 MiB, and redirects are refused. It uses neither environment proxies nor cookies. The caller supplies compiled API paths or GraphQL queries and separate validated variables. `GraphQL(ctx, query, variables, out) error` decodes only `data` into `out` and rejects partial GraphQL errors. `GetJSON(ctx, path, query, out) error` URL-encodes REST query values. Both can be injected as callbacks in readers; a client constructed from the credential selects Bearer, Linear’s raw token, or Jira’s Basic authentication. Tests inject HTTP transports or local TLS servers, never real accounts. HTTP errors become stable codes. Non-2xx bodies are read within the same response cap and inspected only for structured GraphQL error codes, including Linear’s HTTP 400 `errors[].extensions.code = RATELIMITED`; raw bodies never reach errors. 429 and rate-limited 403 responses carry a retry time from Retry-After or the GitHub reset header, clamped between 5 seconds and 1 hour (60 seconds when neither header is supplied). Each reader enforces that backoff across reads and refreshes.

## GitHub

The daemon reads GitHub only while a work relay is open, every 60 seconds, with the common 30-second read deadline. Queries are compiled GraphQL queries, never caller-provided GraphQL. Each connection pages with 100 nodes and stops at 500 items; repeated or missing cursors fail rather than looping. Repository reads prioritize open issues, then issues closed in the last 14 days, newest updated first. Project reads page Projects v2 items, keeping issue content only (drafts, pull requests, and redacted content are omitted), with the same closed window and 500-item budget. Project membership paging can require scanning older closed items; it remains bounded to 500 project items. Repository snapshots report omitted eligible issues in `dropped` when the API supplies a total. For projects, `dropped` counts unscanned items (which can include drafts or older closed issues). Bodies are queried only for item detail. Cross-repository items have qualified IDs; home-repository items use `#<number>`.

Without a project, an open issue is `todo`, or `in_progress` with an assignee, unless the owner's `state_map.open` overrides it. With a project, its Status option maps case-insensitively: Todo → `todo`, In Progress → `in_progress`, In Review → `in_review`, Done → `done`; other options default to `todo`. Settings overrides use `state_map`. A closed issue always overrides that mapping: `NOT_PLANNED` or `DUPLICATE` → `canceled`, otherwise `done`. Status options, including unused options, appear in Test connection for mapping. The first assignee, labels, parent, and open `blockedBy` issues are read. Blockers outside the snapshot still prevent readiness. A `todo` item is ready only without open blockers; a truncated blocker connection also prevents readiness. Detail is restricted to the configured repository or membership in the configured project, and includes the issue body. An answer that names another issue than the one requested (another repository or number) is `not_found`.

Authentication first reads a locally configured GitHub token with `gh auth token --hostname github.com`, with prompting and debug logging disabled. This command only retrieves the credential; the daemon never invokes `gh api` or a network authentication probe. Token output stays in daemon memory, is capped at 16 KiB, and an oversized output cancels the process immediately. Credential lookup has a 20-second deadline and a bounded wait for inherited output pipes. If no local GitHub token is available, the daemon reads `tracker_config.token_file` (default `~/.config/atcd/trackers/github.toml`), a regular non-symlink file of at most 16 KiB, mode 0600 inside a non-symlink mode 0700 directory. Its fields are `kind = "github"`, `url = "https://api.github.com"`, and `token = "<read-only token>"`. The owner supplies a token limited to reading issues and projects. The daemon reloads either credential source for each API call; the console receives only a credential file path when configured. Both credential sources use the shared HTTPS client for compiled `/graphql` requests on the fixed API base: no redirects, environment proxies, or cookies, a 20-second request deadline, and an 8 MiB response limit that stops reading on overflow. No token appears in command arguments, process diagnostics, API error text, logs, events, or console responses.

Failures use `credential_missing`, `credential_refused`, `unauthorized`, `scope_missing` (project read permission), `rate_limited`, `not_found`, or `unreachable`. Rate limits pause further calls until Retry-After or reset time (5-second minimum, 1-hour maximum, default 60 seconds). Refresh and detail obey the same backoff. The last good snapshot remains visible. The Settings help says that GitHub connects out from the tracker machine while viewed and that credentials stay there.

## Linear

`tracker_config.scope: "mine"` selects projects whose lead or members include the API key's viewer, across teams. `tracker_ref` is optional in this scope. Readers and briefs canonicalize configured project UUIDs to lowercase; duplicate project UUIDs are refused case-insensitively. `projects` accepts up to 100 distinct project UUIDs as an explicit selection (across teams, ignoring `tracker_ref`); combined with `scope: mine` it intersects viewer membership, never widens it. `tracker_ref` is also ignored in mine scope. The `projects` list is incompatible with the legacy singular `project`; mine scope may narrow that singular project. `assigned_to_me: true` further narrows issues to the viewer. The reader resolves the viewer and pages filtered projects (25 per page, at most 100 projects), then queries only issues in that selection. Completed and canceled projects are excluded. Exceeding the project budget fails closed with code `project_limit_exceeded` and message "more than 100 Linear projects match; narrow with projects". Membership is resolved anew for every snapshot and detail read, so leaving a project removes its issues and refuses its details. Empty membership returns an empty snapshot without an issue query. Missing or repeated cursors and duplicate project IDs fail closed. The shared 500-issue cap applies across all selected projects, open first.

Only when scope or projects is configured, items carry optional `project_id` (UUID) and `project_name` (at most 128 bytes). The Work page groups Linear issues by project instead of assignee; radar sectors use the seven most common projects plus an other-projects sector. Legacy configurations retain their existing snapshot fields and grouping. Settings offers the scope, explicit UUID list, and assigned-to-viewer option; the coordinator brief describes the selected projects and assignment restriction, without reading the API or sending the key. It reuses project names from an already-open Work hub's latest snapshot, writing `Name (UUID)`; the cached hub must match the current tracker reference and configuration. It retains no new cache after that hub closes and starts no API, daemon, or database read for names. When no matching snapshot exists, it lists configured UUIDs and asks the coordinator to resolve names through its own Linear tools. A known snapshot with no project issues says so without requesting a name lookup.

The `linear` tracker reads `https://api.linear.app/graphql` on the tracker machine. For legacy team scope, `tracker_ref` is a team key matching `^[A-Z][A-Z0-9]{0,9}$`. Its config accepts `scope`, `projects`, `assigned_to_me`, `token_file`, an optional legacy project UUID (`project`), `state_map`, and an optional `url` equal to the fixed endpoint. The key file follows the shared API-tracker credential rules: an owner-created TOML file on that machine with `kind = "linear"`, `url = "https://api.linear.app/graphql"`, and `token`, mode 0600 in a 0700 directory. Create the personal API key with only Read permission, limited to the team where possible. The key is the Authorization header itself, without a Bearer prefix; OAuth is outside this reader's scope. No key reaches Settings, the console, errors, or logs, and redirects are refused.

The reader sends compiled GraphQL queries with variables, never mutations. It pages the team's issues, optionally filtered by project UUID, in pages of 25, keeping open issues and issues completed or canceled in the last 14 days, up to 500. Open issues are read first. When the cap omits items, `dropped` reports a lower bound of one with `dropped_lower_bound = true`, since Linear issue connections do not return a total. Repeated or missing pagination cursors fail the read rather than looping. A page that promises another but adds no issue also fails the read, and a pass reads at most `500 / 25 + 1` pages. List reads omit descriptions; a detail returns the description only after confirming the issue belongs to the configured team and optional project. Nested labels and incoming relations are explicitly bounded; a truncated relation page fails rather than advertising an uncertain ready item. Bodies and other fields obey the common work-item limits.

| Linear value | Work value |
|---|---|
| State type `triage`, `backlog` | `backlog` |
| State type `unstarted` | `todo` |
| State type `started` | `in_progress`, or `in_review` when the state name contains `review`, case ignored |
| State type `completed`, `canceled` | `done`, `canceled`, respectively |
| Any other state type | `unknown` |
| State name | `state_label`; a normalized-name `state_map` override takes precedence |
| Priority 0 (none) | Absent; priorities 1 through 4 retain their values |
| Estimate | `estimate`, when it is set and from 0 to 10000 |
| Parent | Parent's issue identifier |
| Incoming relation of type `blocks` | The source issue is a blocker unless completed or canceled; outgoing blocks and related or duplicate links do not block this item |

An issue is ready exactly when its mapped state is `todo` and no incoming blocker remains open. Relation state is included in the query, so a blocker outside the selected project or the 500-item cap still prevents readiness. Identifiers match `^[A-Z][A-Z0-9]{0,9}-[1-9][0-9]{0,9}$`; the default branch is `lab/<identifier in lowercase>`, and the existing case-insensitive branch join associates it with the item.

Reads run every 60 seconds while viewed, with the common refresh throttle. Linear documents a shared API-key quota of 2,500 requests and 3,000,000 complexity points per user per hour, and 10,000 complexity points per query ([rate limits](https://linear.app/developers/rate-limiting)). The reader treats both HTTP 429 and a GraphQL `RATELIMITED` error (including HTTP 400 or 200) as `rate_limited`; it honors Retry-After or the rate-limit reset headers, with a 60-second fallback, clamps the final delay to 5 seconds through 1 hour after combining those headers, and makes no further request until that deadline. GraphQL errors with partial data fail the whole read. Authentication failures are `unauthorized`, missing items are `not_found`, and transport failures are `unreachable`; upstream messages are never exposed.

The Linear brief names the team or describes the viewer project scope and explicit UUID selection, including any assignment restriction, and tells the coordinator to find unstarted issues without open blockers, claim one through its own Linear tools by moving it to a started state and commenting with the worker handle, then request a supervised launch on `lab/<identifier in lowercase>`. Workers report milestones with `atc_progress`; the coordinator moves the issue to a completed state only after merge. The daemon's read-only key is never used for claims or completion. The supervised-cycle test uses a local fake team and the owner-approval boundary; no real Linear account is used.


## Streams

A project may split its work into **streams** ([data-model.md, "Workstreams"](./data-model.md#workstreams)), slice W1 of [proposal 0012](../proposals/0012-workstreams.md): a stream is a named part of the work, selected by a Linear project, by a label, or by paths in the repository. In W1 streams are views: they group the Work page and its radar, and change no right and nothing about coordinators or launches. A project with no stream sees nothing new but one line: when its tracker reads Linear in scope `mine` or with explicit `projects`, and `streams_from_tracker` is `propose` (the default), the Work page proposes the Linear projects among its items as streams (below), and **Dismiss** silences each.

**Which items a stream has.** The console gives each item of a snapshot a stream in memory, while it builds the view: the first stream, by position, whose scope matches. A `tracker_project` stream matches an item whose `project_id` equals its scope, ignoring case, while the project's tracker is `linear`; Linear sets `project_id` in scope `mine` or with explicit `projects` ([Linear](#linear)), so a stream of a legacy team scope matches nothing. A `label` stream matches an item that carries the label, ignoring case. Linear projects are disjoint; labels can overlap, and the order settles it. A paths-only stream matches no tracker item: its items are the sessions launched into it (W2), and its paths say what it owns. Nothing about items is stored.

**Streams from the tracker.** A Linear project among a snapshot's items that no stream claims follows the project's `streams_from_tracker`:

- **`propose`** (the default). The view's `stream_proposals` lists those projects, each with its ID, name and item count, by name. The Work page shows them in one line above the filters ("2 Linear projects have no stream: Search (7), Onboarding (3)") with **Make a stream** beside each, which posts a stream with that scope and name, and **Dismiss** (its `aria-label` names the Linear project), which adds the project to `stream_skip` (`POST /v1/projects/{project}/stream-skip`) so it is not proposed again; the project's lane heading has Make a stream too. A project in `stream_skip` is not proposed. The owner decides which Linear projects become streams, and clears the list in Settings to see the dismissed ones again.
- **`create`**. When a snapshot arrives, the console makes a stream for each such project, in one transaction: scope `tracker_project` with the project's ID, its name, a slug made from the name, the next position, `lead` `none`, and no paths, notes or cap, with `stream.created` by `system`. A project past the limit of 12 streams is proposed instead; one in `stream_skip` is neither made nor proposed. Deleting a stream, or changing its scope off its Linear project, adds that project to `stream_skip` (`409 stream_skip_full` when the list holds 100 already: the owner clears it first).

Either way the tracker is never written.

**Notes.** A stream's notes file is its memory between sessions: what it is for, decisions, conventions, open threads. It lives in one of the project's roots, best a [folder](./folders.md#who-writes) with `access: write`. The console never reads or writes it; from W2 the briefs and opening prompts name it.

## GitLab

The daemon reads project issues with compiled REST GET requests under the exact API base, every 60 seconds while viewed. It needs no checkout. The default credential file is `~/.config/atcd/trackers/gitlab.toml`, using the shared file rules with `kind = "gitlab"`, the exact `url`, and a read-only `read_api` token. Bearer authentication supports personal, project, group, and OAuth access tokens. Credentials remain on the tracker machine; no login fallback or external service is used by tests.

`GET /projects/<encoded project>/issues` pages at 100 issues, opened first, then closed issues updated in the last 14 days, sorted by newest update. Closed issues whose `closed_at` is older than 14 days are omitted. At most 500 issue records are scanned per snapshot; repeated IDs or inconsistent pagination fail safely. `dropped` uses a supplied total for unscanned records; without totals it reports a lower bound when another page exists, and every `dropped` that rests on such a guess sets `dropped_lower_bound = true`. Bodies are omitted from snapshots and bounded to 64 KiB in detail (`GET /projects/<encoded project>/issues/<iid>`). A detail accepts only local IDs or the configured project qualifier. Titles, labels, assignees, and timestamps use the common wire limits. Parent and dependency links are not fetched; readiness means a mapped `todo` issue, without a claim about GitLab dependency links.

Without a board, opened issues map to `todo`, or `in_progress` with an assignee; closed issues always map to `done`. `state_map` overrides open-state labels. With `board`, `GET /projects/<encoded project>/boards/<board>/lists` supplies up to 200 label lists, ordered by position then ID. The first list whose label the issue carries supplies its state label; unmatched issues keep their ordinary open state. Assignee and milestone lists are ignored. The board supplies state names only: board filters do not narrow project issues. Defaults are Backlog → `backlog`, Todo/Ready/Open → `todo`, In Progress/Doing → `in_progress`, In Review/Review → `in_review`, Blocked/Waiting → `blocked`, Done/Closed → `done`, Canceled/Cancelled → `canceled`; unfamiliar labels default to `todo`. Owner mappings take precedence for open issues. Unused board labels appear in Test connection with count zero. Closed issues remain `done` regardless of labels or overrides.

The shared client refuses redirects, caps responses, and returns safe errors. Rate limits suspend snapshot, detail, and refresh calls until the shared retry time. Settings includes project path, API base, optional board ID, credential-file path, state mappings, tracker machine, and Test connection. Missing-credential and scope errors direct the owner to the GitLab credential file and `read_api` permission. The brief directs agents to their own GitLab tools for claims, comments with session handles, and issue changes; only the coordinator closes work after review. Launches and progress accept GitLab IDs and use `lab/issue-<iid>` branches.

API contracts: [issues](https://docs.gitlab.com/api/issues/), [project issue boards](https://docs.gitlab.com/api/boards/), and [REST authentication](https://docs.gitlab.com/api/rest/authentication/).

## Beads

`atcd` runs `bd` with a fixed argument vector and no shell, in the checkout (`-C <checkout_path>`, and the checkout as its working directory), with the environment of `atcd` without `BEADS_ACTOR`, plus `DO_NOT_TRACK=1` (bd's usage metrics off) and `BD_NON_INTERACTIVE=1`. It reads the database the checkout's `.beads` resolves to: its embedded database, or the database its configuration names on a Dolt server. bd 1.3.4 picks another database only in proxied-server mode (`--database`), so a named reference tells the brief and the owner which database the checkout uses; it does not reach the command line. Every command starts `bd --readonly --json`, which refuses any write:

| Read | Arguments after `bd --readonly --json -C <checkout>` |
|---|---|
| Open items | `list --flat --brief --limit 2000` |
| Closed in the last 14 days | `list --flat --brief --status closed --closed-after <date 14 days ago> --limit 500` |
| Ready | `ready --limit 500` |
| One item | `show <id>` |

The mapping, from bd 1.3.4's JSON:

| Field | From |
|---|---|
| `state` | `open`, `pinned` → `todo`; `in_progress`, `hooked` → `in_progress`; `blocked` → `blocked`; `deferred` → `backlog`; `closed` → `done`, or `canceled` when `close_reason` starts with "won't", "wont" or "duplicate" or names "superseded" (case ignored); any other status → `unknown`, unless `state_map` names it |
| `state_label` | `status` |
| `ready` | The ID is in `bd ready`'s answer |
| `priority`, `type`, `labels`, `assignee` | `priority`, `issue_type`, `labels`, `assignee` |
| `parent` | `parent` |
| `blocked_by` | The `depends_on_id` of each dependency of type `blocks` or `waits-for` whose item is in the snapshot and neither `done` nor `canceled`. A detail has no snapshot: it takes each dependency's own `status` and `close_reason` from `bd show` and applies the same mapping |
| times | `created_at`, `updated_at`, `closed_at` |
| `body` (detail) | `description`, then `design`, `acceptance_criteria` and `notes` under their own headings when present |

Failures: no `bd` on the `PATH` of `atcd` is `bd_missing`; a `bd` that answers "no beads database" or a missing `.beads` is `database_not_found`; any other non-zero exit is `bd_failed` with the first line of its error output, at most 200 bytes. A `show` of an unknown ID is `not_found`.

**Claims under the session's handle.** `atcd` sets `BEADS_ACTOR=<handle>` on every launch whose project's tracker is `beads` ([terminal.md](./terminal.md#environment)), so `bd update <id> --claim` names the session that claimed it.

## Task files

### One file per item

The glob's matches, sorted by path. The ID is the file's stem; the title the first `# ` heading, else the stem. The state comes from the first of these that the file has:

1. **Front matter**, YAML between `---` lines or TOML between `+++` lines, at the file's start: `status`, and optionally `id` (replaces the stem), `title`, `owner` (the assignee), `depends_on` (a list or a comma-separated string), `parent`, `priority` (0 to 4), `estimate` (a number from 0 to 10000), `labels`, `type`. Only those keys are read, as strings, numbers or lists of strings; nested tables and other keys are ignored.
2. **A status line** among the first 10 lines: `Status: <word>`, `**Status:** <word>` or `**Status: <word>.**`, case ignored. The state is the text after the colon up to a period, a comma, a parenthesis or a date (a month's name or a digit), trimmed (`Done November 17, 2026` is `done`).
3. **Checkboxes** (`- [ ]`, `- [x]`, `* [ ]`, with any indentation): none checked → `todo` when the item is ready and `backlog` while it waits on something ([Ready](#the-state-table)), some → `in_progress`, all → `done`, with the label `checklist`.
4. **Nothing**: `unknown`, with the label `no status`.

Checkboxes always give `progress`, and the detail's `checklist` lists them, each with its text. The body of the detail is the file without its front matter: a byte order mark before it, Windows line ends and spaces after a fence do not keep it in.

### One table

The file holds markdown tables. A table is an item table when its header row has a state column: `State` or `Status`, or `columns.state`. Each row below its delimiter row is an item:

- **ID**: the first bold text (`**B4**`) of the ID column (the first column, or `columns.id`), else its first word, without backticks: as it is when it has the shape of an item ID, else with every run of other characters as one hyphen, at most 64 bytes (`**AB9 (a)**` is `AB9-a`, `**Parser rewrite**` is `Parser-rewrite`). A dependency names its item the same way, so the two meet.
- **Title**: a column named `Title`, `Name` or `Summary` (other than the ID column) when the table has one. Else, from the ID column's cell, without markdown emphasis: the bold text when it is a phrase, a title followed by its description (three words or more, or a name with no digit followed by a sentence longer than a title: `**Resume a failed import** A retry after…`); otherwise the rest of the cell after the ID (`**B4** Parser rewrite.`); and for a cell that is only an ID, the first other column that is not the state, the dependencies or the owner. Running text becomes a title by its first sentence and, past 90 characters, is cut at the last clause boundary (`;`, `:`, a dash, a comma or a parenthesis) after its first third, else at a word, with an ellipsis.
- **State**: the state cell without backticks and emphasis.
- **`depends_on`**: the `Waits on` or `Depends on` column (or `columns.depends_on`), read against the names and IDs of every unit of the file: each name found in the cell, the longest first and as whole words, is a dependency, since names hold commas and notes in parentheses; `(approved)` after a name relaxes it (met when that item's label is `approved` or its state is `done`). What is left, split on `;` and `,` outside parentheses and without notes in parentheses, `—`, `-` and `none`, is `unresolved`: a person such as "the owner: Apple signing", or a name no row has.
- **Assignee**: the `columns.owner` column when set, else the nearest `##` heading above the table.
- A row under a heading named `Landed` or `Done` (case ignored) is `done` whatever its cell says.

A row whose ID is empty is skipped.

#### Owner items

A ledger names what waits on the owner in a table of its own, under a heading `Waiting on the owner` (any level, case ignored; `columns.owner_heading` renames it), with the columns `Owner item | Decides or does | What waits on it`. That table needs no state column. Each of its rows is an item of `kind` `owner`:

- **ID**: the first bold text of the first column, made an item ID as a unit's name is (`**Paid runs cap**` is `Paid-runs-cap`).
- **Title**: the `Decides or does` column (the second column when no header has that name), as a unit's running text becomes a title.
- **State**: `blocked`, with the label `waiting on the owner`, while the row is open. A row is closed, `done` with the label `landed`, when it stands under a `Landed` or `Done` heading, when its ID is struck through (`~~**Paid runs cap**~~`), or when a cell other than the ID starts with `Landed`, `Done` or `Answered` (emphasis ignored). Removing the row closes it too: the item is gone, and what waited on it is unresolved.
- **Assignee**: none; the detail is the row as a two-column table, as for any row.

An item's Waits on cell is read first as entries separated by `;` outside parentheses (the ledger's own rule). An entry of the form `the <who>: <what>`, where `<who>` is one to five words, is not read for unit names:

1. **An owner link**: `<who>` is `owner` and `<what>`, without a trailing note in parentheses and without emphasis, names an owner item of the file, matched whole and ignoring case, directly or made an item ID. It becomes a dependency on the owner item: in `blocked_by` and `waits_on_owner` while the owner item is open, and met once it is closed.
2. **An outside reason** otherwise: `{"who", "what"}` in `outside` ("the owner: restart the build machine", "the native reviewer: round 9"), not `unresolved`.

Every other entry is read for unit names as before; a `the <who>: <what>` part left after a comma is read as above, and what is left besides is `unresolved`. An owner item's name is matched only through `the owner: `, never as a unit's name, and the text of an owner link or an outside reason is not read for unit names, so `the owner: K8 press setup` names the owner item, not the unit `K8`. Without an owner items' table, every `the owner: …` is an outside reason. The detail of a row is the row itself as a two-column table of header and cell (`| Column | Value |`, with `\|` for a pipe in a cell), which the sheet shows as a definition list: each header a term and its cell's markdown rendered beside it.

### The state table

A declared state is matched in lowercase, trimmed, with `_` and `-` as spaces:

| Category | Words |
|---|---|
| `todo` | todo, to do, open, ready, next, up next |
| `backlog` | backlog, queued, proposed, planned, not started, new, pending, paused, deferred, icebox, later |
| `in_progress` | in progress, building, doing, started, fix round, wip, active |
| `in_review` | in review, review, approved, approved on condition |
| `blocked` | blocked, waiting, hold, on hold |
| `done` | done, landed, merged, closed, complete, completed, shipped, finished |
| `canceled` | canceled, cancelled, retired, dropped, won't do, wont do, obsolete |

`state_map` adds words and overrides these. A word nobody maps is `unknown`, shown with its label, so the owner can map it in Settings. The words follow what the board's columns mean ([The Work page](#the-work-page)): backlog is what is pending, in the queue; to do is what was opened or is next in line, for workers to claim. Before release G1, `queued`, `proposed`, `planned`, `not started` and `new` were `todo`; a project that wants one back there maps it in `state_map` (`"queued": "todo"`).

**Ready.** The task files are the coordinator's record (decision W4), so an explicit state wins: an item that declares its own state (front matter, a status line, a State cell) is `ready` only when that state is the word `ready`; a `queued` unit whose dependencies have landed stays `queued` until the coordinator says otherwise. An item that declares none (a checklist's to-do, or a ledger row whose State cell is empty) is `ready` when every dependency names an item of the snapshot that is `done` (or, with `(approved)`, approved or done) and it has nothing `unresolved` and nothing `outside`, owner items counting as dependencies; its state is then `todo`, and `backlog` while it is not ready, so an item is never to do while it waits on something (before release G1 such a ledger row was `unknown`). A ledger row with an empty State cell under a `Landed` heading stays `done`. An owner item is never ready. A task file with no status and no checklist is `unknown`, and never ready. Against the ledger of a real project this gives the 17 units it marks ready, and leaves 35 of its dependency entries unresolved, all of them people ("the owner: …") or shorthand for several units.

### The file reader

Task files are read by `internal/daemon/work/files`, the read-only file reader that the file browser (F2) will use too:

- The glob is expanded with `filepath.Glob` against the checkout (`**` is not supported, and `*` does not cross a `/`, so `odd/tasks/*.md` reads only the directory's top-level files and never a subfolder such as `odd/tasks/archive/`). Each match is resolved to its real path, and is read only when the real path is inside the checkout's real path, ends in `.md`, has no `.git` element in any case, and passes the attachment path check (`attachpath.Rules.Check`: the credential directories, `.env*`, `*.key`, `*.pem`, `auth.json`, `.credentials.json`, `id_*`), and when its path relative to the checkout is one the wire carries (`protocol.ValidBrowsePath`: valid UTF-8 and no control character), since that path is the item's `path` and its stem the item's ID. A refused match is skipped. When nothing else was read it is the read's `file_refused` error; otherwise each refused match is counted in `dropped` and `atcd` logs the first one, quoted. A match refused for its path is told apart in the reason: under `.git`, longer than 1,024 bytes, or a name with a control character or invalid UTF-8.
- The file is opened one directory at a time from the root with `O_NOFOLLOW`, so a directory swapped for a link after the check is never followed, and read only when `fstat` gives the device and inode that `lstat` of the real path gave and it is a regular file of at most 256 KiB, or 4 MiB for the one file of the table layout, which holds every item (the ledger of a real project was 1.2 MB).
- At most 1,000 matches and 8 MiB a read; more is `too_many_files`. The 8 MiB are the sizes `lstat` gave of every match the checks let through, summed before any file is read, so the limit holds on every read, whether a file is parsed again or comes from the cache below.
- Between reads, a file whose size and modification time did not change is not parsed again: its last items are kept in memory.

## Sessions on an item

The console joins sessions onto items, from data it has, in this order, and marks where each link came from (`via`):

1. **`issue`**: the session's `issue_ref` equals the item's ID (a managed launch's issue, or what the session last named with `atc_progress`).
2. **`assignee`**: the item's `assignee` equals the session's handle (a Beads claim under `BEADS_ACTOR`, a task file's `owner`, a ledger table's heading). When several items name the handle, the session is on the one with the longest ID (a tie goes to the smaller ID), as the branch rule picks.
3. **`branch`**: the session's branch is `lab/<id>`, `<id>`, or starts with `<id>-` (the brief's older form), case ignored, for an ID of at least 3 characters.

The sessions considered are the project's live sessions and those that ended in the last 7 days (`store.ListWorkSessions`, one indexed read when a view opens and then, while it is open, after a change the console commits, at most once every 5 seconds per project, a change inside the 5 seconds being read at their end rather than waiting for a later change, once for all the project's viewers, and a change committed while a read runs being read again after it; the project's row is read again then too, and a changed tracker or tracker machine restarts the relay). A session is on at most one item: the first rule that matches, then the item with the longest ID. An item can have several sessions. The view lists the **live sessions on no item** too.

Each session on an item carries `lane_id`, `handle`, `provider`, `role`, `state`, `machine_name`, `via`, and its `atc_progress` report (`work_state`, `work_note`, `work_at`, and `work_done` and `work_total` while it has steps) when it made one.

### Owner requests on an item

An [owner request](./owner-requests.md#a-request) may name the item it is about (`atc ask --item <id>`). The console attaches to each item the open requests (`at_coordinator` or `at_owner`) of the project whose `item` names the item itself, or one of the owner items in its `waits_on_owner`: so a request about an owner item shows on that owner item and on every row it blocks. A request's `item` names an item when the two are equal ignoring case, or equal once each is made an item ID as a unit's name is (`Paid runs cap` and `Paid-runs-cap` meet).

Each attached request is `{"id", "kind", "question", "options", "expires_at", "state"}`, in `requests` on the item, oldest first; the card opens the whole request (`GET /v1/requests/{id}`) only when the owner presses Answer. The requests are read with the sessions: one read of the project's open requests that name an item (`store.ListItemRequests`), when a view opens and then with the sessions after a change the console commits, never per item. A change that commits within 5 seconds of the last read of the sessions and requests is read once those 5 seconds have passed, not dropped, and one that commits during a read is read again after it. An ask, an answer, an expiry and a cancel each commit a change, so the view follows them.

## `atc_progress`

| Tool | `atc` | Body |
|---|---|---|
| `atc_progress {item?, state?, note?, done?, total?}` | `atc progress [--item <id>] [--state <state>] [--done <n> --total <n>] [<note>]` | `item` in the tracker's ID shape; `state` one of `in_progress`, `in_review`, `blocked`, `done`; `note` one line of at most 200 bytes of UTF-8 with no control character; `done` and `total` whole numbers, given together, with `0 <= done <= total` and `1 <= total <= 10000` |

It reaches `atcd` on its local socket (`POST /v1/progress`), which forwards it as the session with its machine credential (`POST /v1/machines/{id}/progress` with `{"epoch", "from", "item", "state", "note", "done", "total"}`, the last two only when given), as a send ([worker-protocol.md](./worker-protocol.md#coordination)).

- It sets what the session says about its own work: `sessions.issue_ref` when `item` is given, and `work_state`, `work_note`, `work_done`, `work_total` and `work_at`. A call without `item` keeps the session's `issue_ref`; one without `state` keeps the state; one without `note` clears the note; one without `done` and `total` keeps the steps, unless it names another item than the stored one, which clears them (the steps were the last item's). It **never writes to the tracker**.
- **Steps** are how far the session is through its item: `done` of `total`, which the session counts itself (the steps of its plan, the boxes of its task file's checklist). They are optional, for a session that knows its step count; the [radar](./console-api.md#web-ui) places a session by them. `done` without `total`, or the reverse, `total` under 1 or over 10000, and `done` under 0 or over `total` are `400 invalid`. The steps never change the state: a session says `done` with `state` too.
- At least one of the four (item, state, note, steps) is required (`400 invalid`). The item is validated against the project's tracker as a launch's issue is; a session with no project takes the `none` pattern.
- The note is redacted as a message body is ([security.md](./security.md#secrets-in-data)), and one line: a control character (a line break, a tab, a null) or text that is not UTF-8 is `400 invalid`. So is U+2028 or U+2029, which a browser draws as a line break.
- **Writes only on change.** The call reads the session's row inside its write transaction, which takes the events lock first (on SQLite the single writer serializes), so two overlapping calls of one lane run one after the other and the second starts from the first's result: neither change is lost. A call that repeats the stored `issue_ref`, `work_state`, `work_note` and steps writes nothing and answers `200 {"changed": false, ...}`. A change is one `UPDATE` of the session and one event `session.work_changed` (`item`, `state`, `note_bytes`, and `done` and `total` while there are steps; never the note), and pokes the project's open `work` relay with a `refresh`.
- At most 60 calls an hour per lane (`429 limit_reached`), counted in memory, changed or not.
- Only a session with a lane calls it, for itself: the owner at a shell is `403 forbidden` with the message `atc_progress reports a session's own work; the owner changes items in the tracker`, and an ended lane is `409 lane_ended`.
- The answer: `200 {"lane_id", "item", "state", "note", "done", "total", "changed"}`, without `done` and `total` while the session has no steps. `atc progress` prints it as `bd-42: in review (3 of 7) — PR #41 open`.

## Owner routes

The work module (`internal/console/work`) adds these owner routes. `{project}` is an ID or a slug.

| Route | Does |
|---|---|
| `GET /v1/projects/{project}/work/stream` | A server-sent event stream: `snapshot` events (`{"at_ms", "items", "dropped", "dropped_lower_bound", "states", "sessions_free", "error", "machine": {"id", "name", "status"}, "tracker": {"kind", "ref", "machine_default"}, "streams", "stream_proposals", "streams_from_tracker"}`), each item with its `sessions`, its `requests` ([Owner requests on an item](#owner-requests-on-an-item)) and its `stream` (a slug, absent for none). `streams` are the project's streams in order (`{"slug", "name", "scope_kind", "scope_ref", "unmatched"}`), `stream_proposals` the Linear projects no stream claims (`{"id", "name", "count"}`) ([Streams](#streams)). It opens or joins the project's `work` relay; `error` is `{"code", "message", "at_ms"}` of the last failed read, else null. A project whose tracker is `none` gets one snapshot with no items and the sessions only, and holds no relay. With no tracker machine, or one whose `atcd` lacks `work`, the stream sends one snapshot with the error `no_tracker_machine` or `labd_too_old` and the sessions. A `: keepalive` every 15 seconds |
| `POST /v1/projects/{project}/work/refresh` | Sends `refresh` to the project's open relay, or starts a new read after a failed relay: `200 {"refreshed": true}` when the refresh is sent or a new relay is requested, otherwise `false` |
| `GET /v1/projects/{project}/work/items/{item}` | One item with `body`, `checklist`, `sessions` and `requests`, read through the open relay (`409 not_open` when none is), within 10 seconds (`409 machine_unreachable` otherwise) |
| `POST /v1/projects/{project}/work/test` | Test connection: `{"tracker_kind", "tracker_ref", "tracker_config", "tracker_machine_id"}`, the settings as the page has them, unsaved, validated as a change; one `once` read on that machine: `200 {"ok": true, "counts": {"<state>": n}, "total", "dropped", "dropped_lower_bound", "samples": [3 items], "states"}` or `200 {"ok": false, "error": {"code", "message"}}` |
| `GET /v1/work/summaries` | `{"summaries": [{"project_id", "summary", "error_code", "machine_id", "changed_at"}]}`: the stored `project_work` rows |
| `POST /v1/work/summaries/refresh` | One `once` read per project with a tracker other than `none` whose tracker machine can read, at most 4 at a time; `202 {"projects": n}`. The summaries change as the reads land |
| `GET`, `POST /v1/projects/{project}/streams` | The project's streams in order, `{"streams": [...]}`; or adds one: `name` and one of `scope` (`{"kind", "ref"}`) or `paths` are required; `slug`, `paths`, `notes` (`{"root", "path"}`), `max_workers`, `lead` (`none`, or `standing` from slice W3 while the project's `standing_leads_allowed` is on) and `position` are optional, `201 {"stream": ...}`. A stream's JSON is its row with `scope` and `notes` as objects, and from slice W2 `address`, `broadcast`, `live_coordinator` and `sessions` ([console-api.md](./console-api.md#projects-approvals-and-switches)). In the coordinators module, the browser's only, as roles' routes are |
| `GET`, `PATCH`, `DELETE /v1/projects/{project}/streams/{stream}` | `{stream}` is an ID or a slug. As a role's: no change writes nothing; `slug`, `coordinator_lane_id` and `coordinator_adopted` are refused; `null` clears `max_workers` and `notes`; `max_workers` is a whole number from 0 to the `project_worker_cap_max` setting, a value equal to the stored one excepted ([data-model.md](./data-model.md#workstreams)), else `400 invalid` naming the setting; `position` moves the stream; deleting one with a live session is `409 stream_in_use`; deleting a `tracker_project` stream, or changing its scope off its Linear project, when `stream_skip` holds 100 is `409 stream_skip_full` |
| `POST /v1/projects/{project}/streams/{stream}/start`, `PUT` and `DELETE /v1/projects/{project}/streams/{stream}/session`, `GET /v1/projects/{project}/streams/{stream}/brief?lane=` | Slice W3b: start, adopt and release a standing stream's coordinator, and render its brief, as the project coordinator's routes do ([coordinators.md, "Streams"](./coordinators.md#streams)). Start answers `201` with the lane; adopt and release `200 {"stream": ...}`, adopt with `message_ids` |
| `POST /v1/projects/{project}/stream-skip` | **Dismiss**: `{"id"}`, a Linear project UUID, joins the project's `stream_skip`, with `project.updated`; `200 {"stream_skip": [...]}`. One already in the list writes nothing; one a stream claims, or not a UUID, is `400 invalid`; a list of 100 is `409 stream_skip_full`. The browser's only, as the stream routes are |

**The summary** (`project_work`) is counts per category, `ready`, `unknown`, `dropped` and optional `dropped_lower_bound` (also qualifying `total`), from each snapshot of a project: a viewer's, a test's or a refresh's. A project with streams also gets `streams`: for each stream with an item, by slug, its own `counts` per category and `ready`, an item counting in the first stream whose scope claims it ([Streams](#streams)); a project without streams has none. The project page's Overview draws a bar per stream from it ([console-api.md, "The project page"](./console-api.md#web-ui)). A viewer's snapshot counts the streams the Work view already read; a read of its own (Test connection, Refresh work) reads the project and its streams once after the snapshot. A retained viewer snapshot is summarized again after automatic stream creation and every successful stream-set read, so scope, order and removal changes update counts without another tracker snapshot. Identical summaries still cause no database write. A failed stream read leaves the stored summary unchanged. The console writes it only when the summary or the error code differs from the stored row ([Database cost](#database-cost)).

### Scheduled summaries

While at least one authenticated browser event stream is connected, the console refreshes work summaries on the first connection and every ten minutes, when `work_summaries_auto_refresh` is true (default). Multiple browsers share one schedule and at most one refresh batch. Each batch uses the existing bounded, four-at-a-time once reads, skips archived projects and unreadable trackers, and preserves the last successful summary on error. At each slot admission the console checks the setting and browser count again, dropping queued reads when either turns off; an already running once read may finish. Scheduled reads share per-project exclusion with the live Work reader: a live reader prevents a scheduled read and takes precedence by ending an existing scheduled read before starting. Reconnecting does not bypass the ten-minute interval. Explicit Refresh work remains available when the setting is off.

## The Work view

### The Work page

A project's work is a page of its own, `#/projects/{id}/work`, because a ledger can hold a thousand items: the page uses the window's full width (the page's `wide` route), with the crumbs Projects / the project / Work and the title "Work · <project>". The project page's tab bar has a **Work ↗** link that opens the page ([console-api.md, "The project page"](./console-api.md#web-ui)), and each card of the Projects list links to it from its Work line. The page opens the stream while it is open and the browser's page is visible, and closes it when either changes; a page opened in a hidden tab opens it when the tab is first shown. The page reads the project again on its `project.` events and every 30 s, and a change to its archive limits or its autonomy (which the ready queue and its launch buttons follow) is drawn without a reload. It is `web/app/work.js` (`LabWork.panel(project, query)`, with `show()`, `hide()` and `stop()`) in `LabProjects.workView`.

The page shows the items in one of three views, **List**, **Columns** and **Radar**, a choice the browser keeps with the filters (`lab-ui-project-work`, `mode` `list`, `board` or `radar`); Columns is the default on a desk and List on a phone. The view toggle sits in the page header beside Refresh, sharing a compact title line on a phone and wrapping when needed ([console-api.md](./console-api.md#the-radar)). The header, the filters, the item's sheet and the sessions on no item are the same in every view. The ready queue and the Waiting on you strip show in List and Columns; in Radar view every open owner item, whatever the filters show, is a row of the radar's Needs attention instead, marked **Waiting on you**, with its Answer.

- **Header.** The tracker (kind and reference), the tracker machine and its state ("alpha", "alpha (default)", "offline"), "as of" the last snapshot, **Refresh**, and the last error when there is one ("Run `bd` on alpha: no Beads database in /path" for `database_not_found`), above the last good snapshot.
- **Ready.** A project with a coordinator (supervised or autonomous) has no ready queue and no launch buttons: its coordinator launches the workers, and its ready items carry their **ready** badge on the cards, in the list and on the radar's card, with the **Ready only** filter. A manual project has, in List and Columns, a compact strip, **Ready (N)**, closed by default and remembered open or closed across refreshes: the ready items by priority, then age, at most 10, each with **Launch a worker** (the launch form, with the project and the item as its issue).
- **Progress.** An item's progress is its own checklist when it has one; otherwise it is the steps its live sessions reported with `atc_progress --done/--total`, the newest report among them. The board's cards, the radar's card and blip, and the list show it the same way, so a tracker whose items carry no checklist (a ledger table) still shows how far each item has come.
- **What the columns mean.** **Backlog**: pending, in the queue. **To do**: opened, or next in line, for workers to claim. **In progress**: a session works on it. **Blocked**: it waits on something it cannot do itself. **In review**: its work is with a reviewer. **Done**: finished. Each column's heading carries its meaning as its tooltip, and the readers' state tables follow it.
- **Waiting on you.** In List and Columns, above the filters, a strip **Waiting on you (N)** lists the open owner items, most rows unblocked first ("unblocks 16"), then by ID: each with its title, how many items wait on it (the items whose `waits_on_owner` names it), and **Answer** when an open request is attached to it, otherwise "Not asked yet". It is open when N is at least 1 unless the owner closed it (remembered across refreshes and reloads, with the filters in `localStorage`; only a press on its heading changes what is remembered, never a redraw), collapsed with "Nothing waits on you" when every owner item is settled, and absent for a tracker with no owner item. Pressing an owner item opens its sheet.
- **Why an item is blocked.** A card of an item that is `blocked`, or that waits on something (open blockers, an owner item, an outside reason), says why, above its other lines: with owner items, the badge **Waiting on you** and the first owner item's title (and "+N" for more); else with open blockers, "Waits on X, Y" with each a link to its sheet (at most 3, then "+N"); else the first outside reason, "Waits on the <who>: <what>"; else the first `unresolved` text, or for a `blocked` item with none of these, the latest `atc_progress` note. An owner item's own card carries the **Owner** mark and how many items it unblocks.
- **Answer.** A card, a list row and the strip with an attached request show **Answer**: it opens the request in a dialog over the page (the item's Conversation instead links to the decision on Approvals), as the inline request card draws it (`requests.js`: its kind, question, detail, files, who asked, one button per option and the comment box; Approvals draws its queue and decision in `approvals.js`). Pressing an option answers through `POST /v1/requests/{id}/answer`; the card says "Answered: <option>", and the page stops attaching the request at once, before the next snapshot drops it. A card is a focusable element with the button role, so its links and Answer are controls of their own.
- **Omissions.** A positive `dropped` shows a neutral notice about items not shown or not scanned. Prefix the count with “At least” when `dropped_lower_bound` is true. Name the causes that apply to any tracker: the reader budget (500 for API trackers, 2,000 for local trackers), a size limit, an item the reader refused, or an item that is not valid on the wire; without claiming that omitted items are closed or that the item budget is the only truncation cause; relay byte limits can also trim snapshots. GitHub project omissions can include non-issue content.
- **Archived done items.** List, Columns, and Radar leave out the archived `done` items, so the Done column and the radar do not grow without end. Two settings of the project (Settings → Work; `projects.done_keep_days` and `projects.done_max_items`, read with the project and changed with `PATCH /v1/projects/{project}`) decide which: **Keep done items on the board for N days** (default 7, 0 to 3650; 0 archives every done item), measured from `closed_at` or, without it, `updated_at` (the last change), so an item exactly N days old stays and an item with neither time is never archived by age; and **Show at most M done items** (default 20, 0 to 1000), the newest first by that time, ties by ID in numeric order and an item with neither time counting as the oldest. The cap counts each lane's done items on its own in Columns and List, and every done item together on the radar. A done item past either limit is archived. Archiving is worked out on the whole snapshot, before the filters, so a filter never brings an archived item back or archives another; the filters then apply as usual, and Hide done hides done items whether archived or not. Archiving only filters: it never removes or changes anything in the tracker, the task files or the snapshot, and nothing moves on disk; moving old task files elsewhere is up to the project's coordinator, since trackers differ (the files tracker reads only what its glob matches, so a coordinator that moves files from `odd/tasks/*.md` into `odd/tasks/archive/` takes them off the board, [Task files](#task-files)). When any archived item passes the filters, a line **N archived · Show** ends that lane's Done column in Columns, that lane's list in List (also when the lane otherwise shows nothing), and sits in the radar panel's head; Show reveals them all, in every view and lane, and the line then reads **N archived · Hide**. The choice persists with the filters as `older` in `lab-ui-project-work`, the key of the earlier **Show older** toggle, which this line replaces. A lane's heading adds "· N archived" to its counts, and the Done column's count "· N archived", N being the archived items of that lane that pass the filters.
- **Lanes.** Columns and List group items by their `assignee`: a tracker's assignee or task-file owner, and for a ledger the owner column or nearest section heading, as the reader already defines. Lane names are trimmed, otherwise preserved, and sorted by name with numeric ordering; items without a name go in **Unassigned**, always present even when empty. Each lane's heading shows the filtered counts **in progress**, **in review**, and **blocked**. Columns repeats the state columns per lane, with independent paging and scroll positions; List sorts within each lane. The lane filter in the shared filters selects one or more lanes, including Unassigned, shows only those lanes, and persists as the array `lane` in `lab-ui-project-work`; it also filters Radar. Lanes from the snapshot remain visible when other filters empty them, with an empty message. A saved lane missing from a later snapshot remains selectable and shows an empty lane until the owner clears it. **With streams**, the lanes group by stream ([Streams](#streams)): every stream in the owner's order, even when empty, its heading naming its scope ("Linear project", "label search", "paths only"); then each Linear project no stream claims, by name, with **Make a stream** in its heading; then **No stream**, always last. A **Group by** choice in the filters, Stream (the default when the project has streams) or Assignee, keeps the lanes above one click away; it is kept with the filters (`group`), and changing it clears the lane filter.
- **Columns** (the board). Columns Backlog, To do, In progress, Blocked, In review, Done, and Unknown when any item is; Canceled only when the state filter's choices include it. Each column scrolls inside itself (no taller than the window leaves room for, at least 360 px), so a long column does not make the page long, and draws 50 cards at a time with **Show 50 more (N left)** below them. A card: the ID, the title, the priority, the labels, the assignee, the sessions as chips (provider dot, handle, a state dot; a link to the session), the latest `atc_progress` note ("worker-a3: in review — PR #41 open"), a checklist bar, and "waits on N" when it has open blockers. On a phone the columns scroll sideways, one column wide each, with scroll snapping.
- **List.** The same items as rows, sortable by ID, priority, state, updated and session; the default on a phone (up to 720 px), where rows are cards.
- **Radar.** The items the columns show (the filters apply, archived done items are left out with the radar's total cap, canceled shows only when the state filter's choices include it) as blips on the [sessions radar's](./console-api.md#the-radar) scope, with its look, card, keyboard, text alternative and motion rules. Its readout counts the shown items by state, as blocked, in review, in progress, to do, backlog (backlog or unknown), done and canceled, and pressing a count spotlights that state ([console-api.md, "The readout"](./console-api.md#the-radar)). The distance is the state: backlog and unknown on the outer ring (0.9), to do inside it (0.74), in progress mid-way (0.52) and further in as its progress fills (to 0.32), blocked held mid-way in Beacon with a pulsing ring, in review near the centre (0.16), done at the centre, faint. The distance says the state, so the angle says what an item is about: a sector per first label, the 7 most common in name order, then "other labels" and "no label" ("every item" when no item has a label), each named with its count; inside its sector an item's place comes from a hash of its ID. With streams, the sectors are by stream by default: one per stream with a shown item, in the owner's order, then **No stream**; a **Radar sectors** choice in the radar's filters, Streams or Labels, is kept with the filters (`sectors`). A project without streams keeps the sectors above. A blip is drawn by the sessions radar's own drawing ([console-api.md, "A blip"](./console-api.md#the-radar)): a dot in the state's colour (backlog faint Ink, to do Ink 300, in progress Radar, blocked Beacon with its ping, in review Sky and hollow with a short arc turning round it, done faint Radar and hollow), with a light ring when a live session works on it and, on that ring at the top right, a dot of each such session's provider colour (at most three); an owner item is a rounded square instead of a dot, so it stands apart among the blocked items, and its card names it an owner item with the count it unblocks; a blocked item's card says why, as its board card does. The card's head shows the item's glyph (the radar's own drawing of its blip, `LabRadar.glyph`) before the state, priority and readiness; the card then shows the ID and title, the checklist's bar, the latest note, the sessions as chips, the labels and the assignee; a click or Enter opens the item's sheet. Labels go to the items with live sessions first, then the most recently updated, under the sessions radar's label and placement rules (no label covers another label, a blip or the sector names; blips never overlap, and those with no free place gather in a group), at most 12 when there are more than 300 blips, so a ledger of a thousand items stays readable; the scope keeps a full update of 1,000 blips and their panel rows under 100 ms on a fast host; load tests bound it against an independent DOM/canvas reference when the host is saturated ([browser measurement](./console-api.md#tests-of-the-ui)). A redraw of the page (a snapshot, a filter change, a closed sheet) keeps the radar in the page, so a press in progress on it is not lost.
- **Filters.** Text (ID and title), lane, stream (with streams: each stream and **No stream**, "Any stream" with none, kept as the array `stream`), state, label, assignee, the session filter ("has a session" or "no session"), "ready only" and "hide done". Lane, state, label and assignee each take several values: an item passes such a filter when it has any of its chosen values, and passes the filters when it passes every filter that has a choice; a filter with no choice passes every item. The session filter takes one value. **Hide done**, beside "ready only", is the state filter without Done, not a choice of its own, so the two always agree: it is checked when the state filter has a choice that leaves Done out; checking it takes Done out of the choice (no choice, or a choice of Done alone, becomes every open state, leaving out Done and Canceled, so Canceled stays hidden as it is by default and shows only when the owner ticks it), clearing it puts Done back (every state but Canceled becomes no choice), and ticking Done in the checklist clears it. It applies in every view. Each multi-value filter is a compact button naming its choice ("Any state" with none, the value's name with one, "3 states" with several) that opens a checklist of its values with **All** and **None**; a change applies at once and the checklist stays open across redraws and snapshots until Escape (which returns focus to the button), a press outside it, or the button closes it. Its values are checkboxes reachable by Tab and the arrow keys, the button carries its expanded state and the filter's name for a screen reader, and on a phone the checklist opens in the row with rows at least 44 px tall. The choices and the view persist in `localStorage` (`lab-ui-project-work`), with `lane`, `state`, `label` and `assignee` as arrays; a saved single value from an earlier version reads as a one-value array and an empty or malformed value as no choice. List and Columns keep their filter row. Radar moves those same controls into its options in both normal and full-screen modes: a sheet over the square, dropped from the bar, which reserves no room above the scope and never covers the panel; the Filters control in the bar shows the active-filter count: the number of filters with a choice (the text, each multi-value filter with at least one value, the session filter, "ready only"), not the number of values chosen. Sweep, Titles, Details, and Sector names are remembered display toggles. Display, normal/full-screen expansion, and panel disclosure preferences use `lab-ui-project-work-radar`, separate from shared filters. Radar compacts the tracker, modes, and Refresh into one line, and lays out by the radar's one rule ([console-api.md, "Layout and panel"](./console-api.md#the-radar)), the same as Sessions: the square sized from the viewport below the real head, the panel beside it where it fits. The panel holds its sticky head ("9 items · 3 groups", and "1 of 9 shown" under it while the filters hide some; the caption is the screen reader's), the selected item's card (including Answer for a waiting request and Open), Needs attention, and Reading the radar, open by default with closing it remembered. Needs attention lists first every open owner item, whatever the filters show, in the strip's order (the most items unblocked first, then by ID), each with a **Waiting on you** badge in the warn colour, its ID, its title, how many items it unblocks and **Answer** when an open request is attached (otherwise "Not asked yet"), and a row selects the item's blip while the filters show it; then, each with its glyph, ID, title and reason, the items that wait on the owner ("Waiting on you"), the blocked items and the items in review, at most 20 rows in all (the owner items are never cut), and a blip row selects its blip ([console-api.md, "Layout and panel"](./console-api.md#the-radar)). An Items section lists the shown items in review, in progress, blocked, to do, backlog, and done order, with IDs, full titles, progress bars, and session dots. Rows and blips share selection. At a panel width of 48 rem, Items occupies a second column; otherwise it follows Needs attention, open by default with closing it remembered. The panel scrolls within the scope height. In an upright frame the panel sits below the square, and where it does not fit beside it the panel is a drawer, shown and hidden with Details. The options, the bar and the panel follow [The radar](./console-api.md#the-radar). Moving to List or Columns puts the controls back in the page, so a round trip between the views (Radar, List, Radar) leaves exactly one set of them: one filter row, one "ready only" checkbox and no repeated ID.
- **Detail.** Selecting an item opens a side sheet (a bottom sheet on a phone): the title, the state and its label, priority, type, labels, assignee, parent and blockers (each a link within the view), the body as safe markdown (`markdown.js`, the renderer of messages and owner requests: headings, lists, checklists, tables, code, rules, quotes and links; no raw HTML, no images, `http` and `https` links only, opening in a new tab with `rel="noopener noreferrer"`) without a first heading that repeats the title, the checklist on its own only when there is no body (a body shows its own), a ledger row's cells as a definition list with each cell's markdown rendered, and the sessions on it with their notes. Above the facts it says why the item is blocked as its card does, and lists its owner items (each a link, with Waiting on you), its outside reasons, and its Conversation section with requests that open their decisions on Approvals, threads and files ([Item conversation and deep links](#item-conversation-and-deep-links)). An owner item's sheet lists the items it unblocks. Escape and the close button close it.
- **Sessions on no item.** A closed section below, listing the live sessions the join left out.
- **None.** A project whose tracker is `none` shows the sessions with their `atc_progress` items and notes, grouped by item, and a line that a tracker can be chosen in Settings.

### On the project list

Each project's card ([console-api.md, "The Projects list"](./console-api.md#the-projects-list)) has a Work line, a link to its Work page. For a project with a tracker it reads "3 in progress · 5 ready · 1 blocked", adds the summary's age when it is older than an hour, and shows a warning mark with the code when the last read failed. Under the line, the summary's counts form one stacked bar in the Work page's order (in progress, in review, ready, to do without the ready items, backlog, blocked, done). Before the first read the line says "Not read yet" over a hatched bar, and a project whose tracker is `none` says "No tracker". **Refresh work**, an icon button in the list's head, calls `POST /v1/work/summaries/refresh` and reads the summaries again after 3 and 10 seconds. Opening the list reads `GET /v1/work/summaries` once and triggers no tracker read.

## Settings

The project's [Settings page](./console-api.md#project-settings-page), `#/projects/{id}/settings?section=tracker`, in the browser only ([security.md](./security.md): no `atc` command or MCP tool changes a tracker), has a **Tracker** section:

| Kind | Fields |
|---|---|
| None | — |
| Beads | Database: "This checkout's `.beads`" or "A database on the server" with its name; the tracker machine |
| YouTrack | Instance URL; project short name; absolute token file path on the tracker machine; tracker machine; state overrides. Explain that this makes outbound HTTPS requests while viewed and requires a read-only account |
| Task files | The layout (one file per item, or a table); the glob or the table file; for a table, the ID, state, depends-on and owner columns and the owner items' heading, each blank for the default; the tracker machine |
| GitHub | Repository or Projects v2 reference; optional project; credential-file path; tracker machine |
| GitLab | Project path; HTTPS API base; optional board ID for label states; credential-file path; tracker machine |

**The tracker machine**: a select of the live machines, and "Default (<name>)" for NULL.
- **States** (Beads, task files, and API trackers): the owner's `state_map`, as rows of a state and a category, with Add and Remove.
- **Test connection** posts the page's values to `POST /v1/projects/{project}/work/test` and shows what `atcd` found: the count by category, three sample items, and every state it saw with its category, each with "Map" (adds a row to States); or the error and what to do about it ("No file matches `odd/tasks/*.md` in the checkout on alpha", "`bd` is not installed on alpha"). Only the latest test's answer is shown: pressing it again, or changing the settings and pressing it, drops the answer of an earlier test that arrives later. Saving does not need a passing test.

Settings also has a **Streams** section (`?section=streams`), after Tracker: the project's `streams_from_tracker` ("Linear projects without a stream": propose them, or make a stream for each automatically), saved with the page; a line with the number of Linear projects in `stream_skip` (removed, moved off or dismissed: not proposed or made a stream automatically) and **Clear the list**; and a card per stream in order (its name, slug, scope, paths, notes file and cap, with a warning badge "at most N workers, above the ceiling of C" when the stream's cap N is above the `project_worker_cap_max` setting C, and "The project no longer reads Linear: this stream matches no item" for a tracker project stream of a project that does not), each with **Up**, **Down**, **Edit** and **Remove**, whose `aria-label`s name the stream ("Edit Billing"), and **Add stream** (at most 12). The stream dialog has the name, a slug (blank: made from the name; it never changes), the scope (Paths only; Linear project, only with Linear; Label, with any tracker), the Linear project ID or label, the paths one a line, the notes file's root and path, and the worker cap (blank, or a whole number from 0 to the `project_worker_cap_max` setting: a new value above it is refused in the dialog with a message that names the setting, while a cap the stream already has above a lowered setting saves unchanged, and the dialog's help says it is above the ceiling). Stream changes apply at once, outside the page's Save. The lead settings of W3 and W4 are not shown until their slices.

## Brief fragments

`tracker_files.tmpl` joins `tracker_none.tmpl` and `tracker_beads.tmpl`, and every fragment defines one more template, `tracker.report`, which the core calls in work cycle step 4: what the worker's opening prompt says about `atc_progress`. The rule in every fragment: **the coordinator claims and closes; workers report** (decision W4).

| Template | `none` | `beads` | `files` |
|---|---|---|---|
| `tracker.goal`, `tracker.project`, `tracker.launch_arg`, `tracker.find`, `tracker.launch`, `tracker.progress`, `tracker.close`, `tracker.rule` | As before | As before | Below |
| `tracker.report` | `the worker calls atc_progress with a short name of its task, a state and a one-line note at each milestone, with the steps done of a total when it knows its step count, and with state done when it finishes` | `the worker calls atc_progress with the issue, a state and a one-line note at each milestone, with the steps done of a total when it knows its step count` | `the worker calls atc_progress with the task ID, a state and a one-line note at each milestone, with the steps done of a total when it knows its step count` |

The `files` fragment, with `<ref>` the tracker's reference:

| Template | `files` |
|---|---|
| `tracker.goal` | Work through the task records in `<ref>` whose status is a to-do word and whose dependencies are done, and ask the owner (atc_send to owner) when it is unclear what matters most |
| `tracker.project` | `- Task files: <ref> in the home repository (one file per task, or: one table)`; from release A6, "in the folder <slug>" or "in the repository <slug>" when `root` names one |
| `tracker.launch_arg` | `task ID, ` |
| `tracker.find` | 1. Read the records in `<ref>`: a record is ready when its status is a to-do word and what it depends on is done. 2. Choose one and claim it: set its status to in progress and its owner to the worker's handle (in front matter, or the State cell of a table), commit that on the default branch's checkout, then launch. A record without a status gets one when it is first taken. You are the only writer of the records; workers report with atc_progress |
| `tracker.launch` | the task ID, a branch named `lab/<task-id>` |
| `tracker.progress` | keeps its record's checklist on its branch, |
| `tracker.close` | ` Then set the record's status to done with the merge commit, on the default branch.` |
| `tracker.rule` | ` and its task files` |
| `tracker.owner` | For the table layout, a rule: `- When a unit waits on the owner, record it in the tracker's "Waiting on the owner" table and raise one atc ask --item <owner item id> per owner item; the answer arrives as a message; then update the table and every row it unblocks.` For one file per item, and for `none` and `beads`, nothing |

The core calls `tracker.owner` in its Rules, after the rule to report to the owner. The golden tests of [coordinators.md](./coordinators.md#the-brief) gain the `files` cases, and the `beads` and `none` cases change only by the `tracker.report` clause. A Beads claim names the coordinator that made it, because `atcd` sets `BEADS_ACTOR` to every launched session's handle; the worker it launches reports with `atc_progress`.

## Database cost

The console's Postgres is shared with other applications. This feature writes nothing on a hot path.

| What | Stored | Written when |
|---|---|---|
| Items, bodies, snapshots | Nothing: `atcd` and the console's memory only | — |
| `project_work` (one row per project that ever had a snapshot) | `summary`, `error_code`, `machine_id`, `changed_at` | Only when the summary or the error code differs from the stored row; the console keeps the stored row in memory after its first read, so an unchanged snapshot reads nothing either |
| `projects.tracker_config`, `tracker_machine_id` | The owner's settings | On a Settings save that changes them, as every project field |
| `workstreams`, `projects.streams_from_tracker`, `stream_skip` | The owner's streams and settings ([Streams](#streams)) | On a change by the owner, Dismiss included; with `create`, once per Linear project a snapshot names that no stream claims, in one transaction; a snapshot that claims every project writes nothing |
| `sessions.work_state`, `work_note`, `work_done`, `work_total`, `work_at`, `issue_ref` | What `atc_progress` set | On an `atc_progress` that changes a value: one `UPDATE` and one event |

| Operation | Database cost |
|---|---|
| A Work view open | One read of the project's work sessions, of its open requests that name an item, and of the project and its streams, again after a change the console commits, and at once after a change of the project's `updated_at`, which a stream's change moves, at most every 5 seconds per project (a change inside the 5 seconds is read at their end) |
| A snapshot that changes nothing | Nothing: `atcd` sends no frame |
| A snapshot whose summary is unchanged | Nothing |
| A refresh's or a test's read that lands a snapshot | One read of the project and of its streams, for the summary's streams |
| The project list | One read of `project_work` (a row per project) |
| `atc_progress` | One read of the lane by key; one `UPDATE` and one event when a value changes |
| Nobody looking | Nothing, and no tracker read |
| Heartbeats, uploads, desired state | One more relay kind in desired state, in memory; nothing per heartbeat |

## Security

| Concern | Rule |
|---|---|
| Credentials | Beads and task files need none. API credentials remain on the tracker machine in the bound files described above; the console sends configuration and a file path, never a token |
| What `atcd` runs | `bd` with the fixed vectors of [Beads](#beads), never `sql`, `serve` or a write, with `--readonly`; no shell. The reference and an item ID are validated against the patterns above before they reach a command line, and an ID never starts with `-` |
| What `atcd` reads | Only files below the checkout that pass [the file reader](#the-file-reader)'s checks |
| Untrusted text | Titles, labels, notes and bodies are attacker-influenced. Titles and labels render as text; bodies through `markdown.js`, without images or raw HTML |
| What reaches agents | Nothing from the Work view. "Launch a worker" passes the item's ID, never its body |
| Events and logs | Counts, codes and sizes only: no title, body, label, assignee, note or path |
| Owner-only | Tracker settings, Test connection and every route above need the owner's browser session. `atc_progress` changes only the console's view of the caller's own session |

## Tests

- Mapping: Beads JSON captured from a disposable database (`bd` 1.3.4, with the identities replaced), each status and close reason; the default state table and `state_map`.
- Task files: YAML and TOML front matter, every status-line form, checkboxes, `unknown`; a table with bold IDs, `Waits on` with `(approved)`, a `Landed` section, owners from headings and from a column; a `Waiting on the owner` table (renamed by `columns.owner_heading`), its rows open and closed each way, `the owner: <ID>` matched whole and ignoring case, an unmatched one and another person as outside reasons, and a unit sharing a word with an owner item.
- The file reader against a real disposable directory: `..`, an absolute glob, a symbolic link out of the checkout, `.git/`, `.env.md`, a file over 256 KiB, a swapped inode, the file and byte limits.
- Beads against a real `bd` in a disposable directory: `--readonly` refuses a write, `DO_NOT_TRACK=1` is set, a claim under `BEADS_ACTOR` shows as the item's assignee and joins the session.
- The relay: a frame only on a changed hash; refresh at most every 2 seconds, with an injected clock and refresh wait (a burst waits the whole window and reads once, a refresh inside it waits only the rest, one after it reads at once), never a real two-second wait; `once`; an `error` frame keeps the last snapshot; the console closes the relay 30 seconds after the last viewer and opens none without one.
- Store: `project_work` written only on a changed summary or error; `atc_progress` only on change.
- The view's join of requests: by the item's ID, by an owner item in `waits_on_owner`, ignoring case and spacing; closed requests and other projects' left out; one read per load, none per item.
- UI: the board, the list, the filters and the detail at 1440 × 1000 and 390 × 844 in a real browser; `markdown.js` against hostile bodies; a blocked card's reason and badge, the strip and its order, and Answer opening the request inline and clearing it once answered, in the light and dark themes.

Browser tests wait for the requested item and its owner request in the current snapshot before opening controls or reloading to check saved preferences. This keeps a preference check from canceling the initial tracker subscription before its first snapshot. Their disposable daemon retries failed relay opens and can reopen relays that ended.

## Deferred

- Editing items from the console.


## Jira

The `jira` reader runs on the tracker machine, never in the console. It connects
out only during a Work read. `tracker_ref` is the project key; `tracker_config`
names the HTTPS API base `url`, an absolute machine-local `token_file`,
`deployment` (`cloud` or `data_center`), optional `state_map` overrides, and an optional
`estimate_field`, a custom field such as `customfield_10016` (story points), which
the reader asks for and reads as the item's `estimate`. Jira sends the field as `null` on an issue that has none: that item has no estimate, not 0.
The database CHECK widening is integrated with the other phase E trackers.

The owner creates the `token_file`, for example
`/home/user/.config/atcd/trackers/jira.toml`, on that machine.
The immediate directory must be mode 0700 and the regular file mode 0600,
symbolic links are refused. The file is read again on every read, is at most 16 KiB, and contains
only unique keys with double-quoted string values (one per line):

```toml
kind = "jira"
url = "https://api.atlassian.com/ex/jira/example-cloud-id"
username = "reader@example.com"
token = "EXAMPLE_READ_TOKEN"
```

`url` is the credential's fixed HTTPS API base, without user info, query, or
fragment. Cloud scoped tokens use `https://api.atlassian.com/ex/jira/<cloud-id>`;
classic tokens may use the site URL. Cloud uses Basic email/token authentication;
select only the endpoint's documented read scopes (`read:jira-work` classic scope,
or its granular read scopes). Data Center config sets `deployment = "data_center"`,
omits credential `username`, uses its instance/context URL and a Bearer personal access token
for an account with read-only project permissions. PAT permissions inherit the
account's permissions. The file URL must exactly match the config, so changing the
console URL cannot redirect a credential. No request follows a redirect. Tokens, responses and
transport errors never appear in error messages. Unsafe files return
`credential_refused`; a missing file returns `credential_missing`; 401 returns
`unauthorized`, 403 returns `scope_missing`, and 429 returns `rate_limited`,
transport failures return `unreachable`, and other HTTP or malformed-response
failures return `parse_failed`. A 429
uses the shared client's bounded `Retry-After` time to suppress subsequent reads
and refreshes until the backoff expires. Reads have an overall 30-second deadline,
a 20-second per-request deadline, and the shared 8 MiB response limit.

Cloud uses GET `/rest/api/3/search/jql` and sequential `nextPageToken` paging,
ending on `isLast: true`, a missing token, or 500 unique items. A repeated token
or duplicate-only page fails rather than presenting a partial ready queue.
Data Center uses GET `/rest/api/2/search`, advancing `startAt` by the number
returned, ending at `total` or an empty page. Both read in two passes that share one 500-item budget, and poll every 60 seconds: first every issue whose status category is not Done (`ORDER BY key ASC`), then the issues resolved in the last 14 days (`statusCategory = Done AND resolved >= -14d ORDER BY resolved DESC, key DESC`), newest first. Open issues therefore never lose their place to closed ones. When the open pass uses the whole budget, the closed pass is a one-issue probe: any closed issue it finds is counted as dropped (Cloud: `dropped = 1` with `dropped_lower_bound = true`; Data Center: its `total`).
A short Cloud page is not the end when it carries a new cursor. Both deployments retain at most 500 unique items. At that cap (the two passes together), Cloud reports `dropped = 1` with `dropped_lower_bound = true` when its final page has a next cursor and is not last; an explicitly final page reports zero, including exactly 500 issues. Data Center reports the remaining `total - startAt - returned` count of the pass that stopped, plus the closed total when the open pass filled the budget. Cloud skips the closed probe once the open pass already reported a lower bound. Snapshot, API adaptation, and relay framing preserve the count and lower-bound flag without shared mutable pagination state.

Mapping uses `status.statusCategory.key`: `new` maps to `todo` (`Backlog` by
name maps to `backlog`), `indeterminate` to `in_progress` (`review` in the name
to `in_review`, `block` or `wait` to `blocked`), and `done` to `done` (resolutions
`Won't Do`, `Duplicate`, or `Cannot Reproduce` to `canceled`). Unknown categories
remain `unknown`. Owner overrides by normalized status name take precedence.
No sprint/backlog inference is made without board data. Only inward issue links
of type `Blocks` are blockers; outward Blocks and other link types are ignored.
A linked issue whose category is not done blocks readiness even outside the
project or snapshot; missing linked status is conservatively open. Ready means
`todo` and no open blocker. Parent keys, labels, type, assignee display name, and
creation/update/resolution timestamps are retained. Priority is omitted because
Jira administrators can reorder priority IDs. Detail reads the fixed issue endpoint
for a validated key in the configured project. Data Center descriptions are text;
Cloud ADF is reduced to plain text, with no embedded media or HTML rendering.

The Jira brief tells the coordinator to find ready project issues, claim and
transition them with its own Jira tools, and close after merge. Workers report
with `atc_progress`; the reader never writes. Branches are `lab/prj-123` for
`PRJ-123`. Jira search can be eventually consistent after an agent changes an issue.

API facts were checked against Atlassian's [Cloud issue search reference](https://developer.atlassian.com/cloud/jira/platform/rest/v3/api-group-issue-search/),
[API token documentation](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/),
[Data Center search reference](https://developer.atlassian.com/server/jira/platform/rest/v10000/api-group-search/),
and [personal access tokens](https://confluence.atlassian.com/enterprise/using-personal-access-tokens-1026032365.html).

## Configurable worktree roots

Worktree placement follows the per-machine root and console-wide default in terminal.md, “Worktrees”; changing the setting does not move paths of existing lanes.

## Item conversation and deep links

The Work page accepts `?item=<id>` on `#/projects/<project>/work` and opens that item’s sheet, including when board filters hide it. The sheet begins with Conversation: decisions (including decided requests), threads whose first message names the item, and their attached files, with counts. Decisions link to `#/approvals?request=<id>`: a desk opens the decision pane and keeps the address; a phone rewrites to `#/approvals/<id>` and opens the decision page; threads open the conversation; files use the shared attachment viewer. Empty conversations say that no message, decision or file names the item yet. Task chips in Inbox and Approvals link to this address with project and item encoded.
