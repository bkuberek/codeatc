# Schedules

A schedule makes the console do one thing at set times without the owner: send a prompt to a session, launch a worker, start a project's coordinator, or resume an ended managed session. Scheduling lives inside the console, with no system cron. Only the owner manages schedules, and only through the browser's owner routes. This spec defines their timing, actions, firing, routes, CLI and UI. It was introduced by [proposal 0002](../proposals/0002-schedules-handles-terminals.md#schedules), release A3, and evaluates every schedule in the console's time zone: the `time_zone` row of `console_settings` ([data-model.md](./data-model.md#settings)), from phase A of [proposal 0001](../proposals/0001-portable-deployments.md#configuration).

The code is a console module, `internal/console/schedules` (a `console.Module` and a `console.SettingsHook`): the owner's routes, the read-only machine routes that `atc schedule` and `atc_schedules` reach, the timer, firing, and the inbox notices. It performs actions through the terminal, messaging and coordinators modules, which `cmd/atc-tower` hands it as small interfaces, so it imports none of them.

## Launch effort

A `launch` action accepts optional `effort` beside `model`, validated with its provider by the launch path and carried to the daemon when fired. Its launch tab offers the provider's effort values, with the CLI's default first.


## Schedule

A schedule has:

| Field | Rule |
|---|---|
| `name` | Unique among schedules, with the [handle](./terminal.md#session-handles) rules: lowercase letters, digits and `-`, 1 to 64 characters, starting and ending with a letter or digit. Routes take the name or the ID |
| Timing | Exactly one of `cron` (an expression, [Timing](#timing)) and `at` (one instant) |
| `action` | One of `send`, `launch`, `coordinator` or `resume`, with its fields ([Actions](#actions)) |
| `paused` | The owner's pause. A paused schedule has no `next_run_at` |
| `next_run_at` | The next slot, in epoch milliseconds; `NULL` while paused and after a once-schedule ran |
| `last_run_at`, `last_outcome` | The latest run's slot and outcome (`done`, `skipped`, `failed`) |

## Timing

The library is `github.com/netresearch/go-cron`, the maintained fork of `robfig/cron` v3 with the same API (Go 1.25 or later). The console uses its parser and `Schedule.Next` only, never its runner, behind one interface (`schedules.Timing`), so a swap, or a vendored copy if the fork stops being maintained, touches one file.

**Cron.** Five fields: minute, hour, day of month, month, day of week, with `*`, lists, ranges, steps, and month and weekday names, parsed with `cron.MustNewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor | cron.DowOrDom)` (release v0.19.0). The two day fields follow classic cron: when both are restricted, a day matches either, so `0 9 13 * 5` runs on the 13th and on every Friday, as crontab and the tools that explain it read it. Without `DowOrDom` the fork would match only a 13th that is a Friday.

- Seconds are not allowed (a sixth field is `400 invalid`).
- The descriptors `@hourly`, `@daily`, `@midnight`, `@weekly`, `@monthly`, `@yearly` and `@annually` are allowed.
- `@every` and `@reboot` are refused before parsing: an interval anchored to the console's start is no time of day, and a restart would shift it.
- A `TZ=` or `CRON_TZ=` prefix is refused: the zone is the console's.
- An expression is at most 128 bytes.
- The fork's extensions that need their own flags (`L`, `W`, `#`, `H`, a year field) are refused by the parser; one that never runs (`0 0 30 2 *`) is refused too.

**Once.** `at` is an RFC 3339 time with an offset, or a local date and time (`2026-12-24T09:00`, seconds optional) read in the console's time zone. It is stored as an instant (`run_at`), so a later change of the zone does not move it. A local time inside a spring-forward gap is refused (`400 invalid`, naming the gap); one that occurs twice takes its first occurrence; a time not after now is refused.

**Zone.** Every cron expression is evaluated in the `time_zone` setting, which a running console always has. The module is a `console.SettingsHook`: when `PATCH /v1/settings` changes `time_zone`, the hook sets `next_run_at` of every cron schedule that is not paused to `next(now)` in the new zone, inside the settings transaction, and pokes the timer after the commit. Once-schedules keep their instant. Usage storage in UTC slots does not change this wall-clock rule: changing the display zone moves the next firing of an active cron schedule, even after usage has been counted. Paused cron schedules compute their next firing in the current zone when resumed.

**Daylight saving.** A slot in a spring-forward gap runs at the same wall time moved forward by the gap, as the library computes it: in Europe/Paris on March 29, 2026, `0 2 * * *` runs at 03:00 and `30 2 * * *` at 03:30; in Australia/Lord_Howe, whose clocks go from 02:00 to 02:30 on October 4, 2026, `15 2 * * *` runs at 02:45. A slot is never lost to a gap. A fall-back repeats the wall times of an interval as long as the offset went back: an hour in most zones, half an hour in Australia/Lord_Howe (01:30 to 02:00 on April 5, 2026). In that interval a schedule whose hour field is literally `*` follows real time and has its slots in both occurrences; any other hour field (`*/1`, `0-23`, a list, a number) has a repeated wall time once, at its first occurrence: when the library's candidate falls in the repeated interval, the console resumes the search at the interval's end, so a dense schedule (`* */1 * * *`, `*/5 1 * * *`) keeps its slots after it. A descriptor counts as its expansion, so `@hourly` (`0 * * * *`) follows real time and `@daily` does not repeat.

`next(after)` is the first slot strictly after `after` under these rules.

## Actions

The action is a JSON object with `kind` and the fields of its kind. It is validated when stored, and what can change before a firing (a coordinator, a name's owner) is resolved when it fires. A machine and a project are stored by ID, whatever the owner typed; the schedule's view shows their names (`machine_name`, `project_slug`).

| Kind | Fields | Checked when stored |
|---|---|---|
| `send` | `to` (an address, [messaging.md](./messaging.md#addressing), not `owner` and not `project:`), `body` (1 byte to 8 KiB), `message_kind` (`instruction`, the default, or `notice`; not `kind`, which names the action), `expires_in_ms` (1 minute to 7 days, 24 hours by default) | The address's syntax. A `handle:` address (or a bare handle) is resolved now to its lane and stored as `lane:<id>`, with the handle kept as `to_handle` (without the prefix) for display, so a later rename cannot send the prompt to another session; a `lane:` that names no session is `404`, an ended one `409 lane_ended`. `coordinator:<slug>` needs the project (`404`) and is stored with the project's ID in `project`; when the schedule fires it is resolved through that ID to the project's current slug, and `name:` is resolved then too |
| `launch` | Those of `POST /v1/launches` ([console-api.md](./console-api.md#launch-stop-and-worktrees)) but `launch_id`, `role`, `stream`, `resume_provider_session_id`, `coordinator_lane_id` and `approval_id` (a scheduled launch works for no stream, and the form's Launch tab offers none): `machine`, `project`, `provider`, and optionally `repository`, `name`, `mode`, `directory`, `branch`, `issue_ref`, `prompt` (at most 256 KiB), `model`, `effort`, `permission_mode`, `add_dirs`, `codex_config` (the [launch options](./terminal.md#launch-options), with the owner's path rules), `expires_in_ms` (10 minutes by default, at most 24 hours) | The machine (live, `404`), the project (`404`), the repository, the provider, the launch options' shapes, and the launch route's other checks that need no machine report |
| `coordinator` | `project`, `prompt` (absent sends what the route sends without one; empty sends nothing), `if_running` (`skip`, the default, or `send`), `add_dirs`, `codex_config` | The project (`404`). The prompt is at most 256 KiB, and with `if_running` `send` it must fit in 8 messages of 8 KiB, because that prompt may go as messages (`413 too_large` otherwise): just under 64 KiB, since each part of a longer prompt starts with `(part i of n)` on its own line |
| `resume` | `lane` (a handle, `lane:<id>` or a lane ID), `prompt` (none when absent; at most 256 KiB), `if_running` (`skip`, the default, or `send`) | The lane is resolved now and stored as `lane_id`, with the handle kept as `handle` for display, as a `send` to a handle is: a lane that names no session is `404`; it must be managed (an observed lane is `400 invalid`), and a coordinator lane must be the one its project names in `coordinator_lane_id` as launched by the console (`400 invalid`). `if_running` `send` needs a prompt that fits in 8 messages (`400 invalid` without one, `413 too_large`) |

Each kind takes only its own fields (another is `400 invalid`), and the owner never writes the derived ones (`to_handle`, a send's `project`, `lane_id`, `handle`). The role of a `launch` is always `worker`. A launch's store-time check is the launch route's minus what depends on the machine's `atcd`: whether it applies launch options (`launch_options_unsupported`) is checked when the schedule fires, since the `atcd` may be upgraded in between. A launch's session gets its handle from its `name` ([terminal.md](./terminal.md#session-handles)); when another session holds that handle, the handle takes a suffix, so a daily launch with one name never fails on it. The name itself is not unique and is used as given.

**One implementation.** Each action runs the code the owner's route runs, split so that it can run in the firing's transaction:

- `send`: the messaging module's `sendIn` with the transaction, as the owner (`from_kind` `owner`, the owner's login), with the message's `schedule_id` set. It applies redaction and the project's hourly hold as for any message.
- `launch`: the terminal module's `Prepare`, then the store's `CreateLaunch` on the transaction, with the actor `system` and `schedule_id` in `session.launch_requested`.
- `coordinator`: the coordinators module's start, in a form that takes the transaction (`StartTx`), with the actor `system` and `schedule_id` in `session.launch_requested`. A coordinator a schedule starts is one the console launched (`coordinator_adopted` false), exactly as one the owner starts from the project page, so the console restarts it when it ends, at most 3 times an hour ([coordinators.md](./coordinators.md#how-the-console-applies-this)). It starts fresh: the `resume` action resumes a coordinator.
- `resume`: the terminal module's relaunch in a form that takes the transaction (`RelaunchTx`) with `resume` set, the action's prompt (none when absent), and the lane's launch options, as the owner's `POST /v1/sessions/{lane_id}/relaunch` with `resume` does ([terminal.md](./terminal.md#resuming-a-conversation)); for the project's coordinator lane, `StartTx` with `resume`, so the lane stays the coordinator and the console restarts it as before. The actor is `system`, with `schedule_id` in `session.launch_requested`. No context check runs: the owner named the lane and chose to resume it.

`POST /v1/launches`, `POST /v1/messages`, `POST /v1/projects/{project}/coordinator` and `POST /v1/sessions/{lane_id}/relaunch` call the same functions. The reads that guard an invariant run on the firing's transaction: hands-off, the paused project, the project limits, the running coordinator or lane, and the claim. The A2 forms the actions reuse read the rows they only resolve (the machine, the project, the repository, the conversation's holder) through the pool, and write on the transaction. That is safe because every write transaction takes the events lock first ([data-model.md](./data-model.md#event-ordering)): while a firing holds it, no other write commits, so a pool read sees the state the firing's transaction sees, but for the firing's own writes, which those reads do not depend on. A resume that races the owner's relaunch of the same lane therefore runs after it or before it, never beside it: the second finds the lane live and is refused or skipped, and `atcd`'s `conversation_in_use` check stays behind it.

The opt-in [launch queue](./coordinators.md#launch-queue) is for direct owner and coordinator launches. Schedule actions do not accept `queue` or `ttl` in this release. Their `limit_reached` skips and pending desired-state launches retain the behavior below; a schedule never silently enqueues a skipped launch.

## Gates

Before it performs an action, a run checks, in this order, and records the first that blocks as a skip:

1. **Hands-off** is on: `skipped`, `hands_off`, for every action.
2. **The target's project is paused:** `skipped`, `paused`. The project is the `launch`'s or the `coordinator`'s, for a `send` the project of the session the address resolves to, and for a `resume` the lane's (a session of no project is never paused).
3. **The lane**, for `resume` only: a lane that retention deleted fails the run (`not_found`); a live lane follows `if_running`: `skip` is `skipped`, `lane_running`; `send` sends the prompt to the lane as the owner's message instead (split as below), and the run is `done`.
4. **Project limits**, for `launch`, and for a `resume` of a lane of role `worker`, in this order: the project's live managed workers are fewer than `max_workers`; the project's managed worker launches in the last hour, whoever made them (the owner, a coordinator or a schedule), are fewer than `launches_per_hour` (0 is no limit), the count the console makes for a coordinator's launch, which counts a relaunch's generation as a launch; no subscription window of the launch's provider on the target machine's login is above `subscription_ceiling_pct` (a reading past its reset, or no reading, refuses nothing), or, with the project's [budget guard](./coordinators.md#budget-guard) on, the guard holds nothing in its place. A guard's hold says when it ends and that the launch is refused, not queued, since a firing never waits. A failure is `skipped`, `limit_reached`, with the limit in `detail`.
5. **A running coordinator**, for `coordinator` only: with `if_running` `skip`, `skipped`, `coordinator_running`; with `send`, the prompt is sent to `coordinator:<slug>` as the owner's message instead of a start (split into numbered parts of at most 8 KiB, at most 8 parts, which the store-time check guarantees), and the run is `done`.

No action lifts a kill switch: there is no action that resumes a project or turns hands-off off, which only the owner does in the browser ([coordinators.md](./coordinators.md#kill-switches), decision A13), and a switch that is on skips the run as above.

Not checked: the autonomy level of a `launch` and of a `resume` of a worker (the owner approved it by creating the schedule, and the owner's own launches are allowed at `manual`; a `resume` of the project's coordinator at `manual` fails as the coordinator start does), and the machine policy of [coordinators.md](./coordinators.md#how-the-console-applies-this)'s step 2 (the allowed machines, `allow_workers`, the machine's cap, reachability, capacity and memory): the owner named the machine, and a machine that is down is not a miss. A schedule is not the owner at the console, so it never launches over a machine's safeties either ([terminal.md](./terminal.md#owner-override)): its launches carry no `owner_override`, `atcd` leaves one on a machine that reports no capacity pending until it expires, and an action with an `override` field is refused `403 forbidden` when it is saved. A launch to a machine that is down waits in desired state until its expiry and then ends as `launch_expired`, and a message waits as `queued` until it expires, as for the owner's own.

An action that its own code refuses fails the run, with the error's code as `reason` and its message as `detail`: for example `not_found` (an address that resolves to nothing, a project or machine that is gone), `lane_ended`, `ambiguous`, `undeliverable`, `invalid` (a `coordinator` at `manual` or with no `coordinator_provider`, a `resume` whose lane has no provider session ID), `conversation_in_use` (a `resume` whose conversation a live session holds), `launch_options_unsupported` (a launch or resume with options to an `atcd` that cannot apply them).

## Timer

The module's timer is one loop, started with `Routes.Go` ([architecture.md](./architecture.md#how-features-join-the-console)), so the console waits for it when it closes:

1. At start, and whenever it is poked, it reads `SELECT min(next_run_at) FROM schedules WHERE next_run_at IS NOT NULL` and keeps the instant in memory. Every owner change of a schedule, and the settings hook, pokes it after the commit.
2. It sleeps until that instant, at most 60 seconds at a time. A waking before the instant compares the wall clock with it and sleeps again, with no query. The cap covers a machine that slept, where Go's monotonic timer would fire late.
3. When the instant has come, it reads the due schedules (`next_run_at <= now`, oldest first, at most 50), fires each ([Firing](#firing)), and goes back to step 1.

One console runs per database, so one timer runs; the claim below would still keep a second one from running a slot twice.

## Firing

One transaction per schedule:

1. Lock the schedule's row (`FOR UPDATE` on Postgres) and check that `next_run_at` still equals the instant the timer read; otherwise roll back (the owner changed it) and let the timer read again.
   A row that is paused when it is locked (an older race could leave one with a `next_run_at`) is not fired: the transaction clears its `next_run_at` and commits. Otherwise read the `time_zone` setting from its row, inside the transaction: a change of the zone that committed before the lock is used, and none can commit until the firing does.
2. The slots due are `next_run_at` and every `next()` after it that is not after now.
3. The latest slot fires when now is less than one hour after it. Every other slot, and the latest when it is an hour late or more, is missed.
4. **Claim:** insert a `schedule_runs` row per slot, with `trigger` `schedule`. `UNIQUE (schedule_id, trigger, due_at)` makes a slot's claim once: a conflict rolls back the whole transaction, and the timer reads again. A missed slot's row is `skipped`, `missed`; a firing writes at most 1,000 of them, and then one more row for the rest, whose `due_at` is the first slot it covers and whose `detail` gives their count and the last slot. The missed slots' rows are inserted first; the row of the slot that fires is inserted once its outcome is known (after step 6), so it is written once and never updated. A conflict on it rolls the action's writes back with the rest, so the claim holds the same.
5. **Advance:** `next_run_at = next(now)`, or `NULL` for a once-schedule; `last_run_at` (the latest slot) and `last_outcome`.
6. For the slot that fires, check the [gates](#gates). A gate that blocks makes the run `skipped` with its reason. Otherwise **perform** the action inside `Tx.Try`: its writes commit with the run, or roll back alone when the action refuses, and the run is `failed`.
7. Write `schedule.fired` (actor `system`, subject the schedule): `run_id`, `trigger`, `due_at`, `late_ms`, `action` (the kind), `outcome`, `reason`, `lane_id`, `launch_id`, `message_ids`, and `missed` (the count) when slots were missed. When every slot was missed, the event describes the latest one's run.

After the commit the module pokes the hub, because a launch or a message changed a machine's desired state. A run that `failed`, was skipped by `limit_reached`, or missed slots puts one notice of the console in the owner's inbox ([messaging.md](./messaging.md#guards)), naming the schedule, the outcome and the reason, at most one per schedule per hour (counted in memory; a restart may send one more). Skips by `paused`, `hands_off`, `coordinator_running` and `lane_running` send none: the owner caused them.

Pausing a schedule sets `next_run_at` to `NULL`, and resuming sets it to `next(now)`, so the slots of a pause are neither run nor missed. Editing the timing of a schedule that is not paused sets `next_run_at` to `next(now)` too. Both compute `next(now)` inside the change's transaction, from the schedule's row as it locks it and the `time_zone` row it reads there, never from what the request read before: a pause, a timing edit or a change of the zone that commits between a request's read and its write is what the write sees. An edit of the timing that meets a paused row leaves it with no `next_run_at`, and a resume that meets an edited timing or zone starts from that timing's next slot in that zone.

The console pauses schedules for the owner in three cases, in the transaction of the change, each with `schedule.paused` by `system` and `reason`: archiving a project pauses the schedules whose action names it, a `resume` naming its lane's project (`project_archived`), revoking a machine pauses the `launch` and `resume` schedules on it (`machine_revoked`), and retention deleting a session pauses the `resume` schedules that name it (`lane_deleted`).

## Run now

`POST /v1/schedules/{schedule}/run` (the owner's browser only) runs a schedule once, outside its timing, to test it or to do its work early. It runs the [gates](#gates) and the action as a firing does, in one transaction: it inserts a run with `trigger` `manual` and `due_at` the request's time (the unique key keeps it apart from the slots, and a second request in the same millisecond answers the first run), writes `schedule.fired` with `trigger` `manual` and the owner as actor, and does not touch `next_run_at`, `last_run_at` or `last_outcome`, and counts no missed slots. A paused schedule can be run this way. It answers `200 {"run"}` with the outcome, and sends no inbox notice: the owner is looking at the answer.

## What a recipient sees

A message of a schedule is the owner's, and its wrapper line names the schedule ([messaging.md](./messaging.md#what-the-recipient-sees)):

```text
[atc message 01JF4… from owner (schedule nightly-review) · kind instruction · thread 01JF4…]
```

The desired state's message item carries `schedule` (the schedule's name) for this; `atcd` writes the line from it.

## Owner routes

Every change of a schedule goes through these routes, which follow the [rules of every route](./console-api.md#rules-of-every-route): the owner, signed in with the owner token in a browser. Nothing else creates, edits, pauses, resumes, runs or deletes a schedule ([Why browser only](#why-browser-only)). `{schedule}` is an ID or a name. A schedule is:

```json
{
  "id": "01JG2...", "name": "nightly-review",
  "cron": "30 22 * * 1-5", "at": null, "time_zone": "America/New_York",
  "timing_text": "At 22:30, Monday through Friday",
  "action": {"kind": "launch", "machine": "01JE4...", "machine_name": "beta", "project": "01JE0...",
             "project_slug": "codeatc", "provider": "codex", "mode": "worktree",
             "prompt": "Review the pull requests opened today ..."},
  "paused": false, "next_run_at": 1766287800000, "last_run_at": 1766201400000, "last_outcome": "done",
  "created_at": 1766000000000, "updated_at": 1766000000000
}
```

`at` is the stored instant of a once-schedule. `timing_text` is the expression in English words, which the console writes (a small formatter in the module, tested by table), for the UI and `atc schedule list`; a once-schedule's is "Once, at" its date and time in the zone. `last_reason` is the reason of the latest slot's run, for the list's last outcome. A run is its row with its column names, and `message_ids` as an array.

| Route | Does |
|---|---|
| `GET /v1/schedules` | `{"schedules": [...], "time_zone"}`, by name |
| `POST /v1/schedules` | `{"name", "cron" \| "at", "action", "paused"}`: creates one, writes `schedule.created`, `201 {"schedule"}`. A name in use is `409 name_taken` |
| `POST /v1/schedules/preview` | `{"cron" \| "at"}`: `200 {"time_zone", "timing_text", "next": [the next 5 slots]}`. Reads no table |
| `GET /v1/schedules/{schedule}` | `{"schedule", "runs": [the newest 20]}` |
| `GET /v1/schedules/{schedule}/runs` | `{"runs": [...], "next": "<cursor>"}`, newest first; `limit` at most 1000 (100 by default), `cursor` |
| `PATCH /v1/schedules/{schedule}` | Changes `name`, the timing (`cron` or `at`, which replaces the other), or fields of the action (`action` with the same `kind`, or none; another kind is `400 invalid`): the fields given replace the stored ones, `null` removes one, and the action is checked again whole. Writes `schedule.updated` with the changed fields; a `body` or `prompt` is recorded as its size. A change that changes nothing writes nothing. The request reads the row, decides what changes (including the no-change check and the zone a new `cron` or `at` is read in) and writes it in one transaction under the row's lock, so a concurrent change cannot make it skip an update or use an old zone. `200 {"schedule"}` |
| `POST /v1/schedules/{schedule}/pause`, `/resume` | `200 {"schedule"}`; `schedule.paused` or `schedule.resumed`. Repeating either changes nothing and writes nothing |
| `POST /v1/schedules/{schedule}/run` | [Run now](#run-now): `200 {"run"}` |
| `DELETE /v1/schedules/{schedule}` | Deletes it with its runs, writes `schedule.deleted` (with its name), `200 {"id"}` |

## Reading from a shell or an agent

`atc schedule` and the MCP tool `atc_schedules` only read:

```text
atc schedule list [--json]
atc schedule show [--json] [--runs N] <schedule>
```

`atc_schedules {schedule?, runs?}` answers the list, or one schedule with its newest `runs` (20 by default, at most 100). They reach `atcd`'s local socket at `GET /v1/schedules` and `GET /v1/schedules/{schedule}`, and `atcd` forwards them with its credential and `Lab-Epoch` to `GET /v1/machines/{id}/schedules` and `GET /v1/machines/{id}/schedules/{schedule}` ([worker-protocol.md](./worker-protocol.md#coordination)), which act as no one, like `hosts`. Their answers are the owner routes' with the action's `body` and `prompt` left out and their sizes (`body_bytes`, `prompt_bytes`) in their place: what a schedule tells a session stays in the browser and reaches only that session. No route of a daemon changes a schedule, and the console has none to forward to.

### Why browser only

A schedule persists and acts as the owner after the request that made it is gone. `atcd`'s local socket takes any process in an interactive shell (a controlling terminal whose session leader is among its ancestors) and no session among its ancestors for the owner ([security.md](./security.md#local-socket)), and an agent can make such a process (a new tmux server, say). So if `atc` could create a schedule, an agent could leave behind work that runs as the owner on a timer. The owner token, which only the browser's sign-in takes and nothing an agent can reach holds, is the one proof of the owner the console has, so every change of a schedule needs it.

## UI

The More sheet gains **Schedules** (`#/schedules`, `#/schedules/{name}`), on a desk and on a phone, and the live feed's `schedule.` events refresh it.

- **List:** each schedule's name, its timing in words with the expression or the date, its action in one line (`send → handle:codeatc-worker-3`, `launch Codex on beta in codeatc`, `start the codeatc coordinator`, `resume codeatc-worker-12`), with the project's chip and the provider's label where the action names them, as the session lists show them ([console-api.md](./console-api.md#web-ui)), the next run in the zone (and "paused"), the last outcome with its reason, and a pause switch. A **New schedule** button floats above the tab bar on a phone.
- **Form** (a bottom sheet on a phone): name; timing as **Repeats** (a cron expression, with the next five times in the zone from `preview` as it is typed, and the expression's words) or **Once** (a date and time input in the zone); the action as four tabs: **Send** (an address field that offers the directory, the body), **Launch** (the launch form's fields, its Options section included), **Coordinator** (the project, the prompt, "If the coordinator is running: skip / send it the prompt", and the Options section), **Resume** (a session field that offers the managed sessions by handle, live and ended, the prompt, and "If the session is running: skip / send it the prompt"; the lane's launch options are shown, not edited). The zone is shown, with a link to Settings. Before it sends, the form checks the sizes as the console counts them, in UTF-8 bytes: a prompt with "send it the prompt" must also fit in 8 messages, split as the console splits it ([Actions](#actions)), which depends on where its lines fall, so the browser runs the same split (`promptPartCount` in `web/app/schedules.js`) rather than compare a byte count.
- **Schedule page:** the schedule, under a heading with its action in the list's words (the provider's name as its label shows it), Edit, Pause or Resume, **Run now** (which asks to confirm and shows the run it made), Delete (which asks to confirm), and its runs: slot, trigger, when it ran, outcome, reason and detail, and links to the session or the thread it made; older pages on request.

## Data

The tables `schedules` and `schedule_runs`, and the column `messages.schedule_id`, are in [data-model.md](./data-model.md#schedules); the events in its [catalog](./data-model.md#event-catalog); retention in [Retention](./data-model.md#retention).

## Database cost

| Operation | Cost |
|---|---|
| Waiting | None |
| An owner change | Its transaction, then one `min(next_run_at)` read on `schedules_next` |
| A firing | One read of the due schedules; per schedule, one transaction (the row lock, the run inserts, one update, one event, the action's own writes); then one `min` read |
| Run now | One transaction: the run insert, one event, the action's own writes |
| The Schedules page, `atc schedule`, `atc_schedules` | One read of `schedules`, with the latest slot's run joined for its reason, and the machines and projects for the names the actions show; a schedule's page reads its newest runs through `schedule_runs_schedule` |
| A change of `time_zone` | One update per cron schedule, inside the settings transaction, once |
| Retention | One pass of the nightly job |

## Tests

- **Timing:** the parser accepts and refuses what [Timing](#timing) says, `@every`, `@reboot`, `TZ=` and six fields included; `next` across a spring-forward gap and a fall-back, for a `*`-hour, a `*/1`-hour, a fixed-hour, a dense (`* */1 * * *`, `*/5 1 * * *`, `* 0-23 * * *`), `@hourly` and `@daily` schedule, in `America/New_York`, `Europe/London`, `Europe/Paris` and the half-hour shifts of `Australia/Lord_Howe`, with a next slot after every minute of a fall-back and a firing there that keeps `next_run_at`; the day fields ORed (`0 9 13 * 5`); `at` with and without an offset, in a gap (a half-hour one included), twice-occurring (across a one-hour and a half-hour fall-back), in the past; the settings hook recomputes `next_run_at` in the settings transaction, and a failing hook rolls the settings change back; `timing_text` by table.
- **Timer**, with a fake clock and a store that counts queries: no query while waiting; a poke wakes it; the 60-second cap; a wall-clock jump.
- **Firing**, against the real store (the module's internal tests on Postgres): claim, advance, event and action in one transaction; an existing claim does nothing; a slot less than an hour late fires once and earlier slots are missed; an hour late is missed; the 1,000-row cap and the summary row's `due_at` and `detail`; each gate's skip; the launch rate counting the owner's own launches; a refused action rolls back alone and fails the run; an owner edit between the read and the lock rolls back; a change of `time_zone` committed between the timer's read and the transaction decides the next slot; a PATCH whose row changed between its request and its transaction is checked against the changed row; the inbox notice and its hourly limit; pause and resume skip the paused slots; a pause that commits inside a timing edit leaves no next run, and a resume that races a timing edit or a change of the zone starts on the edited timing in the new zone; the pauses by archive and revoke.
- **Run now:** a manual run beside a slot of the same schedule; two in the same millisecond; on a paused schedule; the gates apply; `next_run_at` does not move.
- **Actions:** a `send` to `coordinator:`, `name:` and `lane:`, and to a handle that is stored as its lane and still reaches it after a rename; the wrapper's schedule line in `atcd`'s delivery test; a `launch` to an unreachable machine stays pending and expires as `launch_expired`; a launch with options to an `atcd` without the feature fails the run; `coordinator` with `if_running` `skip` and `send`, a too-large `send` prompt refused when stored, and at `manual`; a scheduled coordinator is restarted when it ends; `resume` stored by handle and still reaching its lane after a rename, an observed lane and another project's former coordinator refused when stored, each gate (`lane_running`, `send` to a live lane, a worker's limits, a deleted lane), a resume with no provider session ID and with a live holder failing the run, the project's coordinator resumed through `StartTx` and still its coordinator, and the pauses by archive, revoke and retention; the owner's routes and the schedule share one function per action (the routes' existing tests pass unchanged).
- **Access:** every changing route needs the owner's browser session; `atc schedule` and `atc_schedules` list and show, without bodies and prompts; no route of a daemon changes a schedule.
- **Retention:** runs past 90 days, and past the newest 1,000 of a schedule, are deleted.
