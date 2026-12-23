# Proposal 0002: session handles, machine terminals and schedules

- **Status:** proposed
- **Date:** 2026-12-20
- **Builds on:** [proposal 0001](./0001-portable-deployments.md), phase A1 (migration `0011_settings_access.sql`), and the port of Lab Console v0.2.27 (migrations `0009_pending_commands.sql` and `0010_project_color.sql`, [follow-up F1](#follow-up-tasks), done): releases A2 and A3 build on both. Schedules read the console's time zone, the `time_zone` row of `console_settings`, and recompute through A1's `console.SettingsHook`; `issue_ref` replaces `beads_issue` here as there. This proposal does not specify A1.
- **Amends:** proposal 0001's [Name](./0001-portable-deployments.md#name) table: the managed tmux sessions are `lab-<handle>` from release A2, and become `atc-<handle>` (not `atc-<lane>`) in phase D.
- **Affects:** [architecture.md](../specs/architecture.md), [terminal.md](../specs/terminal.md), [session-discovery.md](../specs/session-discovery.md), [messaging.md](../specs/messaging.md), [coordinators.md](../specs/coordinators.md), [data-model.md](../specs/data-model.md), [console-api.md](../specs/console-api.md), [worker-protocol.md](../specs/worker-protocol.md), [security.md](../specs/security.md), and two new specs, [schedules.md](../specs/schedules.md) and [owner-requests.md](../specs/owner-requests.md)

This proposal adds these things the owner asked for:

| Release | Part | What the owner gets |
|---|---|---|
| A2 | [Session handles](#session-handles) | Every session has a short, readable, unique name that works in the UI, in URLs, in `lab` and in message addresses |
| A2 | [Machine terminals](#machine-terminals) | A shell on any machine, opened from its machine page, in the browser |
| A2 | [Typed launch options](#typed-launch-options) | Extra directories for Claude Code and Codex, and allowlisted Codex settings such as the project-root markers, on any launch, with no free-form arguments |
| A2, A3 | [Session resume](#session-resume) | A coordinator relaunches its ended workers with their conversations, a coordinator the console restarts can resume its own, an ended observed session continues as a managed one, and a schedule can resume a session |
| A2 | [Owner requests](#owner-requests) | Anything that needs the owner's input (a decision, an approval, a check of a device) on the Approvals page, answered with one click; workers ask their coordinator first, which answers or escalates; files and HTML prototypes shown inline, the prototypes in a sandbox |
| A3 | [Schedules](#schedules) | Prompts, worker launches, coordinator starts and resumes that the console runs at set times, with no system cron |

Each part names its data, events, routes, CLI and MCP surface, UI, retention, tests and database cost. The specs hold the normative text; this proposal records the design and why. The owner's decisions are marked **Decided**; choices this proposal makes are stated as rules; what was left open is in [Decisions](#decisions), as the owner settled it.

## Session handles

**Decided:** every session gets a handle: human-readable, unique among live and ended sessions, editable by the owner. The lane ULID stays the primary key, so nothing that refers to a session changes. Handles show in the UI and in URLs, and a URL with a ULID still works. `lab` accepts a handle wherever it accepts a lane ID. The managed tmux session is named `lab-<handle>`, and discovery keeps recognizing it by `@lab_lane`.

### The handle

| Rule | Value |
|---|---|
| Characters | Lowercase ASCII letters, digits and `-`; starts and ends with a letter or digit; 1 to 64 characters (`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`), because a handle becomes the default name and a session's name is capped at 64 (`protocol.MaxSessionName`) |
| Refused | `owner`; any 26-character string that is a ULID in either case, so a handle can never be read as a lane ID |
| Default form | `<prefix>-<role>-<n>`: the project's slug (or, for a session with no project, its machine's name), the role (`worker`, `coordinator`, `driven`), and a counter per `<prefix>-<role>` that starts at 1, such as `codeatc-worker-12` or `beta-driven-3` |
| From a given name | A launch that gives a `name` takes its handle from it: lowercased, every run of other characters replaced by one `-`, hyphens trimmed from both ends, cut to 64 characters. An empty result, `owner`, or a ULID falls back to the default form |
| Taken | A handle derived at a launch or a discovery that another session holds (live or ended) gets `-2`, `-3`, ... (the smallest free suffix, the part before it cut so the whole fits 64 characters). A rename to a taken handle is refused (`409 handle_taken`) |
| Assigned | Once, when the console creates the session's row: at a launch (owner, coordinator, schedule, coordinator start), or when it first assigns a lane to an observed session. A relaunch keeps the lane and so the handle. Adoption, release and a project change never change it |
| Unique | Among every row of `sessions`, live or ended (`UNIQUE (handle)`) |
| Reused | A handle is free again only when its session's row is deleted by retention (400 days after it ended), or when the owner renames that session to something else. The console never takes a handle from an ended session by itself, so an old link or message never points to a new session |

The counter lives in `handle_counters` (one row per `<prefix>-<role>`). Taking a default handle increments it in the transaction that creates the session; when the resulting handle is taken (the owner renamed a session to it), the console increments again, at most 100 times, and then uses the lane's last 6 characters in lowercase instead of `n`.

Default names change with this. A launch that gives no `name` now gets its handle as its name, which Claude Code shows and Remote Control uses ([terminal.md](../specs/terminal.md#session-names)). Before, the default was `<project>-<role>-<issue or the lane's last 6 characters>`. One name everywhere is the point of the handle; the issue still shows in the session's row and branch.

### Where handles work

| Surface | Change |
|---|---|
| Owner API | Every route with `{lane_id}` in its path also takes a handle. The console reads a path value that is a valid ULID as a lane ID, and anything else as a handle (one indexed lookup). The session JSON carries `handle` |
| UI URLs | `#/sessions/<handle>`, `#/sessions/<handle>/pane` and `/terminal?lane=<handle>`. The UI writes handles in the links it makes; a ULID in a link still opens the session |
| `lab` | `lab stop`, `lab command` (with `--when-idle` too), `lab screen` and `lab answer` take a handle (or `handle:<h>`) wherever they take a lane ID or `lane:<id>`. `lab sessions` shows a `HANDLE` column, and `--json` has `handle` |
| MCP | `lab_stop`, `lab_command`, `lab_screen` and `lab_answer` take a handle in `lane_id`; `lab_sessions` lists `handle` |
| Machine routes | The coordination routes that `labd` forwards (`stops`, `commands`, `screen`, `answers`) resolve a handle as the owner API does |
| Pending commands | A command queued with `when_idle` resolves the handle when it is queued and names the lane from then on: `pending_commands` is keyed by `lane_id`, the `commands` item of desired state names the lane and its generation, and the `session.command_*` events have the lane as subject, so a rename while a command waits changes nothing. The answers of `lab_command` add `handle` |
| Messages | A new address `handle:<h>`. `lab send --to` and `lab_send`'s `to` also take a bare handle: an address with no `:` other than `owner` is read as `handle:<address>`. The directory lists `handle:<h>` second, after `coordinator:<project>`, so the wrapper line names the sender by its handle |

### Rename

`POST /v1/sessions/{lane_id}/rename` takes `{"name"}`, `{"handle"}` or both. `name` keeps today's meaning (the title, and `/rename` typed into Claude Code). `handle` sets the handle, by the rules above, for a live or an ended session; renaming an ended session is how the owner frees a handle. The change writes `session.handle_changed` (`from`, `to`) with the owner as actor, in one transaction with the row.

Renaming a running managed session renames its tmux session:

1. The console's desired state for the session's machine carries a `tmux_renames` item for every live managed session on the console's socket whose tmux session (the part of `tmux_target` before `:`) is neither `lab-<handle>` nor its fallback below, so a rename that took the fallback clears its item too. The item is computed when a snapshot is built; it is never stored.
2. `labd` finds the lane's tmux session by its `@lab_lane` option, and runs `rename-session` on it to `lab-<handle>`, addressing it by its tmux session ID (`$<n>`), which a rename does not change, as every action on a managed lane does once it has found the session ([terminal.md](../specs/terminal.md#session-naming)). A name that another tmux session holds (an ended lane's dead pane, kept for 10 minutes) makes it use `lab-<handle>-<the lane's last 6 characters in lowercase>`. The item carries `requested_at`, the session's `handle_set_at` (when its handle was last set, which only grows), and `labd` records `rename:<lane>:<requested_at>` in its journal, so it renames once per request and the newest request wins: a handle renamed a, b, a, b ends as `lab-b`, where keying on the name would have left `lab-a`.
3. Clients attached to the session stay attached: tmux moves them with the session.
4. Discovery's next `list-panes` (within 5 seconds) reports the new `tmux_target`, and the item leaves the snapshot.

Until then nothing depends on the old name: from A2, `labd` finds a managed lane's tmux session by `@lab_lane` whenever it acts on one (a launch's duplicate check, a stop, an attach or pane relay, the upkeep, a rename, typing a pending command, and message delivery by typing into the pane, which today takes the target from discovery's row), never by computing `lab-<lane>` or by the name in a stale `tmux_target`.

### Upgrade

- **Database.** Migration `0012_session_handles.sql` adds `sessions.handle` and `sessions.handle_set_at`, fills them for every existing row in the default form (numbered by `created_at`, then `lane_id`, per `<prefix>-<role>`), makes it `NOT NULL` and unique, and seeds `handle_counters` with the highest `n` of each prefix. The parse of `<prefix>-<role>-<n>` from its right end is unique, because roles are a fixed set, so the backfill cannot collide.
- **Running `lab-<ulid>` sessions.** The rename rule covers them: after the upgrade, every live managed session's tmux name differs from `lab-<handle>`, so its machine's desired state carries a rename, and an upgraded `labd` applies it within seconds. No session restarts, and attached browsers stay attached. A `labd` not yet upgraded ignores the item (unknown fields of desired state are ignored at run time) and keeps finding its sessions by `@lab_lane`; it renames them once it is upgraded.
- **Mixed versions.** `labd` names the features it supports at session open (`handles`, `launch_options`, `terminals`, `tmux_rename`). Until every machine's `labd` names `handles`, wrapper lines keep naming senders by `name:` or `lane:`, so a recipient whose `lab` predates handles can answer the address it reads; `lab send --reply`, which names a message and not an address, works either way.
- **Launches.** A launch item carries `handle` and `tmux_session` (`lab-<handle>`), and `labd` names the session from it. The environment gains `LAB_HANDLE`.
- **Phase D.** Proposal 0001's rename makes the prefix `atc-`; the same rename item moves `lab-<handle>` to `atc-<handle>`.

### Data, events and cost

| Item | Change |
|---|---|
| `sessions.handle` | `TEXT NOT NULL`, `UNIQUE` index `sessions_handle` |
| `sessions.handle_set_at` | `BIGINT NOT NULL`: when the handle was last set, which only grows; a tmux rename's `requested_at` |
| `handle_counters` | `prefix TEXT PRIMARY KEY, last_n BIGINT NOT NULL` |
| Events | New `session.handle_changed` (owner, session: `from`, `to`). `session.launch_requested` and `session.discovered` gain `handle` |
| Desired state | `launches[]` gain `handle` and `tmux_session`; new `tmux_renames[]` (`lane_id`, `generation`, `name`, `requested_at`) |

| Operation | Database cost |
|---|---|
| A new session (launch or first discovery) | One upsert of `handle_counters` and the existing insert of the session, in its transaction; a retry on a taken handle reads the unique index |
| A path, `lab` argument or address that is a handle | One lookup on `sessions_handle` |
| Rename | One update of the session, one event, one `desired_rev` bump |
| Snapshot with `tmux_renames` | A filter over the machine's live managed sessions, which the snapshot already reads; built only when the revision changes |
| Discovery reports, heartbeats | None new: the tmux name arrives in `tmux_target`, which the console already writes when it changes |

### Tests

- Store: default handles per prefix and role, a project-less session's machine prefix, the suffix on a taken handle, the counter's retry, the refusal of `owner`, ULIDs and bad characters, rename to a taken handle (`handle_taken`), rename of an ended session, and uniqueness under two concurrent launches.
- Migration: apply the migrations before it, seed sessions of several projects, roles and machines (and one with no project), apply it, and check the handles, their uniqueness and the counters.
- Console: every `{lane_id}` route answers for a handle and for a ULID; `handle:`, a bare handle and the directory's order; the machine routes resolve handles; `session.handle_changed` is written.
- `labd`, with real tmux on a disposable socket: a launch makes `lab-<handle>`; a rename item renames a running session while a client is attached and the client stays attached; a `lab-<ulid>` session from before the upgrade is renamed; a name held by a dead pane falls back to the suffixed name; stop, attach, the pane relay and the upkeep work across a rename (they find the session by `@lab_lane`).
- `lab` and MCP: each command and tool that takes a lane takes a handle.

## Machine terminals

**Decided:** the owner can open a shell on any machine from its machine page. `labd` starts the owner's login shell in a tmux session on its managed socket, and the browser attaches through the existing attach and pane paths. Terminals are their own kind: never counted as an agent, a worker or a coordinator, never discovered as one, never given messages. They end when the owner ends them or the shell exits. Local mode works the same way.

### Model

A terminal is a row of its own table, `terminals`, not a session. Nothing that lists, counts, routes to or limits sessions reads that table, so no existing check has to learn to skip it.

| State | Meaning |
|---|---|
| `pending` | The owner asked; `labd` has not opened it |
| `open` | The shell runs in its tmux session |
| `closed` | Final. `close_reason`: `closed` (the owner), `exited` (the shell exited), `idle`, `open_failed`, `open_expired`, `process_gone` (the tmux server or session vanished, as at a reboot), `machine_revoked` |

The owner asks with `POST /v1/machines/{id}/terminals` (`{"cwd"}`, optional: an absolute directory; the home directory when absent). The console stores a `pending` row with `expires_at` 2 minutes ahead, writes `terminal.open_requested`, raises the machine's revision and answers `201`. The UI then opens the terminal page, which attaches; the attach answers `409 terminal_pending` until the terminal opens, and the page's existing reconnection (1 second, doubling to 10) retries it. A pending terminal past `expires_at` gets `terminal.open_failed` with the code `open_expired` and is closed: the console, the only writer of pending terminals, keeps a timer in memory for each one (and sets them again from one read at start), in a loop started with `Routes.Go`, so no query runs on a schedule for it and none fires after the console closed. A terminal on a sleeping machine is not worth opening later. A `terminal.opened` that arrives after the console closed the terminal marks it `stray`, and desired state asks `labd` to close it, so no shell runs on uncounted.

### What `labd` does

Desired state gains two lists: `terminals` (each pending terminal: `terminal_id`, `cwd`, `requested_at`, `expires_at`) and `terminal_closes` (each open terminal the owner closed: `terminal_id`, `requested_at`). `labd` applies each once, keyed in its journal as `terminal:<id>` and `terminal_close:<id>`, and keeps `terminals.json` in its state directory (mode 0600) with each terminal it opened.

Open:

1. If `expires_at` passed, report `terminal.open_failed` with `open_expired`.
2. If a tmux session on the console's socket has `@lab_terminal` equal to the ID, report `terminal.opened` again with its pane (a `labd` that crashed after creating it).
3. Preflight: tmux on `PATH` (`tmux_missing`), the directory exists (`cwd_missing`), the shell exists and is executable (`shell_missing`).
4. Create it in the same call that configures the server, as a launch does ([terminal.md](../specs/terminal.md#tmux-sockets)): `new-session -d -P -F '#{pane_pid}' -s term-<id in lowercase> -n shell -x 200 -y 50 -c <cwd> -- /usr/bin/env K=V ... <shell> -l`, then `set-option -t =term-<id>: @lab_terminal <id>` and `set-option -w -t =term-<id>: remain-on-exit off`, so the session goes away the moment the shell exits.
5. Report `terminal.opened` with `pid`, `process_started_at`, `tmux_target`, `shell` (its path) and `cwd`.

The shell is the owner's login shell from the password database (`getent passwd <uid>`, field 7, on Linux; `dscl . -read /Users/<user> UserShell` on macOS), else `labd`'s `SHELL`, else `/bin/sh`, started as a login shell (`-l`) so it reads the owner's profile (mise, the secrets file). Its environment is steps 1 to 4 of a launch's ([terminal.md](../specs/terminal.md#environment)), plus `LAB_MACHINE` and `LAB_TERMINAL_ID`, and no `LAB_LANE_ID`, `LAB_ROLE` or `LAB_PROJECT`.

Close (`terminal_closes`): `kill-session -t =term-<id>` (the shell and its foreground jobs get `SIGHUP`), then `terminal.closed` with `closed`. A missing session is not an error.

Upkeep, every 15 seconds with the managed sessions' (`list-sessions -F '#{session_name}\t#{@lab_terminal}\t#{session_attached}\t#{session_last_attached}\t#{session_created}'` on the console's socket, no new process per terminal):

- A terminal in `terminals.json` with no tmux session: `terminal.closed` with `exited` when `labd` saw it alive in its last pass, `process_gone` when the server itself is gone or after a `labd` restart.
- **Idle:** a terminal with no client attached for 24 hours (`session_attached` is 0, and `session_last_attached`, or `session_created` for one never attached, is 24 hours old) is closed with `idle`. The attach count, not the shell's activity, decides, so a long job in a terminal the owner keeps open in a tab is never cut, and a forgotten detached shell does not live forever. A detached job that must outlive 24 hours belongs in an agent session or in the machine's own service manager.
- An attach relay whose tmux client ends because its terminal's session is gone sends `exit` with `session_ended` (the browser closes with `4409`) and reports `terminal.closed` with `exited` at once, without waiting for the next pass.

### Browser path

The attach and pane paths gain a terminal target beside a lane: the relay items carry `terminal_id` instead of `lane_id`, and `labd` attaches to `=term-<id>:` on the console's socket. Everything else is the existing code: the WebSocket subprotocol `lab.attach.v1`, the frames, resize, read-only viewing, copy, history, the phone's compose line, the pane view's screens, input and scrollback.

| Route | Does |
|---|---|
| `POST /v1/machines/{id}/terminals` | Opens a terminal: `201 {"terminal": ...}`. `409 too_many_terminals` past the limit, `409 terminals_unsupported` for a `labd` that does not offer terminals, `400 invalid` for a relative `cwd` |
| `GET /v1/terminals` | `{"terminals": [...]}`, the ones not closed, oldest first; `machine` filters; `closed=1` adds the closed ones of the last 7 days |
| `GET /v1/terminals/{id}` | `{"terminal": ...}` |
| `POST /v1/terminals/{id}/close` | Closes it: a pending one at once, an open one through `labd`. `200 {"terminal": ...}`; closing a closed one changes nothing |
| `GET /v1/terminals/{id}/attach?cols=&rows=&read_only=` | The attach WebSocket, with the checks of a session's attach except the observed confirmation (`409 terminal_pending`, `409 terminal_closed`, `409 machine_unreachable`, `409 too_many_relays`) |
| `GET /v1/terminals/{id}/pane`, `POST /v1/terminals/{id}/pane/input`, `GET /v1/terminals/{id}/pane/scrollback` | The pane view, its input and its scrollback, as for a session; a `screen` event carries `terminal_id` |
| `GET /terminal?terminal=<id>[&ro=1]` | The terminal page |

**Limits.** At most 4 terminals per machine that are not closed (`409 too_many_terminals`). A terminal's attach relays count toward the machine's 16 relays, and a terminal holds at most 4 attach relays, as a session does.

**Feature check.** `labd` adds `"features": ["terminals", "tmux_rename"]` to its session-open body (protocol 1 stays: the field is optional, and a console ignores what it does not know). The console stores it with the manifest, and refuses to open a terminal on a machine whose current `labd` session did not name `terminals`, so an old `labd` never holds a pending terminal it cannot open.

### Kinds kept apart

- **Discovery.** A shell is not a Claude Code or Codex process, so discovery never reports it. An agent CLI the owner starts inside a terminal is an ordinary observed session (role `driven`), as one started by hand in any tmux is: its pane is on the console's socket without `@lab_lane` ([session-discovery.md](../specs/session-discovery.md#tmux-sockets)), and stopping it never touches the terminal.
- **Counting.** No limit, cap, `lab_hosts` count, usage view or session list reads `terminals`.
- **Messages.** No address resolves to a terminal, and the directory never lists one.
- **Agents.** No route `labd` forwards, no `lab` command and no MCP tool names a terminal. Only owner routes open, attach to, type into or close one, so a coordinator's `lab_command`, `lab_screen` and `lab_answer`, which take lanes only, cannot reach the owner's shell.
- **`lab` inside a terminal.** A process in a terminal has a controlling terminal and no session among its ancestors, so the local socket takes it as the owner at a shell ([security.md](../specs/security.md#local-socket)), exactly as for an SSH login.

### Security

The console already launches Claude Code with `bypassPermissions` and Codex with `--dangerously-bypass-approvals-and-sandbox`, with any prompt, in any directory, as the owner, on every enrolled machine. Whoever holds an owner session can already run any command there. A terminal grants no new power; it removes a detour through an agent. What does change, and the answers:

| Concern | Answer |
|---|---|
| An agent reaching a shell | Terminals have owner routes only; nothing an agent can call names one (above) |
| Audit | Opening and closing are events with the owner as actor. Keystrokes and output are not recorded, as for attaching to a session today ([security.md](../specs/security.md#secrets-in-data)) |
| Cross-site use | The owner routes' gates apply: the identity, the session cookie, and the Origin check on the `POST`s and the WebSocket upgrade; local mode adds its Host check |
| Local mode | The console and `labd` run on the same machine, so a terminal is a shell on it, as the same user the agents already run as. Nothing reachable from an agent's shell creates an owner session ([proposal 0001](./0001-portable-deployments.md#threat-model)), so no agent opens a terminal there either |
| Forgotten shells | The idle rule closes a detached terminal after 24 hours, and at most 4 exist per machine |

### Data, events and cost

```sql
CREATE TABLE terminals (
  id                 TEXT    PRIMARY KEY,                       -- ULID
  machine_id         TEXT    NOT NULL REFERENCES machines (id),
  state              TEXT    NOT NULL CHECK (state IN ('pending', 'open', 'closed')),
  cwd                TEXT,                                      -- asked for; NULL is the home directory
  shell              TEXT,                                      -- reported by labd
  tmux_target        TEXT,                                      -- term-<id>:<window_id>.<pane_id>
  pid                INT,
  process_started_at BIGINT,
  requested_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, opened_at BIGINT,
  close_requested_at BIGINT, closed_at BIGINT,
  close_reason       TEXT    CHECK (close_reason IN ('closed', 'exited', 'idle', 'open_failed', 'open_expired',
                                                     'process_gone', 'machine_revoked')),
  stray              BOOLEAN NOT NULL DEFAULT false,            -- opened after the console closed it
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL
);
CREATE INDEX terminals_machine_live ON terminals (machine_id) WHERE state <> 'closed' OR stray;
CREATE INDEX terminals_closed       ON terminals (closed_at) WHERE state = 'closed';
```

Events, with the new subject kind `terminal`, each with `terminal_id`: `terminal.open_requested` (owner: `machine_id`, `cwd`), `terminal.opened` (labd: `pid`, `process_started_at`, `tmux_target`, `shell`, `cwd`), `terminal.open_failed` (labd, or system for `open_expired`: `code`, `detail`), `terminal.close_requested` (owner), `terminal.closed` (labd, owner for a pending one, or system for `machine_revoked`: `reason`). Migration `0013_terminals.sql` creates the table and widens the events' subject kinds once for `terminal`, `schedule` and `request`, in one statement: the check reads `events` once, and the console applies its migrations before it serves, so no write waits on the lock ([data-model.md](../specs/data-model.md#migrations)).

| Operation | Database cost |
|---|---|
| Open | One insert, one event, one `desired_rev` bump |
| Opened, failed, closed | One update and one event each |
| Desired snapshot | One read of `terminals_machine_live` for the machine, only when the revision changes |
| Pending expiry | One read of the pending terminals at start; then timers in memory, and a write only when a terminal expired |
| Attach, pane, idle check | None: relays live in memory, and `labd` decides idleness from tmux |
| Revocation | The existing revoke transaction closes the machine's terminals |

Retention: closed terminals 30 days after `closed_at`.

### UI

The machine page gets a **Terminals** panel: each terminal that is not closed (its directory, when it opened, whether a browser is attached), with Open (the terminal page) and Close (which asks to confirm), and a **New terminal** button with an optional directory. The button is off, with the reason, while the machine is unreachable, its `labd` offers no terminals, or it has 4. The terminal page is the existing one, titled `<machine> · shell`, with no observed-session confirmation; when the shell exits it says "The shell exited." with a button that opens a new terminal on the same machine.

### Tests

- `labd`, with real tmux on a disposable socket and a fake login shell in the test's directory: open, the duplicate after a crash, `cwd_missing`, `shell_missing`, `open_expired`, close, the shell exiting (`exited`), the server killed (`process_gone`), the idle rule with a fake clock and a detached client, and that an agent process started in a terminal's pane is discovered as observed and the shell is not.
- Console: the routes and their refusals, the limit of 4, the feature check, the expiry timer, a stray terminal closed after `terminal.opened`, revocation, that no session route or count sees a terminal, and that no machine route accepts a terminal ID.
- Integration (`internal/integration`): open a terminal, attach over the relay, type `echo` and read it back, resize, read-only, close.
- UI: `node --test web/app` covers the panel's states.

## Typed launch options

**Decided:** a launch's command line is fixed today, so a coordinator cannot give Codex an extra directory or a project-root setting. Two typed fields are added to every launch: `POST /v1/launches`, `lab_launch`, `lab launch`, the owner's launch form, a schedule's `launch` action, and the coordinator start and restart route. No free-form arguments, ever: they would let a coordinator pass `--dangerously-skip-permissions` or a sandbox override and get around the project's permission mode.

| Field | Shape | Command line |
|---|---|---|
| `add_dirs` | 1 to 8 absolute paths on the machine, each with the rules of a launch's `directory` (at most 1024 bytes, no control character, no `.` or `..`, no trailing slash) | `--add-dir` to Claude Code (one flag, every path, right after the CLI's path) and to Codex (one flag per path) |
| `codex_config` | An object of allowlisted keys with typed values; Codex only (`400 invalid` for Claude Code) | `-c <key>=<value>` per key, the value written as TOML by `labd` |

**What was checked**, on Linux on December 20, 2026, with `--help`: Claude Code 2.1.353 has `--add-dir <directories...>`, which takes several values, so `labd` puts it before `--session-id` and the list never swallows the prompt. Codex 0.172.0 (the CLI `labd` launched there, through mise) and 0.179.0 (the newest app-server release there) both have `--add-dir <DIR>`, described as "Additional directories that should be writable alongside the primary workspace", and `-c, --config <key=value>`, whose value is parsed as TOML; `codex resume` takes both. The project-root setting is the top-level key `project_root_markers`, whose default in the 0.179.0 binary is `[".git"]`; 0.172.0 knows the same key.

**The allowlist** starts with one key, `project_root_markers` (1 to 16 marker names of `A-Z a-z 0-9 . _ + -`). Every other key is refused, and whole groups never join it: sandboxing, approvals and permissions (`sandbox_mode`, `approval_policy`, `permissions`, `projects`), the model provider and its endpoints, MCP servers, tools, hooks and plugins, shell and environment (`shell_environment_policy`), instructions, and profiles, each because it would undo the permission mode, send prompts or credentials elsewhere, run programs the owner did not set up, or bundle any of these ([terminal.md](../specs/terminal.md#launch-options) lists the keys and the reasons).

**Where paths may point.** Codex's `--add-dir` makes a directory writable inside its sandbox, so `add_dirs: ["/"]` would undo `workspace-write`. Two rules close that:

- No launch may name `/`, the home directory itself, or anything inside `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube`, `~/.docker`, `~/.claude`, `~/.codex`, `~/.config`, `~/.local/state/labd`, `~/.local/share/lab-console`, `~/.local/share/keyrings` or `~/Library/Keychains` (`403 forbidden`), compared ignoring case on macOS.
- A coordinator may name only paths held by a checkout of one of its project's repositories on the target machine (the path, or a directory below it, by the rule that gives a directory launch its repository), or inside the project's directory below the worktree root the console computes for the machine (today `<home>/development/.worktrees/<project>/`; the rule names the console's root, not that path). The owner's own launches (the form, the route, schedules, a coordinator the owner starts) may name any other path.

**Trust.** Since v0.2.27 `labd` trusts a Codex launch's working directory for that one process (`-c 'projects={"<dir>"={trust_level="trusted"}}'`), so Codex does not stop at "Trust this folder?". The `add_dirs` get no such argument: Codex asks about the working directory only, trust also makes Codex read a project's own configuration, and a launch gets no wider trust than its working directory needs. `projects` stays refused in `codex_config`, so no launch trusts another directory ([terminal.md](../specs/terminal.md#launch-command)).

`labd` checks again at launch, after resolving symbolic links, and fails a missing directory with `add_dir_missing` and a refused real path with `add_dir_refused`, before any tmux session exists; it then passes the real path it checked to the CLI, which closes the race of a symbolic link changed in between. Neither failure is retried for a coordinator. A `labd` applies the options only when it names the feature `launch_options` at session open, and the console refuses a launch with options to one that does not (`409 launch_options_unsupported`).

**Validation, storage and display.**

- **Validation.** One function in `internal/protocol` checks the shapes and the allowlist in `lab`, in `labd`'s socket and in the console. The console adds the provider check, the home-based refusals and a coordinator's scope.
- **Storage.** The options are fields of the launch item, stored with the session (`sessions.launch_spec`), so a relaunch and a coordinator's restart keep them. The start and relaunch routes replace them when named. The session JSON shows them as `launch_options`.
- **Events.** `session.launch_requested` records the paths and the `codex_config` keys, with each value the allowlist marks as recorded (all of them today). Prompts are recorded only by their size, as before.
- **UI.** The launch form, the coordinator and relaunch dialogs and a schedule's Launch tab get a closed "Options" section: Extra directories, and Project root markers while the provider is Codex. The session page and the approval card show the options, so the owner sees every directory a coordinator asks for before approving.

No migration is needed: the options live in the launch item's JSON.

**Tests.**

- `internal/protocol` table tests of the shapes, the allowlist, the TOML rendering (`["a","b"]`) and the refused keys, dotted ones included.
- `lab` and `lab mcp` refuse bad options before sending, and `labd`'s socket refuses them before forwarding.
- Console: the provider check, the home refusals (on macOS ignoring case, `~/.SSH` included), a coordinator's scope (a sibling repository's checkout passes, `/tmp` is refused), an approval carries the options, a relaunch and a restart keep or replace them, and a launch with options to a `labd` without the `launch_options` feature is refused `409 launch_options_unsupported`.
- `labd` with real tmux and the fake CLI of `internal/daemon/terminal/testdata`, which records its arguments: Claude Code gets one `--add-dir` with every path, before `--session-id`; Codex gets `--add-dir` per path and `-c` per key, before `resume` for a resume launch; a missing directory and a symbolic link into `~/.ssh` fail before tmux.
- A release check with the real CLIs on one machine: a Claude Code launch with two `add_dirs` and a prompt starts with the prompt as its prompt, and a Codex launch with `project_root_markers` starts a thread.

## Session resume

**Decided (owner, December 21, 2026):** a conversation can be continued, not only restarted, in four ways. The owner's relaunch route already resumes an ended managed lane (`POST /v1/sessions/{lane_id}/relaunch` with `resume`); this part gives the same to a coordinator for its own workers, to the console's restart of a coordinator, to an ended observed session, and to schedules.

| Part | Release | Who | What |
|---|---|---|---|
| [Coordinator relaunch](#coordinator-relaunch) | A2 | A coordinator | `lab_relaunch` (and `lab relaunch`) restarts one of its own ended workers as the next generation, resuming its conversation or not, with every check of `lab_launch` |
| [Coordinator restarts that resume](#coordinator-restarts-that-resume) | A2 | The console | A project setting, `coordinator_restart_resume`, makes the automatic restart of a coordinator the console launched resume its last conversation, with a fresh start as the fallback |
| [Resume here](#resume-here) | A2 | The owner, in the browser | An ended observed session with a provider session ID and a known directory continues as a new managed lane on its machine, in its directory, linked to the observed one |
| [A `resume` schedule action](#a-resume-schedule-action) | A3 | A schedule | Relaunches a named ended managed lane with its conversation resumed, under the gates of every schedule action |

### What resuming means

These rules hold for every part:

- **The flags.** A resume launch is a launch whose item has `resume_provider_session_id`: `labd` passes `claude --resume <id>` (with no `--session-id`) or `codex --no-daemon [flags] resume <id>`, as today ([terminal.md](../specs/terminal.md#launch-command)). The provider session ID is the ended generation's `provider_session_id`; without one there is nothing to resume, and the request is refused (`400 invalid`), except where a fallback is specified.
- **No prompt by default.** A resumed conversation already holds its task. A resume sends the prompt the request gives, and nothing when it gives none. This changes the owner's relaunch route, which until now repeated the last opening prompt for a resume too, so a resumed worker was told its whole task again; a relaunch without `resume` still repeats it. The one exception is the console's own restart of a coordinator, which sends a short fixed notice ([below](#coordinator-restarts-that-resume)).
- **One writer per conversation.** Two processes must never write one transcript or rollout. The console refuses a resume while a live session of the same provider holds the same provider session ID (`409 conversation_in_use`, naming that session's handle; one lookup on `sessions_provider_id`), and `labd` checks again at launch, before it creates the tmux session: a live session in its discovery snapshot with the same provider and provider session ID fails the launch with `conversation_in_use`. `labd`'s check covers what the console cannot see, such as a process the owner resumed by hand on a machine that was offline.
- **The generation.** A resume of an ended lane starts generation `n + 1` with the start reason `resume`, as today. A new lane that resumes a conversation (Resume here) starts generation 1 with the start reason `resume`, not `initial`.
- **Usage.** A resumed generation reads the same transcript or rollout, so its `usage.session` counters are the conversation's, as for an owner's resume today. The rollups, keyed by provider session ID, count each token once, and "Today" counts deltas ([metrics.md](../specs/metrics.md)).

### Coordinator relaunch

`lab_relaunch {lane_id, resume?, prompt?, launch_id?, expires_in_ms?}` (and `lab relaunch [--json] [--resume] [--launch-id <id>] <lane-id|handle> [<prompt>...]`) starts the next generation of an ended managed worker the calling coordinator launched, on the lane's machine, with its project, repository, provider, role, mode, directory or worktree and branch, model, permission mode and launch options, as `POST /v1/sessions/{lane_id}/relaunch` does for the owner. `lane_id` takes a handle. `resume` (default false) resumes the conversation; `prompt` (at most 256 KiB) is the opening prompt (with `resume`, none when absent; without it, the last opening prompt when absent). The launch options carry over and the tool takes none: a coordinator that wants other options launches a new worker.

It reaches `labd`'s socket at `POST /v1/relaunch`, which forwards it to `POST /v1/machines/{id}/relaunches` (`{"epoch", "from", "lane_id", "resume", "prompt", "launch_id", "expires_in_ms"}`). The answer is that of `lab_launch`: `201` (launched), `200` (a repeat of the same `launch_id`) or `202` (waiting for the owner), with `{"status", "launch_id", "lane_id", "handle", "approval_id", "generation", "state", "expires_at", "created"}`.

**Checks, in this order:**

1. **Shape** (`lab`, `labd`'s socket and the console): a lane, `resume` a boolean, the prompt's size: `400 invalid`.
2. **The caller** is a live coordinator: `403 forbidden` otherwise. The owner at a shell is refused too (`403 forbidden`, with a message to relaunch from the session's page), as for `lab command`: `labd` takes a caller that an agent can fake for the owner (decision A13), and resuming the owner's lanes from a shell would hand such an agent any conversation the console ever launched.
3. **Autonomy and switches:** the project is not at `manual` (`403 forbidden`); not paused, and hands-off is off (`409 paused`).
4. **The target** exists (`404 not_found`), is managed (an observed lane is `403 forbidden`), of the caller's project, of role `worker`, and was launched by this coordinator: its `coordinator_lane_id` is the caller's lane (`403 forbidden` for a lane the owner, a schedule or another coordinator launched). A lane that is not ended is `400 invalid` ("the session is still live: stop it first"), as on the owner's route.
5. **Resume:** with `resume`, the last generation has a provider session ID (`400 invalid`), and no live session holds it (`409 conversation_in_use`).
6. **Launch options:** the carried `add_dirs` are checked again against a coordinator's scope as the registry is now (`403 forbidden`, naming the path; the coordinator launches a new worker instead), and a lane with options needs a `labd` with the `launch_options` feature (`409 launch_options_unsupported`).
7. **Limits**, every step of a `lab_launch` ([coordinators.md](../specs/coordinators.md#how-the-console-applies-this)), on the lane's machine: the project's allowed machines, the machine's policy (`allow_workers`, reachable, capacity, memory pressure, the memory floor, the machine's cap), `max_workers`, `launches_per_hour` and the subscription ceiling: `429 limit_reached`.
8. **Autonomy level:** at `supervised` the relaunch becomes an approval (kind `relaunch`) and an inbox message, and the tool answers `202 awaiting_approval`; at `autonomous` it relaunches at once, as the coordinator (`session.launch_requested` with the session as actor).

**Launches per hour now count relaunches.** `launches_per_hour` counted the project's managed workers *created* in the last hour, and a relaunch creates no session, so a coordinator could relaunch past it. From A2 the count is the generations of the project's managed workers that a launch or a relaunch started in the last hour (`session_generations.start_reason` `initial`, `resume` or `relaunch`; `clear` is the same process and does not count), through a new partial index on `session_generations (started_at)`. A schedule's `launch` and `resume`, the owner's launches and relaunches and a coordinator's count alike.

**Approvals of a relaunch.** `approvals.kind` gains `relaunch`. Its `launch_id` becomes the new generation's launch ID, `request` is `{"kind": "relaunch", "lane_id", "handle", "generation" (the ended one), "resume", "prompt", "machine_id", "machine_name", "project_id", "coordinator_lane_id", "launch_options"}`, and `resulting_lane_id` is the lane. Approving checks the switches and the limits again, as for a launch, and also that the lane is still ended at that generation: a lane the owner relaunched or that is live in between cancels the approval (`approval.canceled` with `lane_changed`) and the approve answers `409 approval_closed`. The approval card and the inbox message say "Relaunch `<handle>` as generation `<n + 1>`", whether it resumes, the prompt's size and the launch options.

### Coordinator restarts that resume

A project setting, `coordinator_restart_resume` (boolean, default false; `projects.coordinator_restart_resume`, changed with `PATCH /v1/projects/{project}`, labelled "Resume the coordinator's conversation when the console restarts it"), decides what the console's automatic restart of a coordinator it launched does ([coordinators.md](../specs/coordinators.md#how-the-console-applies-this), Restart):

- **False:** as today, a fresh start with the project's `coordinator_prompt`, else the last generation's opening prompt.
- **True:** the restart resumes the last generation's conversation (start reason `resume`) and sends the resume notice below instead of the opening prompt, unless one of these holds, in this order, and then it starts fresh as with false, and records why in `session.launch_requested`'s `resume_skipped`:
  1. `no_provider_session`: the last generation has no provider session ID.
  2. `resume_failed`: the last generation was itself a resume and ended with `launch_failed` (any code, `conversation_in_use` and `exited_at_start` included), so a conversation that cannot be resumed is not tried again and again.
  3. `context_high`: the last generation's context use was at or above 80%. The value is the `context_pct` of the newest `session_usage` row of that lane and generation, which is what `labd`'s last `usage.session` reported (it reports one more when a generation ends), the same number the session's page showed. An unknown context use (no row, or a null `context_pct`) does not block a resume. The threshold is a constant of the coordinators module (`resumeContextMaxPct = 80`), not a setting: a conversation that full would compact at once, and a fresh coordinator reads the brief and its tools again.

The restart limit (3 an hour) counts resumed restarts as it counts the others, and every other restart rule (paused, hands-off, the causes a restart cannot fix, the owner's stop) is unchanged.

**The resume notice** is built by the console, not written by the owner: `The console restarted you as generation <n> of this session, resuming your conversation, after the previous one ended (<end reason>). Check your workers with lab_sessions and your messages, then go on where you left off.` Without it a resumed coordinator would sit at its prompt until a message came.

**The owner's restart chooses explicitly.** `POST /v1/projects/{project}/coordinator` takes `"resume": true|false` (absent is false: the owner's button never inherits the setting silently). With `true` the console restarts the ended coordinator lane in `coordinator_lane_id` that it launched, on its machine and with its provider even when the project's settings now name others (a conversation lives on its machine), with no context check: the owner chose. Refusals: no such lane (`400 invalid`), no provider session ID (`400 invalid`), a live holder of the conversation (`409 conversation_in_use`). `prompt` absent sends the resume notice; empty sends nothing. The restart dialog has "Resume the last conversation", ticked when the project's setting is on and a resume is possible, off with the reason when it is not ("no provider session ID", "the last resume failed"), and the context use of the last generation beside it; ticking it puts the resume notice in the prompt field, to edit.

A schedule's `coordinator` action starts fresh, as before; a schedule resumes with the `resume` action.

### Resume here

The owner continues an ended observed session, such as a Claude Code conversation started by hand in a terminal, as a managed session the console can attach to, stop, relaunch and message: `POST /v1/sessions/{lane_id}/resume-here`, an owner route, from the browser only. No `lab` command, MCP tool or daemon route offers it: it would let an agent that passes for the owner at a shell take over any conversation the owner ever had on an enrolled machine.

It is a **new lane** with `resumed_from_lane_id` set to the observed lane, never a new generation of the observed lane: an observed lane is the console's record of a process it did not start, `ended` is final ([data-model.md](../specs/data-model.md#sessions-and-generations)), and the two have different kinds, launches and handles. The new lane is a directory launch (`mode` `directory`) on the observed session's machine, in its `cwd`, with its provider, `resume_provider_session_id` set to its `provider_session_id`, start reason `resume` for generation 1 (as every directory launch that names no repository, its item takes the home repository, and the session shows the repository whose checkout holds the directory), and role `driven`: it is the owner's own conversation, so no coordinator may stop, type into, read or relaunch it, it counts toward no worker limit, and `worker_prompt` is not put before its prompt.

Body (each optional): `project` (default the observed session's; required when it has none, `400 invalid`), `name` (default the observed session's title when it is a valid name, else the handle), `prompt` (none by default), `model` (the CLI's default, which keeps the conversation's model, by default), `permission_mode` (the project's default for the provider by default), `add_dirs` and `codex_config` (the owner's path rules), `launch_id` and `expires_in_ms`. Answer: `201 {"lane_id", "handle", "launch_id", "machine_id", "state": "pending", "generation": 1, "expires_at", "resumed_from_lane_id", "created": true}`, and `200` with `created: false` for a repeat of the same `launch_id`.

**Checks, in this order:** the owner's session and the Origin (the route rules); the body's shape (`400 invalid`); the lane exists (`404 not_found`); it is observed (a managed lane is `400 invalid`, with a message to relaunch it); it has ended (`409 session_alive`, "the session is still running: end it before resuming it here"), and not as `dormant` (`409 session_alive`: a dormant Codex thread's app-server daemon still runs and could take the thread up again); it has a provider session ID and a `cwd` (`400 invalid`); no live session holds the conversation (`409 conversation_in_use`); the machine is not revoked (`404 not_found`); the project exists and is not archived (`404 not_found`); the launch options pass (`403 forbidden`, `409 launch_options_unsupported`). Pause, hands-off, limits and autonomy are not checked: it is the owner's own launch, as on the launch route. A machine that is unreachable is no refusal; the launch waits in desired state until it expires, and `labd`'s own `conversation_in_use` check runs when it applies it. A directory that is gone fails the launch with `checkout_missing`, as any directory launch.

**UI.** An ended observed session with a provider session ID and a directory shows **Resume here** on its page, off with the reason when it ended `dormant`. The dialog shows the machine and the directory (read only) and has the project, the name, the model, the permission mode, the prompt and the Options section; a refusal shows the console's message. The new lane's page shows "Resumed from `<handle>`", a link to the observed lane, under its title, and its card a "resumed" mark; the observed lane's page shows "Resumed here as `<handle>`" for each lane resumed from it, newest first. The session JSON carries `resumed_from_lane_id` everywhere, and `GET /v1/sessions/{lane_id}` adds `resumed_from_handle` and `resumed_as` (`[{"lane_id", "handle", "created_at"}]`, through the index `sessions_resumed_from`).

Releasing an adopted coordinator gives a lane resumed from an observed session the role `driven` back, not `worker`.

### A `resume` schedule action

Release A3 adds a fourth schedule action, `resume`: `{"kind": "resume", "lane", "prompt"?, "if_running": "skip"|"send"}`. When the schedule is stored, `lane` (a handle, `lane:<id>` or a lane ID) is resolved and stored as `lane_id`, with the handle kept for display, as `send` does; the lane must be a managed one (`404 not_found`, an observed lane `400 invalid`), and a coordinator lane only the one its project names in `coordinator_lane_id` as launched by the console (`400 invalid`). `if_running` `send` needs a prompt of at most 64 KiB, as for `coordinator`.

A run checks the gates of every action ([schedules.md](../specs/schedules.md#gates)) with the lane's project: hands-off (`hands_off`), the project paused (`paused`); then the lane: gone (`failed`, `not_found`), live (`if_running`: `skip` is `skipped`, `lane_running`; `send` sends the prompt to the lane as the owner's message and the run is `done`); then for a worker the project limits of a `launch` (`limit_reached`), and for a coordinator the autonomy level (`manual` fails the run, `invalid`). It then relaunches the lane in the firing's transaction through the terminal module's relaunch in a form that takes the transaction (`RelaunchTx`) — for the project's coordinator through `StartTx` with `resume`, so it stays the coordinator — with `resume` set, the action's prompt (none when absent), the lane's launch options, the actor `system` and `schedule_id` in `session.launch_requested`. No context check runs: the owner named the lane and chose to resume it. The action's own refusals fail the run (`invalid` for no provider session ID, `conversation_in_use`, `launch_options_unsupported`). Archiving the lane's project and revoking its machine pause the schedule, and so does retention deleting the lane, each with `schedule.paused` by the system.

### Resume data, events and cost

Migration `0014_session_resume.sql` (A2):

```sql
ALTER TABLE projects ADD COLUMN coordinator_restart_resume BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE sessions ADD COLUMN resumed_from_lane_id TEXT REFERENCES sessions (lane_id) ON DELETE SET NULL;
CREATE INDEX sessions_resumed_from ON sessions (resumed_from_lane_id) WHERE resumed_from_lane_id IS NOT NULL;
CREATE INDEX session_generations_started ON session_generations (started_at)
  WHERE start_reason IN ('initial', 'resume', 'relaunch');
ALTER TABLE approvals DROP CONSTRAINT approvals_kind_check,
  ADD CONSTRAINT approvals_kind_check CHECK (kind IN ('launch', 'relaunch'));
```

`sessions` and `session_generations` are small next to `events` (a row per session and per generation, kept 400 days), so the two indexes are built in the migration's transaction; `approvals` is tiny. The owner requests' migration is `0015`, and the schedules' `0016_schedules.sql`.

| Event | Change |
|---|---|
| `session.launch_requested` | Gains `generation`, `start_reason` (`initial`, `resume`, `relaunch`), `resumed_from_lane_id` (Resume here) and `resume_skipped` (`no_provider_session`, `resume_failed`, `context_high` with `context_pct`) when a coordinator restart meant to resume and started fresh |
| `session.launch_failed` | The new code `conversation_in_use` (`labd`'s check) |
| `approval.requested` | Gains `kind`, and for a relaunch `lane_id`, `generation` and `resume` |
| `approval.canceled` | The reason `lane_changed` |
| `project.updated` | Names `coordinator_restart_resume` when it changes |
| `schedule.fired` | `action` `resume`, and the reason `lane_running` |

| Operation | Database cost |
|---|---|
| `lab_relaunch` | The reads of `lab_launch` (the caller, the project, the limits; `launches_per_hour` now one count on `session_generations_started` joined to `sessions` by key), one read of the lane by key, one lookup on `sessions_provider_id` with `resume`; then the relaunch's transaction (the session update, one generation insert, one event, one `desired_rev` bump), or an approval, its inbox message and its event |
| A coordinator restart with the setting on | Once per ended generation, not per tick: one read of the newest `session_usage` row of the lane and generation by its key, and one lookup on `sessions_provider_id`; the start reason and end of the last generation are already read for the restart rule |
| Resume here | One read of the lane, one lookup on `sessions_provider_id`, then a launch's transaction (the session insert with its handle counter, one generation, one event, one `desired_rev` bump) |
| A session's page | One more lookup on `sessions_resumed_from` for `resumed_as`, and the handle of `resumed_from_lane_id` by key; the session lists read nothing more |
| A `resume` run | The firing's transaction and the relaunch's writes, as for `launch` |
| `labd`'s `conversation_in_use` check | None: it reads its own discovery snapshot in memory |

### Resume tests

- Store: `launches_per_hour` counts relaunches and resumes and not `/clear`; the partial index is used (an `EXPLAIN` test); `resumed_from_lane_id` set and cleared by retention; the approval kind `relaunch` decided into the lane's next generation.
- Console, `lab_relaunch`: every check in its order and its code; a lane of another coordinator, of the owner and of a schedule refused; resume without a provider session ID; `conversation_in_use`; a carried `add_dirs` now outside the scope; each limit; supervised makes an approval that the owner approves (the next generation runs with the request's resume and prompt) and one that a relaunch in between cancels; idempotent on `launch_id`; the owner at a shell refused.
- Console, restarts: with the setting off, a fresh start as today; on, a resume with the notice; each fallback (`no_provider_session`, `resume_failed`, `context_high` at exactly 80.00, a null context use resumes) recorded in `resume_skipped`; the 3-an-hour limit counts resumes; the owner's `resume` true on a lane whose settings changed provider or machine restarts the same lane.
- Console, Resume here: each check in its order (a managed lane, a live one, `dormant`, no ID, no `cwd`, a live holder, no project); the new lane's kind, role `driven`, directory mode, `resume_provider_session_id`, generation 1 `resume`, its handle, `resumed_from_lane_id` and `resumed_as`; a coordinator's `lab_stop`, `lab_command`, `lab_screen`, `lab_answer` and `lab_relaunch` refuse it; no daemon route or `lab` command reaches it.
- `labd` with real tmux and the fake CLI of `internal/daemon/terminal/testdata`: a resume launch's arguments for each provider with and without a prompt; `conversation_in_use` from a live fake session with the same provider session ID, before tmux.
- Owner relaunch: `resume` without `prompt` sends no prompt; without `resume` it repeats the last one.
- Schedules (A3): the `resume` action stored by handle and resolved; each gate; `if_running` `skip` and `send`; a coordinator lane through `StartTx`; the pauses by archive, revoke and retention.
- UI: `node --test web/app` covers the restart dialog's resume box and its reasons, the Resume here button and dialog, and the links both ways.

## Owner requests

**Decided (owner, December 21, 2026):** anything that needs the owner's input appears on the Approvals page, and the owner answers it there with a click: a design decision, a board approval, a check on a physical device. A worker can ask for a decision its coordinator cannot make. **Added the same day:** requests and messages carry images, PDFs, markdown and HTML artifacts through the console's own attachments, so nothing depends on a provider; the Approvals page shows them inline; an HTML artifact never runs with the console's origin; links in a request's detail are rendered safely; and `lab_ask` snapshots the files it names.

The full rules are in the new spec [owner-requests.md](../specs/owner-requests.md); the attachment types, the shared path check and the HTML sandbox are in [messaging.md](../specs/messaging.md#attachments). The design in brief:

### Asking and answering

| Tool | `lab` | Who |
|---|---|---|
| `lab_ask {question, options, detail?, kind, expires_in?, files?}` | `lab ask --kind <kind> --option <label>... [--detail <text> \| --detail-file <file>] [--file <path>]... [--expires-in <d>] <question>` | Any session with a lane |
| `lab_answer_request {request_id, option, comment?}` | `lab request answer [--comment <text>] <id> <option>` | The coordinator the request went to |
| `lab_escalate {request_id, note?}` | `lab request escalate [--note <text>] <id>` | The coordinator the request went to |
| `lab_cancel_request {request_id}` | `lab request cancel <id>` | The asker |

- **The request.** A question (at most 500 bytes, one line), 2 to 6 option labels (at most 64 bytes each, distinct ignoring case), an optional markdown detail (at most 6,000 bytes), a `kind` (`decision`, `approval` or `check`: the card's label and a filter, nothing else), an expiry (24 hours by default, 1 minute to 7 days), and up to 5 files. `lab` makes the request's ID, so a retry asks once. The answer is one option, matched exactly or ignoring case, with an optional comment.
- **Routing.** A worker that a coordinator launched asks its project's live coordinator, when one can receive messages: the request arrives as an instruction message whose body starts `[request <id>]`, and only that coordinator may answer or escalate it. Everyone else asks the owner directly: a coordinator, a worker the owner or a schedule launched, a `driven` session, an observed one with or without a project.
- **The answer** is a message to the asker in the request's thread (the thread's ID is the request's), whose first line is `[answer <request_id>] <option>`, from the coordinator's lane or the owner. When the owner answers a request that went through a coordinator, the coordinator gets a copy. Expiry sends `[expired <id>]` to the asker; an escalation sends `[escalated <id>]`; a cancel sends `[canceled <id>]` to a coordinator that holds it. The states are `at_coordinator`, `at_owner`, then `answered`, `expired` or `canceled`.
- **The console escalates by itself** a request whose coordinator can no longer answer: a generation of its lane ended, the project's coordinator changed, or the request's message was refused. The asker's lane ending cancels its open requests; a new generation of the asker keeps them.
- **Limits.** Per lane: 3 open requests and 10 an hour (`429 limit_reached`), counted in one query when it asks, with one owner notice per lane per hour. Kill switches cancel no request; the messages a request makes are held as any message of a paused project.

### On the Approvals page

Requests at the owner are listed above the launch approvals, oldest first, with a closed "Waiting on coordinators" section below. A card shows the kind, the question, the detail as safe markdown, the files inline, who asked (handle, role, provider, machine, a link), the project or "No project", the coordinator's note or the console's reason for an escalated request, when it was asked and when it expires, one button per option of equal weight, and a comment box. One click answers. The owner may also answer a request still at a coordinator, in its place. The card shows the asker's provider as its label and the project as its chip, in the project's colour, as the session lists do; a handle has no colour of its own. The badge of Approvals and of the More tab adds the requests at the owner to the pending approvals. The inbox shows a request's message with a link to its card, and counts it as awaiting.

**A request is not its inbox message.** The inbox's mark answered, dismiss and answer together (Lab Console v0.2.27) close messages, not requests. While a request is open, a mark skips its inbox message and an answer together refuses it, as both treat a pending approval's request; once the request is answered, expires or is canceled, the console moves the message to `replied` with the outcome. Only an option chosen on the Approvals page, or by the coordinator, answers a request ([messaging.md](../specs/messaging.md#owner-inbox)).

**Phone notifications:** none exists today. The console sends no push, and the installed app's service worker caches the UI's files only, so a request reaches a phone as the badge while the app is open. Pushing is still [messaging.md](../specs/messaging.md#open-questions)'s open question; a request reaching the owner becomes one of its triggers when it is settled.

### Files and artifacts

- **Types.** Attachments of messages and requests gain `text/markdown` and `text/html`, besides the images, plain text and PDF of today. Both are text, so a sniffed `text/plain` with a name ending in `.md`/`.markdown` or `.html`/`.htm` takes that type; content that sniffs as HTML is HTML whatever its name. The owner uploads through `POST /v1/attachments`, and `labd` through the machine's attachment route, as for a send.
- **`files` on `lab_ask`.** At most 5 files, 10 MiB each and 25 MiB together. A relative path is read against the asking session's working directory as discovery reports it, not `lab`'s. `labd` resolves symbolic links, checks the given and the real path, opens the real path with `O_NOFOLLOW` and requires the device and inode it checked, reads the bytes once, and uploads them: a snapshot, so the owner sees exactly what was asked about. The request keeps its files until 7 days after its `expires_at`.
- **The path check** is one function for sends and asks: every directory a launch's `add_dirs` may never name, and every secret-looking name (`.env*`, `*.key`, `*.pem`, `auth.json`, `.credentials.json`, `id_*`), on the given and the real path. Sends used a shorter list before, so this is a change, named in the [upgrade notes](../specs/deployment.md#what-owner-requests-change).
- **Inline.** An image as a picture, markdown rendered, plain text as its first 200 lines, HTML in a sandboxed frame, and a PDF as a row with Open: Chrome renders no PDF under a sandboxing policy, and lifting the policy or bundling a renderer is not worth it now.
- **HTML never runs with the console's origin.** `GET /v1/attachments/{id}/artifact` serves `text/html` only, with `Content-Security-Policy: sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' data: blob:; style-src 'unsafe-inline' data: blob:; img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'none'; frame-src 'none'; worker-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'`, `nosniff`, `Cross-Origin-Resource-Policy: same-origin`, `Referrer-Policy: no-referrer` and a closed `Permissions-Policy`. The UI frames it as `<iframe sandbox="allow-scripts">`, and its own policy gains `frame-src 'self'`. Without `allow-same-origin` the document has an opaque origin, in the frame and in a tab of its own: no cookie, no storage, no other document. The fetch directives close the network entirely, the console included, so a prototype runs its scripts but must be self-contained. Behind both stand `SameSite=Strict`, the Origin check and the absence of CORS headers. The existing `GET /v1/attachments/{id}` keeps serving HTML as a download.
- **Links in the detail** (and in markdown files) are built as elements from text, never `innerHTML`: only absolute `https:` and `http:` URLs become links, opening in a new tab with `rel="noopener noreferrer"` and the host shown after the text; raw HTML, images and other schemes stay text.

### Security

| Concern | Answer |
|---|---|
| Who asks | A session with a lane only; the owner at a shell is refused (`403`), and a session without a lane waits |
| Flooding the owner | 3 open requests and 10 an hour per lane, one owner notice an hour per lane at the limit |
| Who answers | The request's coordinator, for its own workers' requests only; the owner in the browser. The owner at a shell is refused on every request route (`403`, "answer requests on the console's Approvals page"), by decision A13's reasoning: `labd` takes a caller with a terminal and no session above it for the owner, an agent can fake that, and an answer is the owner's decision |
| What the owner reads | Question, options and detail are redacted as a message's body; the detail is markdown rendered from text nodes; events record sizes, never text, file names or paths |
| What an agent sends | Files pass the shared path check, on the real path, and are snapshots |
| What an agent built | HTML runs with an opaque origin, no network and no forms, by header and by frame; a browser test proves it cannot read the cookie or call the API |

### Data, events and cost

Migration `0015_owner_requests.sql` creates `owner_requests` (one row per request; [owner-requests.md](../specs/owner-requests.md#data)), adds `messages.request_id` and `attachments.request_id`, and widens `attachments.media_type`; `0013` widens the events' subject kinds for `request` with `terminal` and `schedule`. Events: `request.created`, `request.escalated`, `request.answered`, `request.expired`, `request.canceled`.

**Why a table of its own, not `approvals` with a kind.** An approval is a launch waiting to happen: its `launch_id` is required and unique, approving creates a session, and a pause, `manual` and hands-off cancel it. A request makes no launch, goes to a coordinator first, has its own options and must outlive every switch. In `approvals` it would make `launch_id` nullable and add states, an answer and an escalation that every approval path, and every cancellation by a switch, would have to skip. A new table is new columns read by one module, and `approvals` does not change: cheaper to build and clearer to read.

| Operation | Database cost |
|---|---|
| Ask | One count on `owner_requests_asker`; with files, one attachment row per file at upload; one transaction: the request, the files claimed and copied, its message, one event |
| Answer, escalate, cancel | One read by key; one transaction: one update, at most three messages and the settling of earlier ones, one event |
| Expiry | One read of `owner_requests_open` at start; then a min-heap and one timer in memory (at most 60 seconds a sleep, no query while waiting), and a write only when a request expires |
| A coordinator's generation ends or changes, the asker's lane ends | One conditional update in the transaction that already writes the change; it writes only when an open request is affected |
| The Approvals page and its badge | One read of the open requests on a partial index, on a `request.` or `approval.` event or the fallback refresh |
| Heartbeats, reports, desired state | Nothing new: a request's messages are messages, and their files are message files |

Rows are written on create, answer, escalation, expiry and cancel only.

### Tests

[owner-requests.md](../specs/owner-requests.md#tests) lists them: `CheckRequest`'s shapes; the store's moves and races; every check of the four tools in order, routing for each kind of asker, the owner at a shell refused, the exact first lines; expiry with a fake clock and a counting store; `labd`'s file snapshot with real files in a disposable directory (each refused name and directory, through links, the inode check, the limits); the UI's cards, badge and `markdown.js` against hostile input; an integration test with real tmux where a worker asks, its coordinator escalates, the owner answers and the worker's pane receives `[answer <id>] <option>`. And the sandbox's browser test ([console-api.md](../specs/console-api.md#tests-of-the-ui)): headless Chromium through `chromedp`, a signed-in console, an HTML artifact whose script tries the cookie, storage, `fetch`, XHR, a WebSocket, `POST`s, `parent`, `top`, `window.open`, a form and a navigation of its frame, in the Approvals page's frame and in a tab of its own; every attempt fails, no request but the artifact's own carried the session cookie, and nothing was written.

## Schedules

**Decided:** scheduling lives inside the console, with no system cron, in a `schedules` table. A schedule is a cron expression or a single date and time, evaluated in the console's time zone (the `time_zone` row of `console_settings`), with one action:

- **`send`:** send a prompt to a session by address (`coordinator:<slug>`, `name:<x>`, a handle, or a lane);
- **`launch`:** launch a worker with a prompt (machine, project, repository, provider, model, mode, as `POST /v1/launches`);
- **`coordinator`:** start or restart a project's coordinator with a prompt (as `POST /v1/projects/{project}/coordinator`);
- **`resume`:** relaunch a named ended managed lane with its conversation resumed (added with [session resume](#a-resume-schedule-action)).

**Decided (owner, after review):** schedules are created, edited, paused, run and deleted only through the browser's owner routes, where the owner signed in with the owner token. `lab schedule` and the MCP tool `lab_schedules` only list schedules and show their runs. The reason: `labd` takes any process with a controlling terminal and no session among its ancestors for the owner, an agent can fake that, and a schedule persists and acts as the owner. So a schedule must need the one proof of the owner no agent can reach.

A timer in the console sleeps until the earliest `next_run_at` and wakes when a schedule changes; it does not touch the database while it waits. A firing, in one transaction, claims the run, advances `next_run_at`, writes `schedule.fired`, and performs the action through the same code the owner's routes use. Pause, hands-off and the project limits apply; a run they block is recorded as skipped with the reason. A run missed while the console was down fires once on its return if it is less than one hour late, and is otherwise skipped and recorded. A target machine that is down is not a miss. Run history is bounded by retention.

The full rules are in the new spec [schedules.md](../specs/schedules.md). The design in brief:

### Timing

- **Library:** [`github.com/netresearch/go-cron`](https://github.com/netresearch/go-cron), the maintained fork of `robfig/cron` v3 with the same API (it needs Go 1.25 or later; the module uses 1.26.12). The console uses its parser and `Schedule.Next` only, never its runner, behind one small interface, so replacing it, or vendoring it if it stops being maintained, touches one file.
- **Dialect:** 5 fields (minute, hour, day of month, month, day of week), with `*`, lists, ranges, steps and month and weekday names. Seconds are not allowed. `@hourly`, `@daily`, `@midnight`, `@weekly`, `@monthly`, `@yearly` and `@annually` are allowed. `@every` and `@reboot` are refused, because an interval anchored to the console's start is not a time of day and a restart would shift it. A `TZ=` or `CRON_TZ=` prefix is refused: the zone is the console's.
- **Once:** `at`, an RFC 3339 time with an offset, or a local date and time read in the console's zone, stored as an instant. A local time in a spring-forward gap is refused; one that occurs twice takes the first. A time in the past is refused.
- **Zone:** a running console always has one (A1 settles it at start). The schedules module is a `console.SettingsHook`: a change of `time_zone` recomputes every cron schedule's `next_run_at` inside the settings transaction.
- **Daylight saving:** a time in a spring-forward gap runs at the first valid instant after it. In a fall-back hour, a schedule whose hour field is literally `*` follows real time and runs in both occurrences; any other (`*/1`, `0-23`, a list, a number) runs a repeated wall time once. A descriptor counts as its expansion.

### Actions and their gates

Each action is performed by the code the owner's route runs, split so that it can run inside the firing's transaction: the terminal module's `Prepare` and the store's `CreateLaunch` for `launch`, the messaging module's `sendIn` for `send`, `StartTx`, a transaction-taking form of the coordinators module's start, for `coordinator`, and `RelaunchTx`, a transaction-taking form of the terminal module's relaunch (or `StartTx` with `resume` for the project's coordinator), for `resume`. The owner's routes are refactored to call the same functions in a transaction of their own, so there is one implementation of each action. Actions store a machine and a project by ID and show their names.

| Gate | `send` | `launch` | `coordinator` | `resume` |
|---|---|---|---|---|
| Hands-off on | skipped `hands_off` | skipped `hands_off` | skipped `hands_off` | skipped `hands_off` |
| The target's project paused | skipped `paused` | skipped `paused` | skipped `paused` | skipped `paused` |
| Project limits | The project's hourly message limit holds the message, as for any message | `max_workers`, `launches_per_hour` (the console's count of the project's managed worker generations that a launch or a relaunch started in the last hour, whoever asked), and the subscription ceiling on the target machine, in that order: skipped `limit_reached` with the reason | — | As `launch`, for a worker lane |
| A running target | — | — | `if_running`: `skip` (the default; skipped `coordinator_running`) or `send` (the prompt goes to it as the owner's message, in at most 8 parts of 8 KiB; a longer prompt is refused when the schedule is stored) | `if_running` on the live lane, the same way (skipped `lane_running`) |
| Autonomy level | not checked | not checked: the owner approved by creating the schedule, and the owner's own launches are allowed at `manual` | `manual` fails the run (`invalid`), as the route refuses it | `manual` fails the run for the project's coordinator; not checked for a worker |

Hands-off skips every run: it is the owner's "nothing runs by itself". Machine policy (the allowed machines, `allow_workers`, the per-machine cap and the memory floor) is not checked for a scheduled launch, because the owner named the machine, and a machine that is down must not turn a launch into a skip. The launch waits in desired state until its `expires_in_ms` (10 minutes by default, at most 24 hours), and a message waits as `queued` until it expires, as today.

- **Addresses.** A `send` to a handle is resolved when the schedule is stored, and kept as `lane:<id>` (with the handle for display), so a later rename cannot redirect it. `coordinator:<slug>` and `name:` resolve when the schedule fires.
- **Who acts.** A message a schedule sends is the owner's (`from_kind` `owner`) and carries `schedule_id`; the recipient's wrapper line says `from owner (schedule <name>)`. A launch or a coordinator start has the actor `system` with `schedule_id` in `session.launch_requested`.
- **A scheduled coordinator** is one the console launched (`coordinator_adopted` false), exactly as one the owner starts from the project page, so it is restarted when it ends, at most 3 times an hour. `coordinators.md` now names the schedule as the second way a coordinator starts.
- **Refusals.** An action that its own code refuses (an address that resolves to nothing, an ended lane, a project that is gone, `manual`, a launch with options to a `labd` that cannot apply them) fails the run with that code as the reason.
- **Housekeeping.** Archiving a project pauses the schedules whose action names it, and revoking a machine pauses the launch schedules on it, each with `schedule.paused` by the system, so a schedule does not fail every hour afterwards.

### The timer

- At start, and after every change of a schedule or of the zone, it reads `SELECT min(next_run_at) FROM schedules WHERE next_run_at IS NOT NULL` once, and keeps the answer in memory.
- It sleeps until that instant, at most 60 seconds at a time: a waking compares the wall clock with the instant in memory and sleeps again with no query. The cap covers a machine that slept (local mode on a laptop), where a monotonic timer would fire late.
- When the instant has come, it reads the due schedules (at most 50, oldest first) and fires each in its own transaction, then reads the minimum again.

### Firing

In one transaction per schedule:

1. Lock the schedule's row, and check that `next_run_at` is still the instant read (an owner's edit in between rolls back and the timer re-reads).
2. Work out the slots due: every slot from `next_run_at` up to now.
3. The latest slot fires when it is less than one hour late; every other slot, and the latest too when it is an hour late or more, is missed.
4. Claim: insert a `schedule_runs` row for each slot with `trigger` `schedule` (`UNIQUE (schedule_id, trigger, due_at)`; a claim that exists rolls back the transaction, so a slot never runs twice). Missed slots get `skipped`, `missed`, at most 1,000 rows per firing; past that, one more row, whose `due_at` is the first slot it covers, has the count and the last slot in `detail`.
5. Advance: `next_run_at` to the next slot after now, or `NULL` for a once-schedule that has run; `last_run_at` and `last_outcome` with it.
6. For the slot that fires: check the gates; if one blocks, the run is `skipped` with its reason. Otherwise perform the action in a savepoint (`Tx.Try`): its writes commit with the run, or, when the action refuses, roll back alone and the run is `failed` with the action's code.
7. Write one `schedule.fired` event: `run_id`, `trigger`, `due_at`, `late_ms`, `outcome`, `reason`, `action`, what it made (`message_ids`, `lane_id`, `launch_id`), and `missed` when there were any.

After the commit, the console pokes the hub, and a run that failed, was skipped by a limit, or missed slots puts one notice of the console in the owner's inbox, at most one per schedule per hour. Skips by pause and hands-off send none: the owner caused them.

Pausing a schedule sets `next_run_at` to `NULL`; resuming computes it from now, so the slots of a pause are not missed runs.

**Run now (decided: yes, browser only).** `POST /v1/schedules/{schedule}/run` runs a schedule once, outside its timing, with the same gates and in one transaction. Its run has `trigger` `manual` and `due_at` the request's time, which the unique key keeps apart from the slots; a second request in the same millisecond answers the first run. It leaves `next_run_at` alone, counts no missed slots, works on a paused schedule, and writes `schedule.fired` with the owner as actor.

### Data

```sql
CREATE TABLE schedules (
  id           TEXT    PRIMARY KEY,                -- ULID
  name         TEXT    NOT NULL UNIQUE,            -- the handle rules: lowercase letters, digits and '-', 1 to 64
  cron         TEXT,                               -- exactly one of cron and run_at
  run_at       BIGINT,
  action       JSONB   NOT NULL,                   -- {"kind": "send"|"launch"|"coordinator"|"resume", ...}; machine, project, lane by ID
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
  trigger     TEXT   NOT NULL CHECK (trigger IN ('schedule', 'manual')),
  due_at      BIGINT NOT NULL,
  fired_at    BIGINT NOT NULL,
  outcome     TEXT   NOT NULL CHECK (outcome IN ('done', 'skipped', 'failed')),
  reason      TEXT,                                -- skipped: missed, paused, hands_off, limit_reached,
                                                   -- coordinator_running, lane_running; failed: the action's error code
  detail      TEXT,
  lane_id     TEXT,  launch_id TEXT,  message_ids TEXT, -- what the run made; message_ids a JSON array
  UNIQUE (schedule_id, trigger, due_at)
);
CREATE INDEX schedule_runs_schedule ON schedule_runs (schedule_id, due_at DESC);
CREATE INDEX schedule_runs_fired    ON schedule_runs (fired_at);

ALTER TABLE messages ADD COLUMN schedule_id TEXT REFERENCES schedules (id) ON DELETE SET NULL;
```

This is migration `0016_schedules.sql` (`0014` is [session resume](#resume-data-events-and-cost)'s, and `0015` is for [owner requests](#data-events-and-cost-2)); the subject kind `schedule` was added to `events` by `0013`. Events: `schedule.created`, `schedule.updated` (the changed fields; a prompt or a body as its size only), `schedule.paused`, `schedule.resumed` and `schedule.deleted` (owner, or system for a pause by archive or revoke), and `schedule.fired` (system, or the owner for a manual run).

Retention: `schedule_runs` 90 days after `fired_at`, and at most the newest 1,000 per schedule; deleting a schedule deletes its runs. The events keep the record for 180 days, as every other event.

### Routes, CLI and UI

| Route | Does |
|---|---|
| `GET /v1/schedules` | `{"schedules": [...], "time_zone"}` by name |
| `POST /v1/schedules` | Creates one: `{"name", "cron" \| "at", "action", "paused"}`. `201 {"schedule"}` |
| `POST /v1/schedules/preview` | `{"cron" \| "at"}`: `{"time_zone", "next": [the next 5 instants]}`, no database |
| `GET /v1/schedules/{schedule}` | `{"schedule", "runs": [the newest 20]}`; `{schedule}` is an ID or a name |
| `GET /v1/schedules/{schedule}/runs` | Older runs, newest first, with `cursor` and `limit` |
| `PATCH /v1/schedules/{schedule}` | Changes `name`, the timing, or fields of its action (not its kind) |
| `POST /v1/schedules/{schedule}/pause`, `/resume` | `200 {"schedule"}` |
| `POST /v1/schedules/{schedule}/run` | Run now: `200 {"run"}` |
| `DELETE /v1/schedules/{schedule}` | `200 {"id"}` |

`lab schedule list` and `lab schedule show <schedule>`, and the MCP tool `lab_schedules`, read through `labd`'s socket (`GET /v1/schedules[/{schedule}]`) and the read-only machine routes `GET /v1/machines/{id}/schedules[/{schedule}]`, which act as no one. Their answers leave out the action's `body` and `prompt` (their sizes are given), so what a schedule tells a session stays in the browser. Nothing outside the browser changes a schedule.

The UI adds **Schedules** to the More sheet, on a desk and on a phone (`#/schedules`, `#/schedules/{name}`): the list (name, timing in words with the expression, the action in one line, the next run in the zone, the last outcome, a pause switch), a form with the timing (cron with its next five times as it is typed, or a date and time), the action's fields (the launch form's fields, its Options section included, for `launch`), and each schedule's page with Run now and its runs, their triggers, outcomes and reasons, linked to what they made.

### Database cost

| Operation | Cost |
|---|---|
| Waiting | None |
| A change by the owner | Its transaction, then one `min(next_run_at)` read on `schedules_next` |
| A firing | One read of the due schedules; per schedule one transaction: the row lock, the run inserts, one update, one event, the action's own writes; then one `min` read |
| Run now | One transaction: the run insert, one event, the action's writes |
| The Schedules page, `lab schedule`, `lab_schedules` | One list read, and the newest runs of the schedule shown, on `schedule_runs_schedule` |
| A `time_zone` change | One update per cron schedule, inside the settings transaction, once |
| Retention | One nightly delete pass |

### Tests

- Timing: the parser accepts and refuses what the dialect says; `next` across a spring-forward gap and a fall-back hour, for `*`, `*/1`, fixed-hour, `@hourly` and `@daily` schedules, in `America/New_York` and `Europe/London`; `at` with an offset, without one, in a gap and twice-occurring; the settings hook recomputes `next_run_at` in the settings transaction.
- Timer, with a fake clock and a counting store: no query while waiting; a change wakes it; the 60-second cap; a jump of the wall clock.
- Firing, against the real store (Postgres, and SQLite once phase B lands): claim, advance and event in one transaction; a claim that exists does nothing; a slot less than an hour late fires once and earlier slots are missed; an hour late is missed; the 1,000-row cap and the summary row; each gate's skip reason, the launch rate counting the owner's launches; a refused action rolls back alone and fails the run; a console stopped between the transaction and the hub poke repeats nothing.
- Run now: beside a slot, twice in a millisecond, on a paused schedule, with the gates.
- Actions: a `send` to each address kind, a handle that survives a rename, the wrapper's schedule line; a `launch` to a machine that is down waits in desired state and expires as a launch; `coordinator` with `if_running` `skip` and `send`, a too-large `send` prompt refused when stored, at `manual`, and restarted when it ends; `resume` as [Resume tests](#resume-tests) lists.
- Access: every changing route needs the browser's owner session; `lab schedule` and `lab_schedules` list and show without prompts; no daemon route changes a schedule.
- Retention: the 90 days and the 1,000 per schedule.

## Order of work

| Release | Work | Done when |
|---|---|---|
| A2 | Typed launch options: the two fields at every entry point, the allowlist, the path rules, `labd`'s command lines and preflight, the `launch_options` feature, the UI's Options section. Handles: migration `0012`, the store, the resolution of handles in every route, `handle:` addresses, rename, the rename item and the lookups by `@lab_lane` in `labd`, the `handles` feature. Terminals: migration `0013`, the routes, the items, `labd`'s open, close and upkeep, the expiry timer and strays, the `terminals` feature, the UI. Resume: migration `0014`, `lab_relaunch` and `lab relaunch` with the `relaunches` route and the approval kind, `launches_per_hour` counting relaunches, `coordinator_restart_resume` and the owner's explicit resume, Resume here, `labd`'s `conversation_in_use` check, the UI. Owner requests: migration `0015`, the requests module and its four tools and commands, the routing, escalation and expiry, the markdown and HTML attachment types, the shared path check and `labd`'s file snapshot, the artifact route and its browser test, `markdown.js`, the Approvals page's cards and badge | Every live session of the homelab has a handle after the upgrade, the running `lab-<ulid>` sessions are renamed with their browsers still attached, a terminal opens, attaches from a phone, and closes on each machine and in local mode, a coordinator launches a Codex worker with an extra directory and `project_root_markers`, a coordinator relaunches a worker it launched with its conversation resumed, a coordinator the console restarts resumes its conversation, an ended Claude Code session started by hand continues from the browser as a managed lane linked to it, and a worker asks with a screenshot and an HTML prototype, its coordinator escalates, the owner answers on a phone with one click while the prototype runs in its sandbox, and the worker reads `[answer <id>] <option>` |
| A3 | Schedules: migration `0016`, the timer, firing, Run now, the refactored actions (`resume` among them), the routes, `lab schedule` and `lab_schedules` (read only), the UI, retention | A weekday `send`, a nightly `launch` and a once-`coordinator` start run for a week in the homelab, and the console restarted across a slot fires it once |

A2 and A3 build on A1 and on the port of Lab Console v0.2.27: they take the migrations after A1's `0011` (`0012` to `0015` for A2, `0016` for A3), use its `issue_ref`, and its settings and their hook. [Implementation plan](#implementation-plan) splits A2 into tasks. If phase B (SQLite) lands first, each migration also gets its SQLite twin.

## Implementation plan

Release A2 is built in two stages on one integration branch, `impl/a2`, as A1 was: stage 1 alone, then three tasks in parallel, each on its own branch from `impl/a2` after stage 1 (`impl/a2-terminals`, `impl/a2-launch`, `impl/a2-requests`), merged back into it. `impl/a2` goes to `main` as one pull request. Release A3 (schedules) follows A2's merge as one task.

`impl/a2` starts from this proposal's branch, so the specs land with the code that meets them: data-model.md's event catalog already lists every event of proposal 0002, and `TestEventCatalogMatchesTheSpecTable` (`internal/protocol/spec_test.go`) fails on any branch that has the specs without the Go catalog. Stage 1 closes that gap first.

Every task runs, before it merges back: `go test ./...` against a real Postgres (`LAB_TEST_DATABASE_URL`, or the disposable `initdb` cluster), `golangci-lint run ./...`, `node --test web/app`, and its tests that touch tmux against real tmux on a disposable socket in a disposable directory. A task changes the specs of its own part in the same change when code and spec disagree.

### Stage 1: handles, alone

Everything else names sessions by handle, and the migration runner refuses a gap in the versions (`loadMigrations`: "versions must run from 1 without gaps"), so three tasks that each added only their own migration could not test apart. Stage 1 therefore builds handles and lays the ground the three tasks would otherwise all edit.

**Builds:** [Session handles](#session-handles) whole: migration `0012`, the store, handles in every route, `lab` command and MCP tool, `handle:` addresses and the directory's order, rename, the `tmux_renames` item, and `labd` finding a managed lane's tmux session by `@lab_lane` everywhere it acts on one, typing a pending command included (V1).

**Lays for stage 2**, with no behavior:

- `0013_terminals.sql`, `0014_session_resume.sql` and `0015_owner_requests.sql`, as data-model.md and owner-requests.md give them, each with a test that applies it on a seeded database. After stage 1 each file belongs to its task, which may still change it until A2 is released: only disposable databases will have run it.
- In `internal/protocol`: the catalog entries and payload types of every event proposal 0002 adds, A3's included, since the spec test reads the whole table; the subject kinds `terminal`, `schedule` and `request`; every new error code with its status; the session-open `features` field, its four names, and the console keeping them in the manifest; and one check of the places no launch option and no attached file may name (`/`, the home, the refused directories, case folded on macOS), which launch options and `attachpath` both call.

**Owns:** `internal/store/migrations/0012` to `0015` and their tests, `internal/store/sessions.go`'s handle columns and a new `internal/store/handles.go`, `internal/protocol/events.go` and `errors.go`, the handle and features code of `internal/protocol`, `internal/console/terminal/rename.go`, the `tmux_renames` part of `internal/console/desired.go`, `internal/daemon/terminal`'s session naming, rename and lookup by `@lab_lane`, `internal/daemon/delivery` (message delivery and pending commands by `@lab_lane`), and the handle fields of `web/app/sessions.js`.

**Acceptance tests:**

- `internal/protocol`: `TestEventCatalogMatchesTheSpecTable` and `TestErrorStatusesMatchTheSpecTable` pass; table tests of the handle rules (characters, length, `owner`, ULIDs in either case, the derivation from a name) and of the refused places (each directory, a path below it, `~/.SSH` on macOS only).
- Store: default handles per prefix and role, a project-less session's machine prefix, the suffix on a taken handle, the counter's retry and its fallback to the lane's last 6 characters, rename to a taken handle (`handle_taken`), rename of an ended session, two concurrent launches. Migrations: `0012` on sessions of several projects, roles and machines and one with no project; `0013` takes the three new subject kinds and refuses an unknown one; `0014` takes the approval kind `relaunch`; `0015` keeps existing messages and attachments and stores a markdown and an HTML attachment.
- Console: every `{lane_id}` route answers for a handle and for a ULID; `handle:` and a bare handle; the directory's order; the machine routes resolve handles; `session.handle_changed`; `tmux_renames` only to a `labd` that names `tmux_rename`, and gone once discovery reports the new target; `lab command --when-idle <handle>` queues for the lane, and the answers carry `handle`.
- `labd`, with real tmux: a launch makes `lab-<handle>`; a rename item renames a running session while a client stays attached; a `lab-<ulid>` session from before is renamed; a name held by a dead pane takes the fallback; stop, attach, the pane relay, the upkeep, message delivery and a pending command reach the lane after a rename.
- `lab` and MCP: each command and tool that takes a lane takes a handle. UI: `node --test web/app` covers the handle on cards and the Rename dialog's two fields.

### Stage 2: three tasks in parallel

#### Task A: machine terminals

**Builds:** [Machine terminals](#machine-terminals) whole, on `0013`.

**Owns:** `internal/store/terminals.go` (new) and `0013_terminals.sql`; new files `terminals*.go` in `internal/console/terminal` (the routes, the expiry loop under `Routes.Go`, strays, revocation), and that package's `attach.go`, `pane.go`, `relays.go` and `relayroute.go`, which gain the terminal target; new files `shell*.go` and `terminals*.go` in `internal/daemon/terminal` (open, close, `terminals.json`, the idle rule), and its `attach.go`, `pane.go`, `relay.go` and `upkeep.go`; `internal/tmux`'s `list-sessions` read; `web/app/machines.js`, `web/app/terminal.js` and `web/app/terminal.html`; `internal/integration/terminals_test.go` (new).

**Acceptance tests:**

- `labd`, with real tmux on a disposable socket and a fake login shell in the test's directory: open, the duplicate after a crash, `cwd_missing`, `shell_missing`, `open_expired`, close, the shell exiting (`exited`), the server killed (`process_gone`), the idle rule with a fake clock and a detached client, and that an agent process started in a terminal's pane is discovered as observed while the shell is not.
- Console: the routes and their refusals, the limit of 4, `terminals_unsupported`, the expiry timer (no query while waiting; none fires after the console closed), a stray terminal closed after `terminal.opened`, revocation, no session route, count or address sees a terminal, and no machine route accepts a terminal ID.
- Integration (`internal/integration`): open a terminal, attach over the relay, type `echo` and read it back, resize, read-only, close.
- UI: `node --test web/app` covers the Terminals panel's states.

#### Task B: typed launch options and session resume

**Builds:** [Typed launch options](#typed-launch-options) whole, and the A2 parts of [Session resume](#session-resume) on `0014`: `lab_relaunch` and `lab relaunch`, the approval kind `relaunch`, `launches_per_hour` counting generations, `coordinator_restart_resume` and the owner's explicit resume, Resume here, and `labd`'s `conversation_in_use` check. It writes the relaunch as `RelaunchTx` and the coordinator start as `StartTx`, the forms that take a transaction, with the routes calling them, so A3's schedules add no second implementation.

**Owns:** `0014_session_resume.sql`; a new `internal/protocol/launchoptions.go` (`ValidateLaunchOptions`, the allowlist and the TOML rendering) and the relaunch shapes; `internal/console/terminal/launch.go`, `relaunch.go` and a new `resumehere.go`; `internal/console/coordinators`' `lab.go`, `limits.go`, `approvals.go`, `supervisor.go` and `projects.go`; `internal/store/approvals.go`, `projects.go` and the launch-rate count; `internal/daemon/terminal/env.go` and `launch.go` (the arguments, the preflight of `add_dirs` and of the conversation); `internal/daemon/localcoordinators.go`; `cmd/lab/coordinate.go`; `web/app/projects.js` (the Options section, the restart dialog's resume).

**Acceptance tests:**

- `internal/protocol`: the shapes, the allowlist, the TOML rendering (`["a","b"]`), the refused keys, dotted ones included.
- `lab` and `lab mcp` refuse bad options before sending, and `labd`'s socket before forwarding.
- Console, options: the provider check, the home refusals (on macOS ignoring case), a coordinator's scope (a sibling repository's checkout and a directory below it pass, `/tmp` and a path that only shares a prefix with a checkout are refused), an approval carries the options, a relaunch and a restart keep or replace them, `launch_options_unsupported`.
- Console, resume: `lab_relaunch`'s checks in their order and codes (another coordinator's lane, the owner's, a schedule's; no provider session ID; `conversation_in_use`; a carried `add_dirs` now out of scope; each limit; supervised into an approval that the owner approves, and one that a relaunch in between cancels; idempotency on `launch_id`; the owner at a shell refused); `launches_per_hour` counts relaunches and resumes and not `/clear`, on the partial index (an `EXPLAIN` test); the restart with the setting off and on, each `resume_skipped` reason, `context_high` at exactly 80.00, a null context use resuming; the owner's `resume: true` on a lane whose settings changed; Resume here's checks in order, the new lane's kind, role `driven`, directory mode with the home repository in its item and the holding repository shown, generation 1 `resume`, `resumed_from_lane_id` and `resumed_as`, and every coordinator tool refusing it; the owner's relaunch with `resume` and no prompt sends none.
- `labd`, with real tmux and the fake CLI of `internal/daemon/terminal/testdata`: Claude Code gets one `--add-dir` with every path before `--session-id`; Codex gets `--add-dir` per path and `-c` per key, the working directory's trust and no trust for an added directory, all before `resume` on a resume launch; a resume launch's arguments for each provider with and without a prompt; a missing directory, a symbolic link into `~/.ssh` and `conversation_in_use` fail before tmux.
- UI: `node --test web/app` covers the Options section, the restart dialog's resume box and its reasons, Resume here and the links both ways.
- Release check with the real CLIs on one machine: a Claude Code launch with two `add_dirs` and a prompt; a Codex launch with `project_root_markers` and an `add_dirs` starts a thread without a trust question for the added directory.

#### Task C: owner requests

**Builds:** [Owner requests](#owner-requests) whole, on `0015`: the requests module, its four tools and commands, routing, escalation and expiry, the markdown and HTML attachment types, `attachpath.Check` with `labd`'s file snapshot, the artifact route and its sandbox, `markdown.js`, the Approvals page's cards and badge, and the inbox rules of V2 and V3.

**Owns:** `0015_owner_requests.sql`; `internal/console/requests/` (new); `internal/store/requests.go` (new) and the escalation and cancel hooks in the transactions that end a lane or change a coordinator; `internal/protocol/requests.go` (`CheckRequest`); `internal/console/messaging`' `attachments.go`, `inbox.go` and `views.go`; `internal/daemon/attachpath/` (new), `internal/daemon/attachments.go` and a new `internal/daemon/localrequests.go`; `cmd/lab/ask.go` and `cmd/lab/request.go` (new); `internal/console/webui` (the policy's `frame-src 'self'`); `web/app/markdown.js` (new, with its test), a new `web/app/requests.js` for the request cards, and `web/app/messages.js`; `go.mod` and `go.sum` (`chromedp`, a test-only dependency under the build tag `browser`); `internal/integration/requests_test.go` (new).

**Acceptance tests:** those of [owner-requests.md](../specs/owner-requests.md#tests): `CheckRequest`'s shapes; the store's moves and races; every check of the four tools in its order, the routing for each kind of asker, the owner at a shell refused, each message's first line exactly; the inbox's mark skipping and its answer together refusing an open request's message, and `unchanged` after the answer; expiry with a fake clock and a counting store, and no expiry after the console closed; `labd`'s file snapshot in a disposable directory (each refused name and directory, through links, the inode check, the limits); `lab` and `lab mcp`; the UI's cards, badge, inbox link and `markdown.js` against hostile input; the sandbox's browser test with headless Chromium ([console-api.md](../specs/console-api.md#tests-of-the-ui)); and the integration test with real tmux where a worker asks, its coordinator escalates, the owner answers, and the worker's pane receives `[answer <id>] <option>`.

### Shared files

These files are touched by more than one task of stage 2:

| File | Tasks |
|---|---|
| `internal/protocol/desired.go`, `internal/protocol/routes.go` | A (terminal items, relays by terminal), B (launch item options, the relaunch route), C (the requests routes, a message's `request_id`) |
| `internal/console/terminal/module.go` | A (terminal routes), B (Resume here, relaunch) |
| `internal/console/desired.go`, `internal/console/apply_events.go` | A (terminal items and facts), B (launch options in items) |
| `internal/console/views.go` | B (`launch_options`, `resumed_from_lane_id`), C (`request_id`) |
| `internal/store/sessions.go`, `internal/store/retention.go` | A (terminal retention), B (`resumed_from_lane_id`), C (the asker's end, request retention) |
| `internal/daemon/terminal/handler.go`, `internal/daemon/localhandler.go`, `internal/localapi/` | A (terminal items), B (relaunch), C (requests) |
| `internal/mcpserver/mcpserver.go`, `cmd/lab/main.go` | B (`lab_relaunch`, launch options), C (the four request tools) |
| `web/app/control.js` (the Approvals page) | B (a relaunch approval and the options on an approval's card), C (the request cards above the approvals, the filters, the badge) |
| `web/app/api.js`, `web/app/app.css`, `web/app/sessions.js`, `web/app/app.js` | A, B and C |
| The specs | each task its own part |

**The rule for shared files:**

1. A task only adds to a shared file: its own functions, fields, cases, routes and tests. It never renames, moves, reformats or deletes what stage 1 or another task wrote there.
2. New code goes in a new file of the package whenever the package allows (`internal/mcpserver/requests.go`, `web/app/terminals.js`), and the shared file gets only the line that registers it.
3. A task that needs a change to a file another task owns asks that task through the coordinator, and does not make it.
4. Before it merges back, a task rebases on `impl/a2`; whoever merges second or third resolves a conflict in a shared file by keeping both sides, then runs every test again. The first task ready merges first.
5. A task changes only its own part of the specs. A change a shared section needs (the event catalog, the features table) goes through the coordinator, so two tasks never edit one table.

## Decisions

The questions this proposal left open were settled by the owner on December 20, 2026, as recommended:

| ID | Question | Decided |
|---|---|---|
| Q1 | The idle limit of a detached terminal | 24 hours, fixed. A setting can come later if the owner wants it shorter or longer. |
| Q2 | The default of `if_running` for a `coordinator` schedule | `skip`: a scheduled start never surprises a coordinator mid-task; the owner picks `send` for a daily nudge. |
| Q3 | Whether a project at `manual` blocks a scheduled `launch` | No: the owner's own launches are allowed at `manual`, and a schedule is the owner's launch made in advance. |
| Q4 | Run now | Yes, in A3, from the browser only, as a run with `trigger` `manual` and the same checks as a scheduled run. |
| Q5 | If `netresearch/go-cron` stops being maintained | Swap it or vendor it behind the one interface that uses it. |
| Q6 | More `codex_config` keys | Added one at a time, when a worker needs one, each with its typed value and its reason in the allowlist table. Candidates that touch none of the refused groups: `project_doc_max_bytes`, `project_doc_fallback_filenames`, `model_reasoning_effort`. |
| Q7 | A coordinator's `add_dirs` scope | The project's checkouts and its worktree directory only. A coordinator that needs another directory asks the owner. |
| Q8 | Codex 0.179.0 was on the machine checked only as an app-server release; `labd` launched 0.172.0 there through mise | Nothing waits on it: both versions have the flags and the key. Update mise when the fleet moves to 0.179. |
| — | Who may change a schedule | The owner's browser only; `lab` and MCP read. |
| — | Whether a scheduled coordinator counts as one the console launched | Yes: it is restarted when it ends, at most 3 times an hour. |

The owner decided the four parts of [session resume](#session-resume) on December 21, 2026: a coordinator's `lab_relaunch` with every check of `lab_launch`, the `coordinator_restart_resume` setting with a fresh fallback, Resume here from the browser only, and a `resume` schedule action with `if_running`. This proposal settles the rest as rules:

| ID | Question | Settled |
|---|---|---|
| R1 | Which lanes a coordinator may relaunch | Only the workers it launched itself (`coordinator_lane_id` is its lane), as the owner asked, not every coordinator-launched worker of the project as `lab_command` allows. |
| R2 | Whether the owner at a shell may use `lab relaunch` | No (`403 forbidden`), as for `lab command`: an agent can pass for the owner there (A13), and a resume reopens a conversation. The owner relaunches from the session's page. |
| R3 | What a resume sends when no prompt is given | Nothing, on every route (a change of the owner's relaunch route, which repeated the opening prompt); the console's own coordinator restart sends a fixed resume notice. |
| R4 | Whether a relaunch counts toward `launches_per_hour` | Yes: the count becomes the generations a launch or relaunch started, so relaunching cannot get around the rate. |
| R5 | The context threshold of a resumed restart | A fixed 80% of the last generation's newest `context_pct` (`session_usage`); unknown does not block. A setting can come later. |
| R6 | A resume that failed | The next automatic restart starts fresh (`resume_failed`), so the 3 restarts of an hour are not spent on a conversation that cannot resume. |
| R7 | What Resume here makes, and its role | A new managed lane with `resumed_from_lane_id`, role `driven`, linked both ways in the UI; never a generation of the observed lane. |
| R8 | Two writers of one conversation | Refused by the console (`409 conversation_in_use`, a live session with the same provider session ID) and by `labd` at launch; Resume here also refuses a live or `dormant` observed session (`409 session_alive`). |
| R9 | Listing ended workers to a coordinator | Not added: a coordinator names the lane from its `lab_launch` answer or the handle it gave. |

The owner decided [owner requests](#owner-requests) on December 21, 2026, with the tools, the escalation, the Approvals page, the answer's form, the storage choice, the security rules and the cost given in the request, and added the same day attachments on requests and messages, sandboxed HTML artifacts, safe links and `files` on `lab_ask`. This proposal settles the rest as rules:

| ID | Question | Settled |
|---|---|---|
| O1 | A new table or `approvals` with a kind | A new table, `owner_requests`: an approval is a launch that switches cancel, a request is neither ([Data, events and cost](#data-events-and-cost-2)). |
| O2 | The thread of a request, and whether it reaches the inbox | The request's ID is its thread's and its first message's. A request at the owner also puts one message in the inbox, as an approval does, which links to its card and counts as awaiting; a reply to it does not answer the request. |
| O3 | Whether the owner may answer a request still at a coordinator | Yes, from "Waiting on coordinators"; the coordinator gets the copy. The owner outranks the coordinator, and a stuck worker need not wait for it. |
| O4 | A coordinator that ends or changes while a request waits on it | The console escalates the request to the owner in that transaction (`coordinator_ended`, `coordinator_changed`), and also one whose message was refused (`undelivered`): a fresh conversation does not know the request, and an unread message is refused at a new generation. |
| O5 | The asker that ends | Its open requests are canceled (`asker_ended`); a new generation keeps them, and the `[answer]` line names the request so a resumed or compacted worker can match it. |
| O6 | Kill switches | None cancels or refuses a request: asking changes nothing, and a worker of a paused project may need a decision to stop cleanly. The request's messages are held like any message of a paused project. |
| O7 | The rate limit per lane | 3 open and 10 created an hour, constants of the module, counted in one query at the ask, with one owner notice per lane per hour. A coordinator's escalations are not limited: its workers' limits counted them. |
| O8 | Asking and cancelling from a shell as the owner | Refused, as answering is: the owner asks no one, and decision A13's reasoning holds for every request route. |
| O9 | A confirmation before an answer | None: one click answers, as the owner asked; each option is the asker's own, and the answer is a message, not an action of the console. |
| O10 | An owner's "dismiss" | Not added: the owner answers with an option. The tool's description tells an agent to offer "Not now" when waiting is a real answer, and expiry closes the rest. The inbox's Dismiss of v0.2.27 closes ordinary messages only and skips a request's message ([below](#consistency-with-lab-console-v0227), V2). |
| O11 | Where a relative path in `files` resolves | Against the asking session's working directory from discovery, not `lab`'s, so the tool and the command agree, as the owner asked. |
| O12 | File limits | 5 files, 10 MiB each (a message's), 25 MiB together; kept until 7 days after the request's `expires_at`. |
| O13 | The refused paths | One check for sends and asks: the `add_dirs` refusal list and `.env*`, `*.key`, `*.pem`, `auth.json`, `.credentials.json`, `id_*`, on the given and the real path, with an inode check after the open. Sends get the wider list too (an upgrade note). |
| O14 | What an HTML artifact may load | Nothing from the network, the console included (`connect-src 'none'`, `default-src 'none'`, inline and `data:`/`blob:` only), with `'unsafe-eval'` allowed inside the sandbox. A prototype is self-contained; an agent inlines a library it needs. Allowing a CDN would leak the owner's address and the artifact's existence to it, for no need of the owner's. |
| O15 | PDFs inline | No: a row with Open. Chrome renders no PDF under a sandboxing policy, and a bundled renderer is not worth it now. |
| O16 | Markdown and HTML types | A sniffed `text/plain` takes `text/markdown` or `text/html` from its name; content that sniffs as HTML is HTML. HTML only ever runs in the sandbox. |
| O17 | How to prove the sandbox | A browser test with `chromedp` and headless Chromium, a test-only dependency under the build tag `browser`, run in CI; a header test alone would not show what the browser allows. |
| O18 | Phone notifications | None exists; the badge is what the owner gets today. The open question of pushing stays in messaging.md, with requests as a trigger once it is settled. |

### Consistency with Lab Console v0.2.27

Proposal 0002 was written before the port of Lab Console v0.2.27 reached `main` (pull request 6). Where the two meet, this proposal settles them as follows (December 21, 2026). Each is a rule of the specs now; the column says whether it changes what the proposal said before.

| ID | Where they meet | Settled | Changes the design |
|---|---|---|---|
| V1 | Handles and pending commands | `lab command --when-idle` takes a handle and resolves it when it queues; `pending_commands`, the `commands` item and the `session.command_*` events name the lane, as every session event but `session.launch_requested` and `session.discovered` does, so they gain no `handle`, and a rename while a command waits changes nothing. `labd` types a pending command into the pane it finds by `@lab_lane`. The answers of `lab_command` add `handle` | No: handles already stood beside the lane everywhere |
| V2 | The inbox's mark answered and dismiss, next to owner requests | Separate things: a request is a row of `owner_requests`, answered only by one of its options; its inbox message is how it reaches the owner, and the console settles the message when the request closes. A mark skips the message of an open request (`skipped`), as it skips a pending approval's request, and finds a closed one's `unchanged` | Yes, a rule added: O10's "no dismiss" now also means the inbox's Dismiss does not close a request |
| V3 | The inbox's combined answer, as against answering a request | The combined answer is a reply, and a reply never answers a request: `POST /v1/inbox/reply` refuses an open request's message (`400 invalid`), as it refuses a pending approval's request, so the owner cannot believe a request answered that is not | Yes, a refusal added |
| V4 | Codex's per-process trust and `add_dirs` | Only the working directory is trusted. The `add_dirs` get no trust argument, and `projects` stays refused in `codex_config`, so no launch trusts another directory. A resume launch gets the working directory's trust too | Yes, a rule added; unverified that Codex asks nothing about an added directory, which the release check of launch options confirms |
| V5 | Project and provider colours | Handles, terminals and requests have no colour of their own. A request's card, a relaunch approval and a schedule's action show the project's chip in its colour and the provider's label, as the session lists do | No |
| V6 | The directory-launch repository rule | Resume here is a directory launch that names no repository: its item takes the home repository, and the session shows the repository whose checkout holds its directory. A coordinator's `add_dirs` scope uses the same "holds" (the path, or a directory below it) | No: it names the rule the code already has |
| V7 | The console waiting for module loops (`Routes.Go`) | The terminals' expiry timer, the owner requests' expiry timer and the schedules' timer are loops started with `Routes.Go`, so `Serve` waits for them and none writes after the console closed | No |
| V8 | Migration numbers | `0012` to `0015` in A2 and `0016` in A3, after Lab Console's `0009` and `0010` and A1's `0011` ([follow-up F1](#follow-up-tasks), done). `0013` widens the events' subject kinds in one statement: the runner applies a file in one transaction, so `NOT VALID` then `VALIDATE` held the lock through the scan anyway | Yes, the form of `0013`'s change; the console migrates before it serves, so no write waits |

## Follow-up tasks

Work this proposal needs or names, outside its releases:

- **F1. Port Lab Console's migrations and renumber A1's.** Done in the port of Lab Console v0.2.27 (merged to `main` as pull request 6): `0009_pending_commands.sql` and `0010_project_color.sql` keep Lab Console's numbers and bytes (a test pins their SHA-256), A1's migration is `0011_settings_access.sql`, and the specs and tests name it so. No database outside the tests had applied A1's `0009`, so nothing was moved in `schema_migrations`. A2's first migration is `0012`.
- **F2. A file browser.** Browsing a machine's files from the console, to attach or to look, is its own release later. Owner requests take only the files an agent names.
