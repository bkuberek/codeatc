# Worker protocol

This spec defines how `atcd`, the daemon on each machine, talks to `atc-tower` on the console machine. `atcd` always dials out, over Tailscale HTTPS in a fleet and over HTTP on loopback in local mode: it joins once with a join string, registers for a per-machine credential, opens an epoch, heartbeats every 10 seconds with a resource report, reads a small desired state when a watch stream hints at a new revision, uploads its events in order against a high-water mark, and opens a WebSocket on demand for terminal attach, pane views and live summaries. The console never connects to a machine. The protocol is adapted from RopeShift's plane protocol at commit `a830cb4`, minus work orders, leases, fences and everything above them.

## Launch effort feature

`launch_effort` advertises that atcd applies the optional launch item's `effort` field beside `model`. The console refuses nonempty effort for a machine without it (`409 launch_effort_unsupported`). Daemon launch forwarding, `atc_launch` and `atc launch --effort` carry and validate effort. The project's coordinator summary and role summaries returned by `atc_project` include effort. See terminal.md for values and command flags.


## Sources and deliberate differences

Each part of this protocol names the RopeShift file it mirrors. Code copied from those files keeps a header comment `Copied from RopeShift <path> at a830cb4.`, as [AGENTS.md](../../AGENTS.md) requires.

The code lives in two packages. `internal/protocol` holds every wire type in this spec with its validation, the event catalog's payloads, the join string, the error envelope and the helpers both ends use to read a body and write an answer. `internal/protocol/link` is atcd's HTTP client (`Link`, `Client`): register, open a session, heartbeat, desired state, watch, upload and the relay socket, plus the backoff and `Classify`, which maps each refusal in the table below to atcd's action. The console is built against `protocol`; atcd is built against `protocol` and `link`, and its tests may replace `link.Link` with a fake.

| Part | Mirrors | Deliberate difference |
|---|---|---|
| Join string | `internal/api/joinstring.go` | Prefix `lab-join-1.`; field `console_url` replaces `worker_url`; the console never writes `ca_sha256` |
| Trust | `internal/api/server_link.go` | Production relies on the Tailscale certificate and system roots; pinning stays only for tests |
| Register, open session, heartbeat, desired, watch, upload | `internal/ledger/plane.go`, `internal/api/server/workers.go`, `internal/adapters/workerlink/http.go`, `internal/ports/worker_link.go` | Routes live under `/v1/machines/{id}`; no leases, fences, claims, CI hints, fleet mode, or any of the 14 other worker routes |
| Protocol negotiation | `NegotiateProtocol` in `plane.go` | Same rule (accept the server's version and one behind), numbering restarts at 1 |
| Event identity | `UploadEvent`, `UploadedEventID` in `plane.go` | `seq` runs for the machine's whole life, not per epoch; each event carries a ULID that `atcd` assigns at journaling time |
| Resource report | `ResourceReport` in `internal/ledger/resources.go` | Adds a memory pressure level, disk free and provider CLI versions; drops lane recommendations and caps |
| Error body and codes | `ErrorBody`, `ErrorDetail` in `internal/api/types.go`, `fail` in `server.go` | Same shape; drops fence, lease and approval codes; adds `machine_unreachable`, `seq_gap`, `name_taken`, `name_mismatch` |
| Retry | `retryEvery` in `internal/worker/worker.go` | Exponential backoff with jitter instead of a constant 1 second, because laptops sleep |
| Stale epoch | `cycle` in `internal/worker/worker.go` | One reopen; a second `stale_epoch` within 60 seconds stops `atcd` instead of flapping |
| On-demand WebSocket | No RopeShift equivalent | RopeShift relays panes in-process; `atcd` opens a relay socket only when a viewer exists |

Raw telemetry is not part of this protocol. The console has no OTLP endpoint. Claude Code and Codex send OpenTelemetry to a receiver on the loopback address of their own machine, each `atcd` runs that receiver, and it uploads per-minute rollups as `usage.minute` events (see [metrics.md](./metrics.md#local-otlp-receiver)). `atcd` also reads usage from transcripts and rollouts and reports it as events.

## Transport and trust

In a fleet, the console listens on `127.0.0.1:8741` on the console machine, and `tailscale serve` publishes it under the machine's MagicDNS name on port 443 (`https://console.example.ts.net` in these examples). Every `atcd` call is HTTPS to that URL. In local mode the console and `atcd` share one machine, and `atcd` calls it over HTTP on loopback (below).

Decision: `atcd` verifies the console through the system's roots and does not pin a certificate authority. Reasons:

- `tailscale serve` presents a publicly trusted Let's Encrypt certificate for the MagicDNS name, so system roots already verify it on macOS and Linux.
- The name resolves and routes only inside the tailnet, and WireGuard authenticates the console machine's node key before any TLS byte flows. An attacker needs a tailnet node and a valid certificate for the console's name at once.
- Pinning Let's Encrypt's intermediate breaks on its routine intermediate rotations, and pinning ISRG Root X1 adds nothing over system roots.

The join string format keeps RopeShift's optional `ca_sha256` field, and `atcd` keeps RopeShift's `PinnedTLS` code path so integration tests can run a console with a self-signed authority. An `http://` URL is accepted only for a loopback host: a loopback address, as in RopeShift, or `localhost` or a name that ends in `.localhost` (the `local` provider's default is `codeatc.localhost`), which `atcd` dials at `127.0.0.1` itself, keeping the name in `Host`, rather than asking a resolver that may not know it. The client follows no redirect, reads no proxy from the environment, and requires TLS 1.2 or later.

Spike S3 verified on December 13, 2026 that `tailscale serve` passes WebSocket upgrades and unbuffered `text/event-stream` responses through to the backend ([security.md](./security.md#access-to-the-console)).

## Common rules

These rules apply to every route in this spec.

- Bodies are JSON (`Content-Type: application/json`) of at most 1 MiB, the limit RopeShift's `maxBody` sets. A larger body is refused with 413 `too_large`. The routes of [Attachments](#attachments) are the exception: an upload is a multipart form and a download is the file's bytes.
- Times on the wire are UTC epoch milliseconds (`*_at`, `*_ms`). Durations measured on a machine cross as durations (`age_ms`), and the console dates them by its own clock, as RopeShift's `ResourceReport.AgeMs` does.
- IDs are ULIDs of 26 Crockford base32 characters, generated with RopeShift's `internal/ledger/ulid.go` (copied to `internal/protocol/ulid.go`, with `protocol.NewULID`).
- After registration every call carries `Authorization: Bearer <credential>`. Calls after session open carry the epoch: in the body as `epoch` for `POST`, and in the `Lab-Epoch` header for `GET` and WebSocket upgrades.
- A credential opens the routes of its own machine only. A request whose `{id}` is not the machine of its credential, one whose credential is unknown, replaced or revoked, and one with no credential, all answer `401 bad_credential`, and none says which of these it was. The daemon routes ask for neither the `Tailscale-User-Login` header nor an `Origin`: `atcd` on a tagged machine carries no identity header ([security.md](./security.md#access-to-the-console)). A database that cannot answer is `503 unavailable` and never `bad_credential`, so an outage cannot make a daemon forget its credential.
- An error answers `{"error": {"code": "...", "message": "...", ...}}`, with the optional fields `worker_protocol`, `oldest_protocol`, `newest_protocol`, `high_water` and `retry_after_ms` where a code below names them. `high_water` is present on `seq_gap` even when it is 0. A code that asks `atcd` to wait also sets the `Retry-After` header in whole seconds. A message never repeats a token, credential or join string.
- A body over the limit never leaves `atcd`: its client refuses it locally with the same `too_large` error, so the rule in the table below applies whether the console or the client says it. A request body is read with unknown fields accepted, so an `atcd` one version ahead still talks to this console.
- **No null character in a body.** A JSON string of a request body, a key or a value at any depth, that holds the escape `\u0000` is `400 invalid` before any route reads it (`DecodeBody`, `DecodeJSON`): Postgres refuses a null character in text and in `jsonb`, so a route that stored one answered `500 internal`, which `atcd` retries. The refusal names no field and repeats nothing of the body. A route may refuse more of a field (a control character, a length); no route takes a null. **`atcd` never sends one**: it replaces each `\u0000` with U+FFFD (`protocol.ScrubNUL`) in the data of an event before it journals it and in every request body before it sends it, so a null character in a discovery title, a path or an event payload read from the machine cannot make a heartbeat snapshot or an upload batch `400 invalid` (which would wedge the upload, as `atcd` resends the same batch). The console keeps its refusal for any other client.

The error codes and what `atcd` does with each:

| Status | Code | `atcd` action |
|---|---|---|
| 400 | `invalid` | Log, drop the request, and do not retry it unchanged |
| 401 | `bad_credential` | Stop all calls, keep running sessions, and log "machine credential refused: join again" |
| 401 | `bad_join_token`, `join_token_expired`, `join_token_revoked` | Exit `atcd join` with status 2 |
| 404 | `not_found` | The relay or route target is gone; drop it |
| 409 | `join_token_used`, `name_taken`, `name_mismatch` | Exit `atcd join` with status 2 |
| 409 | `stale_epoch` | Open a new session once (see [Epochs](#open-a-session-and-negotiate)) |
| 409 | `seq_gap` | Resend events from `high_water + 1` |
| 413 | `too_large` | Halve the batch and resend |
| 426 | `protocol` | Exit with status 3 and log both versions |
| 429 | `too_many_attempts` | Wait `Retry-After` seconds |
| 409 | `command_unconfirmed` | A slash command may already have been submitted; do not automatically retry. Inspect with `atc screen`, then use `atc answer -key Enter` only if the command text is still there; the message survives HTTP/CLI serialization and carries no retry hint |
| 409 | `ambiguous` | A name addressed two sessions of a send: tell the sender, which uses `lane:` or `@<machine>` |
| 429 | `limit_reached` | A guard refused a send: tell the sender, with the time to wait |
| 409 | `undeliverable` | The recipient of a send cannot receive messages: tell the sender |
| 409 | `paused` | A kill switch refused a coordinator's launch: tell the caller ([coordinators.md](./coordinators.md#kill-switches)) |
| 403 | `approval_required` | A supervised launch needs owner approval; tell the caller and do not hold other approved queued launches |
| 409 | `approval_closed` | The owner decided an approval that is no longer pending (console route only) |
| 503 | `unavailable` | The database is unreachable; wait `Retry-After` (5 seconds) |
| 500 | `internal` | The console failed in a way it will not describe; back off and retry as for any failed call |

An answer that is no error body, such as a 502 from the proxy in front of the console, reads as `unavailable` when its status is 500 or above and as `internal` otherwise. An unreachable console, a trust failure and any code this table does not list are failed calls: back off and retry.

A request whose connection closes before the console answers (the caller gave up, or a console that stops closed it) gets no answer, because none could arrive: the console logs it at debug level and never as `internal`, which is for failures of its own. That holds for the owner's routes too.

## Join tokens and the join string

You create a join token in the console UI or with `atc machine token --name <machine>`; both call an owner route. A join token names the machine that may use it.

`POST /v1/join-tokens` (owner session required):

```json
{"machine_name": "beta", "expires_in_ms": 86400000}
```

`expires_in_ms` defaults to 3,600,000 (1 hour, as the [security spec](./security.md#daemon-credentials) requires; RopeShift's default is 24 hours) and must be between 1 and 2,592,000,000 (30 days, RopeShift's `MaxJoinTokenLifetime`). The answer is `201`:

```json
{"id": "01JF3...", "join_string": "lab-join-1.eyJ...", "expires_at": 1765700000000}
```

The token is `<grant_id>.<secret>`, where the secret is 32 random bytes in unpadded base64url. The console stores only the SHA-256 digest of the secret. `POST /v1/join-tokens/{id}/revoke` answers `200 {"id": "..."}`, and `409 join_token_used` when a machine already registered with it.

The join string is `lab-join-1.` followed by the unpadded base64url of exactly this object, decoded with unknown fields refused and at most 4,096 bytes long:

```json
{"console_url": "https://console.example.ts.net", "token": "01JF3....<secret>"}
```

An optional `"ca_sha256"` (64 lowercase hex characters) is accepted only with an `https://` URL. The console writes `console_url` in its one normalized form, as RopeShift's `CheckWorkerURL` does: the host in lowercase with its port (`https://console.example.ts.net:443`), and `http://localhost` spelled as `http://127.0.0.1`. The token's secret is 43 base64url characters, and a machine credential has the same form. Parsing errors follow `ParseJoinString` in RopeShift: they say what is wrong and never echo the string. `atcd join` reads the string from the `ATCD_JOIN` environment variable or its single argument, never both.

## Register

`atcd join` generates the machine ID itself, so a retry after a lost answer is the same registration, as in RopeShift's `Registration`.

`POST /v1/machines/register` (no bearer):

```json
{
  "join_token": "01JF3....<secret>",
  "machine_id": "01JF4...",
  "name": "beta",
  "os": "linux",
  "arch": "amd64",
  "labd_version": "0.1.0"
}
```

`name` is the short host name, lowercase, matching `^[a-z][a-z0-9-]{0,31}$`, and a new machine never takes `auto` or `any`, the words a launch names instead of a machine ([coordinators.md](./coordinators.md#automatic-placement)). The answer is `200 {"machine_id": "01JF4...", "credential": "<43 base64url characters>"}`. The console stores the credential's SHA-256 digest only.

Rules, copied from RopeShift's `registerWorker`:

- A token whose grant names another machine name is refused with `409 name_mismatch`.
- A name held by another, unrevoked machine is refused with `409 name_taken`. You revoke the old machine first with `POST /v1/machines/{id}/revoke`.
- The same `machine_id` may register again with the same token, and receives a new credential, until it opens its first session or the token expires.
- Wrong, expired or revoked tokens count as failed guesses, and so does a token that is not of the form `<grant_id>.<secret>`. A token another machine used, a name mismatch and a name taken do not, because the guesser then knew the token. Behind `tailscale serve` every request arrives from `127.0.0.1`, so the limit is global instead of per address: the 10th failure within 15 minutes starts a lockout of 15 minutes, in which `register` answers every request, a good token too, with `429 too_many_attempts` and `Retry-After` set to the time left (900 at the start). Failures older than 15 minutes do not count, the lockout lives in memory, and a console restart ends it.
- The console checks the limit before it reads the body, and a refusal never repeats the token.

`atcd` writes the credential alone to `~/.local/state/atcd/credential` and `console_url`, `ca_sha256`, `machine_id` and `name` to `~/.local/state/atcd/identity.json`, both with mode `0600` in a `0700` directory. A second `atcd join` on a machine that has either file exits with status 2 and changes nothing.

## Open a session and negotiate

Each `atcd` process start opens a new epoch. The console increments `machines.epoch` in one transaction, so any older process becomes stale at that commit.

`POST /v1/machines/{id}/sessions`:

```json
{
  "protocol": 1,
  "labd_version": "0.1.0",
  "manifest": {
    "hostname": "beta",
    "os": "linux", "os_version": "Ubuntu 24.04", "arch": "amd64",
    "tmux": {"present": true, "path": "/usr/bin/tmux", "version": "3.4"},
    "providers": [
      {"provider": "claude", "present": true, "path": "/home/user/.local/share/mise/shims/claude", "version": "2.1.300", "sign_in": "signed_in"},
      {"provider": "codex", "present": true, "path": "/home/user/.local/share/mise/shims/codex", "version": "0.80.0", "sign_in": "unknown"}
    ]
  },
  "features": ["handles", "launch_options", "terminals", "tmux_rename", "owner_override"]
}
```

`features` (optional, from release A2) names what this `atcd` (and the `atc` of its release) can handle beyond protocol 1's items:

| Feature | Means | Without it |
|---|---|---|
| `handles` | `atc` and `atcd` accept `handle:` addresses and handles where they take a lane ([terminal.md](./terminal.md#session-handles)) | Wrapper lines name senders by `name:` or `lane:` (below) |
| `launch_effort` | A launch item with nonempty `effort` | `409 launch_effort_unsupported` |
| `launch_options` | The launch item's `add_dirs` and `codex_config` ([terminal.md](./terminal.md#launch-options)) | A launch with options is refused, `409 launch_options_unsupported` |
| `terminals` | The `terminals` and `terminal_closes` items and terminal relays ([terminal.md](./terminal.md#machine-terminals)) | Opening a terminal is refused, `409 terminals_unsupported` |
| `tmux_rename` | The `tmux_renames` item ([terminal.md](./terminal.md#session-naming)) | No rename is sent; the sessions keep their names |
| `owner_override` | A launch item with `owner_override` is taken while the machine reports no capacity ([terminal.md](./terminal.md#owner-override)) | The owner cannot launch over the machine's safeties: the console refuses with the block `labd_outdated` |
| `work` | `work` relays, `BEADS_ACTOR` on launches of a Beads project, and `atc progress` on the local socket (release A5, [work.md](./work.md#reading)) | The Work view says the tracker machine's `atcd` must be upgraded, and asks it for no relay |
| `files` | `files` relays (release F2, [files.md](./files.md)) | The Files view answers `409 files_unsupported` for the machine |
| `roles` | A launch item whose `role` is a project role's slug (release A7, [roles.md](./roles.md#role-launches)) | A role launch is refused, `409 roles_unsupported` |
| `terminal_files` | The `file_deliveries` item: fetch the owner's files of a delivery and type their paths into a pane (release F4, [terminal.md](./terminal.md#files-from-the-browser)) | The terminal page's Add photo and Add file are off, and the route refuses `409 terminal_files_unsupported` |
| `folders` | A launch item's `folder` and `folders`, a registry project's `folders`, a `files` tracker read rooted in a folder, and `folder` relays (release A6, [folders.md](./folders.md)) | A launch with folders is refused, `409 folders_unsupported`; Check says the machine's `atcd` must be upgraded |
| `provider_login` | `providers` and `login` relays: checking the provider CLIs now and signing one in from the browser ([terminal.md](./terminal.md#provider-sign-in)) | Refresh and Sign in on the machine's Subscriptions panel are off, and the routes refuse `409 login_unsupported` |
| `checkouts` | The report's `checkouts` and `clone` relays (release P6, [Heartbeat](#heartbeat)) | The machine's checkouts are `unknown`, and Clone here refuses `409 clone_unsupported` |
| `all_permission_modes` | A launch item's `permission_mode` beyond Claude's `default`, `acceptEdits`, `plan` and `bypassPermissions` and Codex's `default`, `full_auto` and `bypass` ([terminal.md](./terminal.md#launch-command)) | A launch with another mode, its own or the project's, is refused, `409 permission_mode_unsupported` |
| `command_enter` | The pane relay's `command_enter` frame: a guarded Enter on a command left unsent ([terminal.md](./terminal.md#slash-command-input)) | The console sends no key to settle a command left unsent, and notifies instead |
| `idle_worker_stops` | Conditional automatic idle stops: fresh-state guarding and persistent worktree retention ([Conditional idle stops](#conditional-idle-stops)) | The console sends no automatic idle-stop item; explicit owner stops are unaffected |

The console keeps the list of the machine's current session in memory and in `manifest` (as `features`), and ignores a name it does not know. The protocol number does not change: an `atcd` without the field gets no item it cannot apply, and an older console ignores the field.

`sign_in` is `signed_in`, `signed_out` or `unknown`, as in RopeShift's `SignIn.Status`; only the status crosses the wire, never an account. The answer is `200`:

```json
{
  "epoch": 7,
  "protocol": 1,
  "heartbeat_ms": 10000,
  "desired_rev": 4182,
  "events_high_water": 9311,
  "server_time_ms": 1765690000000,
  "summary_interval_ms": 2000,
  "pane_interval_ms": 200
}
```

Negotiation copies `NegotiateProtocol`: the console accepts `[max(server - 1, 1), server]` and refuses anything else with `426 protocol`, naming `worker_protocol`, `oldest_protocol` and `newest_protocol`.

The console negotiates before it judges anything else of the body, so a daemon of another protocol hears `426` whatever else it wrote differently, and the heartbeat negotiates the same way. The manifest is for display: the console stores it as it came, and a value in it that this console does not know (a sign-in status, say) is logged and does not stop the session from opening.

If `atcd`'s local journal holds no events (a new or wiped state directory), it starts numbering at `events_high_water + 1`. `atcd` applies this rule at every session open, in two forms that the spec leaves open:

- **The journal is behind the mark.** When `events_high_water` is greater than the newest sequence number the journal ever gave (a journal restored from an older copy), the next event is numbered `events_high_water + 1`. Numbering below the mark would make the console skip the event as already processed.
- **The journal never had a session.** Discovery starts before the link does, so a new journal usually holds a few events when the first session opens, and none was ever sent. `atcd` renumbers them above the mark, keeping their IDs, in the same transaction that opens the journal for numbering. A journal that has had a session is never renumbered: its numbers are the console's.

The journal belongs to one machine ID. When `atcd run` finds a journal of another machine (the owner revoked the machine and joined it again, so the console knows it by a new ID), it moves the file aside as `journal.db.replaced-<time>` and starts a new one: those events are not the new machine's.

Stale epochs: any call that carries an epoch lower than the machine's current one answers `409 stale_epoch`. `atcd` opens a new session once. A second `stale_epoch` within 60 seconds means another `atcd` process for this machine is running, so `atcd` exits with status 4. A local `flock` on `~/.local/state/atcd/atcd.lock` prevents two processes on the same machine, and an `atcd` that cannot take it exits with status 4 as well. Every call of an epoch that sees `stale_epoch` ends that epoch, so the calls in flight when another process takes over count as one stale epoch and not several.

## Heartbeat

The heartbeat is the liveness proof, the resource report and the revision exchange, as in RopeShift's `Heartbeat`. `atcd` sends one every `heartbeat_ms` (10 seconds).

`POST /v1/machines/{id}/heartbeat`:

```json
{
  "epoch": 7,
  "protocol": 1,
  "nonce": "01JF5...",
  "desired_rev": 4182,
  "events_through": 9311,
  "report": {
    "interval_ms": 10000,
    "age_ms": 140,
    "machine": {
      "cores": 16,
      "load_1": 2.4, "load_5": 1.9, "load_15": 1.5,
      "memory_total_bytes": 68719476736,
      "memory_available_bytes": 41231686041,
      "memory_pressure": "normal",
      "memory_pressure_some_avg10": 0.0,
      "memory_pressure_some_avg60": 0.1,
      "cpu_used_pct": 18.4,
      "swap_total_bytes": 8589934592, "swap_used_bytes": 268435456,
      "cpu_pressure_some_avg10": 2.1, "cpu_pressure_some_avg60": 1.8,
      "io_pressure_some_avg10": 0.4, "io_pressure_some_avg60": 0.6,
      "cpu_pressure_some_avg300": 1.0, "io_pressure_some_avg300": 0.5,
      "cpu_model": "AMD Ryzen 7 5800X 8-Core Processor",
      "top_processes": [{"name": "node", "cpu_pct": 180.4}, {"name": "codex", "cpu_pct": 30.0}],
      "cpu_throttled": false,
      "uptime_ms": 1036800000,
      "volumes": [
        {"path": "/home/user", "roles": ["home", "worktrees"], "free_bytes": 812000000000, "total_bytes": 1000000000000},
        {"path": "/srv/src/example-repo", "roles": ["projects"], "free_bytes": 1200000000000, "total_bytes": 4000000000000}
      ]
    },
    "providers": [
      {"provider": "claude", "present": true, "version": "2.1.300", "sign_in": "signed_in"},
      {"provider": "codex", "present": true, "version": "0.80.0", "sign_in": "signed_in"}
    ],
    "sessions_running": 3,
    "capacity": {"available": true, "reasons": []},
    "warnings": ["otlp_unavailable"],
    "parse_rejects_1h": 2,
    "checkouts": [
      {"project_id": "01JF5...", "repository_id": "01JF6...", "path": "/home/user/development/example/acme",
       "state": "ready", "checked_age_ms": 61000}
    ]
  }
}
```

The `report` is absent when nothing was measured since the last answered heartbeat. `warnings` and `parse_rejects_1h` are absent when there is nothing to say: `warnings` holds the machine warnings that [metrics.md](./metrics.md#console-dashboard-fields) lists for the Fleet panel (`otlp_unavailable`, `telemetry_content_enabled`, `watch_degraded`, `untested_version`) and `env_refused` (`atcd` refuses `~/.config/atcd/env`, so the sign-in checks are `unknown` and subscription detection waits: [terminal.md](./terminal.md#environment); raised and cleared by the provider probe and by each recheck, and naming no value), and `parse_rejects_1h` counts the records discovery rejected in the last hour. They are the carrier the Fleet chart needs.

The heartbeat also carries the session snapshot that the [session discovery spec](./session-discovery.md#report-to-the-console) calls `sessions.snapshot`: a `"snapshot": {"sessions": [<row>, ...]}` field with one row per live session, in that spec's field list (the Go type is `protocol.SessionRow`). `lane_id` is `null` for an observed row that has no assignment yet, and `messaging` is an object (`socket_path`, `peer_protocol`, `peer_features`). `atcd` includes it in the first heartbeat of each epoch and then every 30 seconds (every third beat). The snapshot is state, not history, so it travels in the heartbeat and is never journaled. The console ends every lane of this machine that is live in its tables but absent from the snapshot, with `end_reason` `exited`.

How the console applies a snapshot:

- It applies each row as it applies a `session.updated` row report ([Event upload](#event-upload)), in one transaction with a savepoint per row: a row the console refuses (a lane of another machine, a malformed value) is logged and skipped, and the other rows stand.
- The store rechecks `state_at` under the session row lock. Stale and equal timestamps cannot replace a newer live state, including a snapshot racing with an upload. The initial process-sourced `starting` exception below remains explicit.
- A snapshot is not part of the journal's order, so it fills in and never moves a lane backwards. It binds a provider session ID that a lane lacks but never starts a new generation from a different one (a row report does), and it moves a state only when the row's `state_at` is newer than the stored one, except for the initial process-sourced `starting` state described below and the end of a compaction (a row of the same live state whose reason is no longer `compacting`, applied as in [Event upload](#event-upload)).
- A provider-derived live state (`registry`, `transcript`, or `rollout`) replaces the initial process-sourced `starting` state even when its source timestamp precedes `session.launch_started`. This applies to uploads and snapshots: discovery can report before the launch fact and keep the same task timestamp for an entire turn. The console dates this transition at least one millisecond after `starting`; subsequent transitions use the usual timestamp ordering. Ended lanes remain ended; an ended lane and its observed replacement are never merged.
- A launch that has not started has no process, so it is not live in the sense of the absence rule and the snapshot cannot end it. A snapshot row for a managed lane in state `pending` changes nothing: the `session.launch_started` fact settles it.
- A lane that changed in the last 15 seconds is spared by the absence rule, because the snapshot may have been taken before that change (a `launch_started` upload that overtook the heartbeat is the usual case). The next snapshot, 30 seconds later, decides.
- A row names its lane or its process. Once a live lane has a process key, a row naming the lane must match that key, even for the same provider; a different PID or process start time is refused for updates, ends, and snapshots, except for an explicit managed process handoff as described below. Pending launches have no process key until `session.launch_started`. A row whose lane is another machine's is refused, and so is a row of another provider than its live lane's: a lane runs one provider, so the row is about another process, such as an agent CLI that the lane's session started in its own pane, and it must neither move the lane nor end it. A row whose lane is unknown, or ended and observed, is matched by its process key, and a process no live lane owns starts a new observed lane, which the answer assigns. So a lane that the absence rule ended in error comes back with a new lane ID, and `atcd` takes the assignment, though the session it names still reports the old lane: the console is the authority, and the session reports under the new lane from then on, as a new one (its row, its provider session and its usage again). The old lane is never taken back. A managed lane that ended never comes back: the console relaunches it, the daemon does not revive it. The one exception is a managed lane the console ended as gone (`end_reason` `process_gone` or `exited`) while its process still runs: a row that is no end, of the lane's provider and with the lane's own process key, shows the process outlived its lane, and the console adopts the process as a new observed session, with `replaces` naming the ended lane, as below, so the session can be messaged again. The new session takes the ended lane's project (a managed row names none), its name when the row has none, and a handle derived from the ended lane's, which that lane keeps, so it takes the first free suffix (`<handle>-2`, [terminal.md](./terminal.md#session-handles)); the ended lane stays ended, and the console logs the adoption. The adopted session keeps the launch's ownership: the ended lane's `coordinator_lane_id`, and its role when that is `worker` or an on-demand role a coordinator launched; any other role (a coordinator, a standing role) becomes `driven`, as for any observed session, because the owner restarts or adopts those. The console also proves the lineage without a stored link: an observed session descends from a launch when an ended managed lane of the same machine has its provider and process key, ended as gone (`process_gone` or `exited`) with no stop requested, and was created before it. The coordinator rules of [coordinators.md](./coordinators.md#how-the-console-applies-this) (stop, command, screen, answer), the kill switches and the idle-worker safeguard read the lineage only while the session still holds the launch's role and coordinator: the owner may give it another role, or release it, and it is the owner's then. A session that an older console adopted as `driven` is the launch's again once migration `0039` gives it the launch's role and coordinator ([data-model.md](./data-model.md#idle-worker-tracking)); both rows keep the process key, so this holds across restarts of `atcd` and of the console. An adopted session that the absence rule ends while its process runs is seen again like any process no lane owns, with a new lane ID, and its new observed lane takes the launch's ownership from the lineage, as the first adoption did, when the newest observed session of that process since the launch still held it; one the owner gave another role or released is discovered `driven` with no coordinator, so the absence rule never undoes the owner's choice. The rules that read a lineage read the newest one, by its end time. A lane that had a stop requested (whatever its end reason), a failed launch or a revoked machine is not taken back, because a row of its process can be older than its end. A managed lane the console does not know at all (its database was restored from a backup older than the launch) is matched by its process key like an unknown observed lane: the console adopts the process as a new observed session and assigns its lane, with `replaces` naming the managed lane the row reported, and `atcd` reports it as observed under that lane from then on, keeping the lane in `lanes.json` over the pane's `@lab_lane`, so a restart of `atcd` does not bring the unknown lane back.

A managed live row can carry `replaces_process: {"pid": 100, "process_started_at": 1762622772000}`. This is the daemon's attestation that the previous owner is gone from a successful process scan, or is an unbound launch wrapper that is the pane process and an ancestor of the sole provider session in that pane. The row must match the live managed lane's provider, launch ID, console socket, and pane identity (`@window.%pane`, independent of session renames); the replaced process key must equal the stored key. The generation must match, or be the next generation with a different nonempty provider conversation ID; uploads then apply that conversation change normally, while snapshots still leave generation changes to the journal. Ends cannot replace a process. The console updates the key atomically before applying the row; it preserves the lane, role, launch attribution, and generation when the provider conversation is unchanged. A subsequent end or update of the previous key is refused. Repeated handoff rows are idempotent, including snapshots. The daemon persists the attestation with the lane cache so a restart does not lose an unacknowledged handoff. Missing or ambiguous evidence refuses a handoff; sharing a working directory or pane alone is insufficient.

A change of the machine's capacity (the `capacity.available` of the report, or a `machine.availability_changed` fact) moves its desired revision, because `accept_launches` follows the capacity.

Because of that last rule, `atcd` never sends a snapshot that may be partial. The session source (`daemon.SessionSource`, which session discovery implements) says whether its snapshot is complete, and `atcd` sends none until the source has finished a first discovery cycle, and none while it says it lost sight of the machine; the snapshot stays due, and goes in the first heartbeat after the source says it is complete. Session discovery says so once its first whole cycle has read the process table and every tmux socket, and says no again while the process table cannot be read; it answers the heartbeat from the cycle before and never waits for one that is running, so a heartbeat is never late because `ps` is slow. A snapshot with a malformed row is not sent either, and the row is logged: leaving the row out would end its lane. An `atcd` that has no source never sends a snapshot. An empty snapshot is sent as `{"sessions": []}`.

`atcd` also keeps a snapshot in the journal's order: it takes the snapshot and sends the heartbeat under one lock, which each upload holds while it is sent, so the console has applied a snapshot before any event journaled after the snapshot was taken reaches it. Session discovery publishes a cycle's snapshot before it journals the cycle's events, so with the lock no event reaches the console ahead of a snapshot older than the event. Without the lock, the `session.ended` of a session that the snapshot still lists could arrive first, and the snapshot, whose row then names an ended observed lane, would start a new lane for the process that just ended.

`events_through` is the newest sequence number the console confirmed to this `atcd`: the `events_high_water` of the session open, then the `high_water` of each upload answer. The report's `interval_ms` is the heartbeat interval the console asked for. `atcd` measures the machine once per interval, in a loop of its own, so that each heartbeat carries a report no older than one interval, and keeps the report until an answer to a heartbeat that carried it has an empty `report_error`.

Field rules for the report:

- `memory_pressure` is `normal`, `warn`, `critical` or `unknown`. On Linux it comes from `/proc/pressure/memory` (`some avg10` below 10 is `normal`, 10 to 40 is `warn`, above 40 is `critical`), and `memory_available_bytes` from `MemAvailable` in `/proc/meminfo`. On macOS it comes from `sysctl kern.memorystatus_vm_pressure_level` (1 `normal`, 2 `warn`, 4 `critical`), and `memory_pressure_some_avg10` is absent. Unverified: the sysctl answers on macOS 12.7.
- The readings of [machine health](./metrics.md#machine-health) are optional, and each is absent when the machine cannot give it, never zero: `cpu_used_pct`, `swap_total_bytes` and `swap_used_bytes`, `memory_pressure_some_avg60`, `cpu_pressure_some_avg10` and `_avg60`, `io_pressure_some_avg10` and `_avg60`, and `uptime_ms`. metrics.md's [Readings](./metrics.md#readings) gives each one's source on Linux and macOS. `cpu_used_pct` is absent from the first report after `atcd` starts, which has no earlier measurement to compare with; the pressures are absent on macOS and on a Linux kernel without `/proc/pressure`, each one apart when only its own file is missing. A swap of zero bytes is a measurement (the machine has no swap), sent as `0`. They sit in the report's `machine` section and not in the live summary's `machine` part, which keeps load and memory only ([On-demand relay WebSocket](#on-demand-relay-websocket)). A report whose `cpu_used_pct` or a pressure is outside 0 to 100, or whose swap or uptime is negative, does not validate.
- The CPU readings (release G42) are optional too, each absent when the machine cannot give it, and `atcd` reads them from files and sysctls only, never by starting a process:
  - `cpu_pressure_some_avg300` and `io_pressure_some_avg300`: the `avg300` of the same `some` lines, absent where the kernel's line has none; 0 to 100.
  - `cpu_model`: on Linux the first `model name` of `/proc/cpuinfo` (`Hardware`, else `Model`, on Arm boards), on macOS `machdep.cpu.brand_string`, read once when `atcd` starts; printable ASCII, runs of spaces as one, at most 96 bytes (`protocol.CPUModel`).
  - `performance_cores` and `efficiency_cores`: macOS only, the logical CPUs of `hw.perflevel0` and `hw.perflevel1` (an Intel Mac has neither); 0 to 4096.
  - `top_processes`: Linux only, at most three `{"name", "cpu_pct"}`, busiest first. `atcd` reads `/proc/<pid>/stat` of every process at each sample and sums, per name, the user and system time since the previous sample as a share of one thread. A process that is new since the previous sample (its pid was not there, or its start time changed, which is a reused pid) started inside the interval, so all its ticks belong to it: they count from its start, never more than the interval holds, so a process the previous pass missed cannot count its whole lifetime. A name whose sum is above 409600 (4096 threads, `protocol.MaxProcessCPUPct`) is dropped. The console, for its part, drops a top process that is out of bounds (`protocol.MachineReadings.CleanTopProcesses`) and keeps the rest of the report. Shares are in clock ticks of 100 a second (200 is two threads' worth); `atcd` keeps names at 1% or more, rounded to one decimal. The name is the kernel's short name of the program (`comm`, the second field of `stat`), never its arguments: `atcd` reads no `cmdline`, because arguments can hold prompts. A name is printable ASCII, runs of spaces as one, 1 to 32 bytes (`protocol.ProcessName`); a name with nothing printable is left out. The first report after `atcd` starts has none.
  - `cpu_throttled`: Linux only, whether a thermal throttle counter (`/sys/devices/system/cpu/cpu*/thermal_throttle/core_throttle_count` and `package_throttle_count`, which Intel CPUs have) rose since the previous sample; absent where there is none, and from the first report.

  A report whose CPU readings break these bounds does not validate.
- `volumes` lists the filesystems of the machine's working directories, in this order: the home directory (role `home`); the worktree root that desired state names (`worktree_root`, [Configurable worktree roots](#configurable-worktree-roots)), else `~/development/.worktrees` ([terminal.md](./terminal.md#worktrees)), or its nearest existing parent while it does not exist (role `worktrees`); and each checkout and folder path that the project registry of desired state gives this machine ([Desired state](#desired-state), `projects`), in the registry's order (role `projects`), at most 64 distinct paths. A path that does not exist is skipped. Paths on one filesystem (the same device, as `stat` gives it) make one volume with the path of the first of them and each of their roles once, so a home that holds the worktrees and the checkouts is `{"roles": ["home", "worktrees", "projects"]}`. A report holds at most 8 volumes, the first in that order, and a report with more does not validate. `free_bytes` is the space an unprivileged user can still write (`f_bavail`) and `total_bytes` the filesystem's size (`f_blocks`), each times `f_bsize`, from `statfs`. The disk part of a measurement has 2 seconds: when it has not finished (a network filesystem that does not answer), the report carries the volumes of the last disk part that finished, none before the first, and `atcd` starts no other disk part until the late one returns. A home directory that cannot be read is an error of the sample, as before.
- `sessions_running` counts the rows of session discovery's newest snapshot that have not ended: the Claude Code and Codex sessions on the machine, managed and observed ([session-discovery.md](./session-discovery.md#report-to-the-console)). It counts no other process, and the report lists none.
- An older `atcd` sends none of the optional readings and only the roles `home` and `worktrees`, and the console treats each missing reading as unknown. An older console reads the report without them: decoding ignores a field it does not know, and the stored report keeps only the fields its types have.
- `capacity.available` is false when any of these holds, and `reasons` lists each: `memory_low` (available memory below 4 GiB, a constant of `atcd`; the console's own floor for new workers is the `memory_floor_bytes` setting, [coordinators.md](./coordinators.md#how-the-console-applies-this)), `memory_pressure` (level `critical`), `disk_low` (the home volume has less than 10 GiB free), `tmux_missing`.
- Provider versions come from `<path> --version`, with a 10-second timeout, in the provider pass that runs at session open and then every 10 minutes. `atcd` keeps a version it read while the binary is the same (its path after symbolic links, its size and its modification time) and the reading is less than an hour old, so a pass, a recheck or a `providers` relay asks again only after an upgrade or an hour; a mise shim that stays the same file across an upgrade shows the new version within the hour. The version is the first version number of the output, kept only when it is at most 32 characters, a digit first, then only ASCII letters, digits, `.`, `+` and `-` (`protocol.CLIVersion`); anything else, a failed or timed-out run and a CLI that prints none are an unknown version: the provider has no `version`, it is not an error, and the next pass asks again. The same pass finds tmux (`tmux -V`) and asks each provider whether it is signed in, with the commands of [terminal.md](./terminal.md#launch-flow) (`claude auth status`, `codex login status`; the exit status is all `atcd` reads, and an exit with a message that the subcommand does not exist is `unknown`, not `signed_out`). The sign-in check runs in the agents' environment ([terminal.md](./terminal.md#environment), steps 1, 3 and 4), so it reads the credential root (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`) the agents use; while `atcd` refuses the env file it is `unknown`, and the report carries the warning `env_refused`. The version and tmux checks run with the base variables, `LANG` and the tool directories as `PATH` only ([terminal.md](./terminal.md#environment), steps 1 and 3, `agentenv.Policy.Base`): never the env file, the SSH agent or the rest of `atcd`'s own environment, which may hold secrets. `atcd` looks for the tools in the directories that [terminal.md](./terminal.md#environment) gives a launched session (the mise shims first), then in its own `PATH`: a service manager starts it with a bare one. Each provider of the report carries `checked_age_ms`, how long before the measurement that provider was last asked (optional: an older `atcd` sends none, and the console then shows no check time); a `providers` relay or the end of a `login` relay asks again at once ([terminal.md](./terminal.md#provider-sign-in)). The macOS memory figures are `hw.memsize` for the total and, for `memory_available_bytes`, the free, inactive and speculative pages of `vm_stat` (the counterpart of `MemAvailable`).
- `checkouts` (from release P6, with the feature `checkouts`) says what is at each repository's path of the project registry ([Desired state](#desired-state), `projects`), in the registry's order, at most 256 entries (a report with more does not validate): `project_id`, `repository_id`, `path` (the registry's), `state` and `checked_age_ms` (how long before the measurement `atcd` looked). `state` is `missing` (nothing at the path, an empty directory, or a directory that holds nothing but other checkouts of the registry nested below it and the directories that lead to them, at any depth, as a workspace holds its parts: a clone can go there; a file anywhere on the way makes it `not_repository`), `not_repository` (a file, or a directory that is not the top of a Git work tree, such as a plain directory inside another repository's checkout: `git -C <path> rev-parse --show-toplevel` fails or names another directory), `different_remote` (a work tree none of whose remotes, `git -C <path> config --get-regexp '^remote\..*\.url$'`, names the repository: the path of the URL, owner and name with any subgroups, compared without case, scheme, host, user, password or `.git`), `ready`, or `unknown` (Git could not run or did not answer within 10 seconds). Only the state crosses the wire: never a remote URL, which may carry a credential. `atcd` checks every repository of the registry, one at a time, when a desired state changes the registry, every 5 minutes, and at once after a clone; the report carries the last check of each. It is absent from an `atcd` without the feature, before its first check, and while the registry has no repository.
- `worktrees` says what the worktree root holds (the root that desired state names, else `~/development/.worktrees`): `count`, the Git worktrees below it (directories whose `.git` is a file, at most 4 levels down, links not followed, the root itself reached through a link as on macOS), `bytes`, the disk space their files take (allocated blocks), `partial` when the count ran out of its 30 seconds (the numbers are then at least what they say; `atcd` finds every worktree before it sizes any, so usually only `bytes` falls short), and `checked_age_ms`, how long before the measurement `atcd` counted. `atcd` counts once desired state names the root, every 15 minutes, and at once when the root changes; the report carries the last count. It is absent from an older `atcd` and before the first count. `atc hosts` shows it ([coordinators.md](./coordinators.md#tools)), so worktrees that cleanup keeps are seen early.
- When the machine's capacity flips between available and unavailable, `atcd` journals a `machine.availability_changed` event, and it journals one for a machine that is unavailable at its first measurement (the console assumes a machine is available until told otherwise).

The answer is `200`:

```json
{
  "nonce": "01JF5...", "server_time_ms": 1765690010000, "desired_rev": 4190, "report_error": "",
  "lanes": [
    {"pid": 51200, "process_started_at": 1765600000000, "lane_id": "01JFA...", "generation": 1},
    {"pid": 51377, "process_started_at": 1765600412000, "lane_id": "01JFB...", "generation": 1, "replaces": "01JF2..."}
  ]
}
```

`lanes` assigns lane IDs to observed sessions. The console assigns a lane the first time it sees a row with no `lane_id`, keyed by `(machine, pid, process_started_at)`, and returns the assignment in every heartbeat and upload reply until a later row from `atcd` carries that `lane_id`. The answer holds one assignment per process: a newer assignment of a process replaces the older one, and an assignment is withdrawn when its lane ends, whether a row ended it or the console did (the duplicate that a `session.launch_started` ended, a lane the absence rule ended). `atcd` hands the valid assignments of every answer to its session source, which keeps them in `~/.local/state/atcd/lanes.json` and reports under them from then on ([session-discovery.md](./session-discovery.md#inside-atcd)): the file is a cache that lets a restart report the same lane at once, never the authority, and one writer owns it. Managed sessions never need an assignment: their lane ID is in the launch item and in the tmux session option `@lab_lane`. `replaces` is set only when the console adopts a managed lane it does not know, or the process of a managed lane it ended while the process ran: it names the lane the row reported, and `atcd` then reports the session as observed under the assigned lane. Every other assignment leaves it out, and it never moves a managed session: `atcd` keeps the lane of a session that is managed by its pane or by a launch it was told of (`session.launch_started` is that launch's report), and ignores the assignment. A session of such a launch that has no lane yet, or one the console assigned meanwhile, takes the launch's lane, not the assignment's, because `atcd` can see the process before the console has applied `session.launch_started`. The `generation` of an assignment is the lane's current generation, which `atcd` adopts when it is higher than its own, and which replaces it when the assignment is a new lane in place of one the session had.

The console keeps the assignments that wait for their confirmation in memory. A console restart forgets them, and nothing is lost: the daemon's rows still carry no lane, and the console finds the live lane of that process and assigns the same one again.

`atcd` checks that `nonce` equals what it sent, as RopeShift's `ErrNonce` does; a mismatch counts as a failed call. When `desired_rev` is greater than what `atcd` holds, it reads desired state at once. A non-empty `report_error` means the console did not keep the report, and `atcd` sends it again next time. The console checks the epoch before accepting a beat. A stale epoch changes neither memory nor the row. An ordinary beat needs only an unlocked read, with no explicit transaction. The console keeps the beat and valid report in memory and [checkpoints them](./data-model.md#machines-and-credentials) when the stored beat is more than 5 minutes old or reachability or capacity changes. A failed database write fails the heartbeat with `503 unavailable`. A report that does not validate (a pressure level this console does not know, say) is not kept and does not fail the heartbeat: the answer says why in `report_error`, the machine is still alive, and the daemon sends the report again next time. A snapshot row that does not validate is skipped the same way, logged, and its lane is not taken as absent. Only a fault of the heartbeat itself (the epoch, the nonce, the revision numbers) is `400 invalid`, because a daemon that one malformed value could make unreachable would be a daemon one version ahead of its console that stops working.

Every 5 seconds the console checks the in-memory heartbeat times. A beat older than 30 seconds (three missed beats) makes the machine `unreachable`. The console writes the last beat and report with that transition and records `machine.unreachable` once. The next accepted beat restores reachability and records `machine.reachable` once. After a restart, the console treats every machine stored as reachable as having beaten at startup for stale detection. Each has 30 seconds to check in, and the first real beat replaces that deadline.

## Desired state

Desired state is everything the console wants this machine to do now. It stays small: launches, stops, messages, relays, worktree removals and pending commands, never a lease payload.

`GET /v1/machines/{id}/desired?since=<rev>` with `Lab-Epoch`. When `since` equals the machine's current revision, the answer is `200 {"rev": 4190, "unchanged": true}`. Otherwise it is a full snapshot. A `since` of 0, or none, always asks for the full snapshot, even of a machine whose revision is 0, and a `since` that is not a revision the machine could hold (a larger one, say) gets the full snapshot too:

```json
{
  "rev": 4190,
  "accept_launches": true,
  "projects": [{"id": "01JE0...", "slug": "acme", "repo_url": "git@github.com:example/acme.git",
                "checkout_path": "/home/user/development/example/acme", "default_branch": "main",
                "repository": "acme",
                "repositories": [{"id": "01JE0...", "slug": "acme", "repo_url": "git@github.com:example/acme.git",
                                  "checkout_path": "/home/user/development/example/acme", "default_branch": "main"},
                                 {"id": "01JE0...", "slug": "acme-docs", "repo_url": "git@github.com:example/acme-docs.git",
                                  "checkout_path": "/home/user/development/example/acme/docs", "default_branch": "main"}]}],
  "launches": [{
    "launch_id": "01JF6...", "lane_id": "01JF6...", "generation": 1,
    "provider": "codex", "role": "worker", "name": "acme-worker-4",
    "handle": "acme-worker-4", "tmux_session": "atc-acme-worker-4",
    "project": {"id": "01JE...", "slug": "acme", "repo_url": "git@github.com:example/acme.git",
                "checkout_path": "/home/user/development/example/acme", "default_branch": "main",
                "repository": "acme"},
    "mode": "worktree",
    "worktree": {"path": "/home/user/development/.worktrees/acme/acme/01JF6...", "branch": "lab/acme-42", "base_ref": "origin/main"},
    "issue_ref": "acme-42", "beads_issue": "acme-42",
    "prompt": "Implement acme-42 ...",
    "model": "", "effort": "", "permission_mode": "default",
    "add_dirs": ["/home/user/development/example/shared"],
    "codex_config": {"project_root_markers": [".git", "go.mod"]},
    "resume_provider_session_id": "",
    "coordinator_lane_id": "01JE9...",
    "requested_at": 1765690005000, "expires_at": 1765690605000
  }],
  "stops": [{"lane_id": "01JF2...", "generation": 2, "kind": "managed", "tmux_target": "atc-acme-worker-3:@1.%1", "pid": 41522,
             "process_started_at": 1765600000000, "mode": "graceful", "observed_confirmed": false,
             "requested_at": 1765690007000}],
  "messages": [{"id": "01JF7...", "lane_id": "01JF2...", "generation": 2, "provider_session_id": "6f1c...",
                "thread_id": "01JF7...",
                "from": {"kind": "session", "id": "01JE9...", "name": "acme coordinator",
                         "address": "coordinator:acme", "provider": "claude", "machine": "alpha"},
                "kind": "instruction", "reply_to": "", "body": "...", "age_ms": 1200, "schedule": "",
                "stale_after_ms": 600000, "expire_after_ms": 3600000,
                "attachments": [{"id": "01JF7...", "filename": "screenshot.png", "media_type": "image/png",
                                 "size_bytes": 251187, "sha256": "9f86d0..."}]}],
  "relays": [{"relay_id": "01JF8...", "kind": "attach", "lane_id": "01JF2...", "generation": 2,
              "tmux_socket": "/tmp/tmux-1000/codeatc", "tmux_console": true, "tmux_target": "atc-acme-worker-3:@1.%1", "read_only": false,
              "cols": 120, "rows": 40, "expires_at": 1765690020000},
             {"relay_id": "01JF9...", "kind": "attach", "terminal_id": "01JG0...",
              "tmux_socket": "/tmp/tmux-1000/codeatc", "tmux_console": true, "tmux_target": "term-01jg0...:@4.%7", "read_only": false,
              "cols": 80, "rows": 30, "expires_at": 1765690021000}],
  "worktree_removals": [{"lane_id": "01JD...", "generation": 1, "path": "/home/user/development/.worktrees/acme/01JD...", "force": false, "requested_at": 1765690009000}],
  "commands": [{"id": "01JFA...", "lane_id": "01JF2...", "generation": 2, "command": "/compact",
                "text": "/compact keep the test plan", "expires_at": 1765691805000}],
  "tmux_renames": [{"lane_id": "01JF2...", "generation": 2, "name": "atc-acme-worker-3", "requested_at": 1765690011000}],
  "terminals": [{"terminal_id": "01JG1...", "cwd": "", "requested_at": 1765690010000, "expires_at": 1765690130000}],
  "terminal_closes": [{"terminal_id": "01JG0...", "requested_at": 1765690012000}],
  "file_deliveries": [{"delivery_id": "01JGA...", "lane_id": "01JF2...", "generation": 2,
                       "tmux_socket": "/tmp/tmux-1000/codeatc", "tmux_console": true, "tmux_target": "atc-acme-worker-3:@1.%1",
                       "files": [{"id": "01JGB...", "filename": "screenshot.png", "media_type": "image/png",
                                  "size_bytes": 251187, "sha256": "9f86d0..."}],
                       "expires_at": 1765690130000}]
}
```

The examples in this spec are abbreviated. `internal/protocol/testdata/` holds each of them in full, with valid IDs, and a test decodes every one into its Go type with unknown fields refused and encodes it back to the same JSON, so a field that the spec shows and a type lacks fails `make test`.

Rules:

- `projects` is the project registry as `atcd` needs it: every project, oldest first, with each of its repositories (`repositories`) and the repository's checkout path on this machine: the machine's own, else the project's path expanded with this machine's home ([data-model.md](./data-model.md#checkout-paths)), a repository whose path cannot be worked out yet being left out, and from release A6 its folders with a path on this machine (`folders`: `[{"id", "slug", "path", "access"}]`, [folders.md](./folders.md#project-resolution)). `atcd` resolves a session's working directory to a project with it ([metrics.md](./metrics.md#project-resolution)). A repository whose path the console cannot work out is left out, and so is a project with no repository and no folder left; a project with folders and no repository has no flat fields (`repo_url`, `checkout_path`, `default_branch`). Folders, and the projects that have only folders, are sent only to an `atcd` whose features name `folders`.
- The flat `repo_url`, `checkout_path`, `default_branch` and `repository` (a slug) of a project name one repository of it: in `projects` the home repository, or the oldest with a path on this machine when the home has none; in a launch, the repository the launch runs in, which is what `atcd` clones, fetches and makes the worktree from. A launch's `project` has no `repositories`. The flat fields are what an `atcd` of v0.1.0, which knew one repository per project, reads, so it keeps resolving the home repository and launching in the right one while the fleet upgrades.
- `thread_id` and the sender's `address`, `provider` and `machine` are optional: they let `atcd` write the wrapper line of [messaging.md](./messaging.md#what-the-recipient-sees). `attachments` is optional too, and lists the message's files (at most 5), which `atcd` fetches before it delivers ([Attachments](#attachments)). `tmux_console` on a relay says the pane is on the console's own server, so `atcd` attaches with `-L codeatc` and not with `-S <tmux_socket>`.
- A worktree removal carries the lane's `generation` (the events that report its outcome name it) and a `requested_at`, which tells one request for a lane from the next: `atcd` applies a removal once per lane and `requested_at`, so the owner can ask again after `atcd` kept the worktree. Both are optional on the wire; without `requested_at` a lane has one removal for good.
- The console removes an item when the event that settles it arrives: a launch on `session.launch_started` or `session.launch_failed`, a stop on `session.stopped` or `session.ended`, a message on a `message.report` that leaves `queued` and `at_worker` (so an `atcd` that restarts after it took a message is offered the message again), a relay when its socket opens or `expires_at` passes, a worktree removal on `session.worktree_removed` or `session.worktree_kept`, or when its lane is relaunched (no longer the ended generation the item names; `atcd` also refuses one for a live lane, [terminal.md](./terminal.md#worktrees)), a command on `session.command_typed`, `session.command_failed`, or when it is replaced or expires.
- A launch's `tracker_kind` (optional, from release A5) is its project's tracker kind; with `beads`, `atcd` sets `BEADS_ACTOR` to the launch's handle ([terminal.md](./terminal.md#environment)).
- A launch's `trust_own_dirs` (optional) is its project's "Trust the project's own worktrees automatically": `true` lets `atcd` answer Claude Code's trust dialog for the launch's own worktree or checkout ([terminal.md](./terminal.md#first-run-dialogs)). The console sends it only when the setting is on, reading the setting each time it builds desired state, so a launch not yet taken follows a change. An `atcd` from before it ignores the field, as it ignores any field it does not know, and a newer `atcd` takes an absent field as off, so a launch from a console that does not know the setting is never answered.
- A launch's `answer_first_run_dialogs` (optional) is the console's runtime setting "atcd answers Claude's first-run dialogs to match the console's permission mode": `true` lets `atcd` decline Claude Code's auto mode offer with Escape, which keeps the launch's mode, and answer its Bypass Permissions warning with "Yes, I accept" for a launch in `bypassPermissions` and "No, exit" for any other ([terminal.md](./terminal.md#first-run-dialogs)). Like `trust_own_dirs`, the console sends it only while the setting is on, read each time it builds desired state, and an absent field is off.
- A launch's `folder` (`{"slug", "path", "write"}`, a launch in a folder, whose `directory` is that path) and `folders` (`[{"slug", "path", "write"}]`) are its project's folders, from release A6, absent when empty ([folders.md](./folders.md#launches)); the console sends them only to an `atcd` whose features name `folders`.
- A launch's `add_dirs` and `codex_config` are its [launch options](./terminal.md#launch-options), absent when empty; `atcd` validates them like every other field and drops a launch item whose options break the rules, as any invalid item, and refuses `codex_config` on a Claude Code launch.
- A launch's `handle` and `tmux_session` (`atc-<handle>`) name the session ([terminal.md](./terminal.md#session-naming)); a launch stored before handles has neither, and `atcd` then names its session `atc-<lane_id in lowercase>`. `tmux_renames` lists each live managed session on the console's socket whose tmux session (in `tmux_target`) is neither `atc-<handle>` nor its fallback `atc-<handle>-<the lane's last 6 characters>`, computed from the rows when the snapshot is built and sent only to an `atcd` whose features name `tmux_rename`; its `requested_at` is the session's `handle_set_at`, when its handle was last set, which tells one rename from the next; it leaves when discovery reports the new `tmux_target`. `terminals` lists the machine's pending terminals that have not expired, and `terminal_closes` its open terminals with a close requested and its `stray` ones (opened after the console closed them, [data-model.md](./data-model.md#terminals)); both are sent only to an `atcd` whose features name `terminals`, and each leaves on `terminal.opened`, `terminal.open_failed` or `terminal.closed`. `file_deliveries` (release F4) lists the machine's pending file deliveries that have not expired, each with the pane of its session (`lane_id`, `generation`) or machine terminal (`terminal_id`) as a relay names it and its files as a message names them; it is sent only to an `atcd` whose features name `terminal_files`, and an item leaves on `terminal.files_delivered` or `terminal.files_failed`, or when `expires_at` passes ([terminal.md](./terminal.md#files-from-the-browser)). A relay names either a `lane_id` with its `generation` or a `terminal_id`, never both. A message's `schedule` is the name of the schedule that sent it, empty otherwise, for the wrapper line ([messaging.md](./messaging.md#what-the-recipient-sees)). The sender's `address` is its best address of the directory, except that a `handle:` address is given only while every machine that is not revoked has a current session whose `features` name `handles`; until then the next best (`name:` or `lane:`) is given, so a recipient whose `atc` predates handles can still answer the address it reads.
- `atcd` drops an item that fails validation, logs why, and applies the rest of the snapshot; one malformed launch never holds back the stops and messages beside it (`DesiredState.Sanitize`). It likewise ignores a lane assignment that names no process or no lane.
- `atcd` applies every item idempotently, keyed by `launch_id`, `lane_id` and `generation`, message or command `id`, `relay_id`, a rename's lane and `requested_at`, or `terminal_id`. It records each applied key in its journal so a repeat after a restart does nothing.
- A launch whose `expires_at` has passed is not started; `atcd` reports `session.launch_failed` with `code: "launch_expired"`.
- A command is a coordinator's slash command that waits for its worker's prompt ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Commands when idle"): `command` is the command (`/compact`, `/clear` or `/new`), `text` what is typed (the command and its instructions), and `expires_at` when the console drops it. A lane has at most one. `atcd` requires an empty recognizable prompt and types `text` as literal bounded key chunks (never bracketed paste) into the lane's pane, then waits 700 milliseconds, then polls for up to two seconds and requires exactly that text in two consecutive captures 50 milliseconds apart before a single separate Enter; after Enter it only observes for up to three seconds, never sending another key, the moment discovery reports the lane at its prompt (`idle`, or `waiting_for_input` with `awaiting_input`), in the generation the item names and before `expires_at`, and reports `session.command_typed` only after screen-confirmed submission (terminal.md). Unconfirmed submission reports `session.command_failed` instead, with the command ID, name, and generation, never its instructions. While it holds a command for a lane, it delivers no message to that lane, so the command goes first; once the command is typed, the lane's messages wait for discovery to show the lane after the command's Enter, for at most 30 seconds ([messaging.md](./messaging.md#delivery-by-provider)), and the journal's outcome record keeps the time of the Enter so the wait survives a restart. It drops a command whose lane ended or moved to another generation, or whose time is up, without typing it, and a command the snapshot no longer lists. It types a command at most once: before its first typing call the journal durably records intent with its `id`, lane, generation, and command name, never instructions. A failed intent write prevents typing. On restart an intent without an outcome is ambiguous and reports `session.command_failed`, never retyping. Final outcome writes and reports have a five-second cancellation-independent context; failures retry journal work only. `commands` is optional on the wire, and an `atcd` that knows none leaves it alone, so the command expires.
- `messages` holds at most 50 items, oldest first. Message delivery mechanics are specified in the messaging spec; this protocol only carries them.
- `accept_launches` is false while the machine is marked unavailable for workers; `atcd` still applies stops, messages and relays, and the launches whose item carries `owner_override: true`, the owner's launch over the machine's safeties ([terminal.md](./terminal.md#owner-override)). `owner_override` is optional and absent when false; only the owner's browser routes set it, and only for an `atcd` whose manifest names the feature. "Unavailable" is the machine's `capacity_available`: the `capacity.available` of its last report, or of its last `machine.availability_changed` fact, which is false for a machine that has not reported yet. It is not `allow_workers`, which is the owner's policy for coordinators: the launch route of the console reads that one when a coordinator picks a machine, and the owner may launch on a machine whose `allow_workers` is false, such as a laptop.
- Where a snapshot's items come from: `launches` are the machine's pending launches that have not expired, each the launch item stored with its session, with `lane_id`, `generation`, `launch_id` and `expires_at` taken from the session row, so a stored item cannot disagree with its row; `stops` are the machine's live sessions with a stop requested, each with `observed_confirmed` true when the session is observed, because the console refuses a stop of an observed session that was not confirmed; `messages` are its queued and `at_worker` messages, oldest first, with `age_ms`, `stale_after_ms` and `expire_after_ms` measured from the creation of the message, except the messages that a kill switch or a project's hourly limit holds back ([messaging.md](./messaging.md#guards)); the messaging module fills in the sender's `address`; `commands` are the machine's live sessions' pending commands, except those of a project at `manual` or paused, and all of them while hands-off is on; `relays` and any other item of a later feature come from the modules of the console, which raise the revision when they add one.
- The console builds a snapshot from the revision it read first, and the items after it. An item that changes in between shows in the next snapshot, and the machine never holds a revision newer than what it saw.
- The console leaves out an item that does not validate (an unreadable stored launch item, a stop with no process), logs why, and sends the rest. A repository whose checkout path the console cannot work out is left out too: the path is the one stored for the machine, or the default (`development/<owner>/<repo>`) below the `home` volume of the machine's last report, and a machine that has not reported has no home yet.

Revisions come from one Postgres sequence, so they never go backwards across console restarts. Any change that affects a machine sets `machines.desired_rev = nextval('desired_rev_seq')` and publishes a hint. Relays live only in console memory, but they take a revision from the same sequence.

## Watch stream

The watch stream carries revision hints only, as RopeShift's `watch` handler does. A lost hint costs latency, never correctness, because the next heartbeat carries the revision.

`GET /v1/machines/{id}/watch` with `Lab-Epoch` and an optional `Last-Event-ID`. The answer is `200 text/event-stream` with `Cache-Control: no-store`:

```text
id: 4190
event: revision
data: {"rev":4190}

: keepalive
```

The console writes a `: keepalive` comment after 15 seconds of silence, the interval RopeShift's `streamComment` uses. `atcd` treats 45 seconds without a byte as a dead stream, closes it and reconnects with the backoff below. On each hint greater than its revision, `atcd` reads desired state.

How the console produces hints: it **polls**, and does not use `LISTEN/NOTIFY`. Each open stream reads its machine's row every 500 milliseconds and writes a hint when `desired_rev` is greater than the revision it last wrote, which is `Last-Event-ID` at first, so a reader that reconnects with the revision it holds is told at once what it missed, and one that is current is told nothing. A change that the console makes itself pokes an in-process hub after it commits, which wakes every stream without waiting for the interval: that is how a launch the owner asks for reaches the daemon within milliseconds. The choice has three reasons. There is one console process, so its own changes need no round trip through Postgres to be known. A listening connection that drops loses notifications without a sign, so a fallback poll would be needed anyway. And four machines at two reads a second are a negligible load. A listening connection can be added later without a change to the protocol.

The stream opens with a `: open` comment, so that the daemon's request returns at once. It ends, and the daemon reconnects or stops by what its next call answers, when the machine is revoked, when the machine's epoch is no longer the stream's (another process opened a session), when the reader goes away, and when the console shuts down.

## Event upload

`atcd` journals every event in a local SQLite file (`~/.local/state/atcd/journal.db`, mode 0600, through the pure-Go driver `modernc.org/sqlite`, so the four release binaries stay free of cgo) before uploading it, so an absent console costs disk, not progress. Upload order and idempotency follow RopeShift's `Upload` and `UploadReply`.

`POST /v1/machines/{id}/events`:

```json
{
  "epoch": 7,
  "events": [{
    "seq": 9312,
    "id": "01JF9...",
    "type": "session.provider_session_bound",
    "occurred_at": 1765690011000,
    "lane_id": "01JF2...",
    "generation": 2,
    "data": {"generation": 2, "provider_session_id": "6f1c...", "method": "registry"}
  }, {
    "seq": 9313,
    "id": "01JF9...",
    "type": "session.bogus",
    "occurred_at": 1765690012000,
    "lane_id": null,
    "data": {}
  }]
}
```

The example shows an event `atcd` uploads. `session.state_changed` is not one: it is derived by the console from a row report. An event type that `atcd` may not upload (a derived one, or one the console writes for the owner) is rejected as `invalid` like an unknown one.

A batch holds at most 500 events, in ascending `seq` with no gaps. An event's `lane_id` may be null for a `usage.minute` rollup that no session could label. `seq` increases by 1 for every event the machine ever journals; it is not reset per epoch. `epoch` in the batch is the uploading session's epoch, and each event keeps the epoch it was journaled under inside the journal only.

The console stores the batch in one transaction. It locks the machine's row first, so two batches of one machine never run together, and checks the epoch against the locked row. An event whose `id` is already stored counts as stored, so a retried upload stores it once. Each event is applied in a savepoint of that transaction, so an event the console refuses leaves nothing behind and the events beside it stand, and the high-water mark moves in the same commit as the events it covers. The answer is `200`:

```json
{"high_water": 9313, "rejected": [{"seq": 9313, "status": "invalid", "detail": "unknown type session.bogus"}], "lanes": []}
```

A rejected event is answered, so it counts toward `high_water`, as in RopeShift. An event whose `seq` is at or below the stored `high_water` was already processed and is skipped. If the first event's `seq` is greater than `high_water + 1`, the console answers `409 seq_gap` with `high_water`, and `atcd` resends from there. `atcd` deletes journaled events at or below `high_water` after 24 hours.

When to upload: after each heartbeat, and 1 second after the first new event since the last upload (RopeShift's `publishSettle`), so a state change reaches the console within about 1 second. Discovery deltas are limited to one per row per second, as the session discovery spec sets.

The burst test runs the upload loop with a real disposable journal and a controlled settle timer, without heartbeat triggers. It waits until the timer is armed, journals the complete burst, verifies no upload before expiry, then releases expiry and requires exactly one ordered batch. A timeout only bounds a failed test; the speed of the disk never defines the burst. Heartbeat-triggered uploads and end-to-end event ordering have separate integration coverage.

How `atcd` keeps the sequence gapless and the upload moving, where the spec leaves the details open:

- **Order and size.** `atcd` uploads from the console's high-water mark on, in batches of at most 500 events and 512 KiB of payload together, until the journal has nothing newer. A batch that the console or the client finds too large is halved, and the size grows back after each upload that works.
- **A gap below the journal.** When the first event `atcd` holds is numbered more than one above the high-water mark (a console restored from a backup older than the journal's 24 hours), `atcd` writes dropped markers, as for a dropped rollup, for the numbers it no longer has, so that the sequence the console sees has no hole. The same happens in the other direction: a `seq_gap` that names a high-water mark below `atcd`'s own makes `atcd` take back its confirmations and send again from there.
- **An event that can never be sent.** One event that the console refuses as too large even alone is replaced by a dropped marker with its seq and ID, so that the events behind it are not held back for good; its content is lost, and `atcd` logs it. A console that refuses even a marker is a failed call like any other.
- **Check at the source.** `atcd` validates each event as the console will (`Event.ValidateUpload`) before it journals it, and refuses one the console would reject, so a bug in an event's producer fails where it is made and not as a rejection a minute later.
- **Upkeep.** Once a minute `atcd` applies the rollup cap, whether or not the console answers, and every 10 minutes it deletes the events that were confirmed more than 24 hours ago. A console that answers 5xx for a long time costs disk in the journal and nothing else.
- **Replay.** A batch whose answer is lost is sent again from the same mark, and the console stores each event once: the test of `atcd` runs against a console that drops the answer after it stored the batch. Events the journal holds from before a restart are sent first, in order.

Three kinds of uploaded event exist:

- Row reports: `session.updated` and `session.ended`, whose `data` is one row in the session discovery field list (with `lane_id` null for an observed row that has no assignment yet); `session.ended` adds `end_reason`, `exit_code` and `signal` to the row. The console applies them to `sessions` and `session_generations` and writes the semantic events it derives (`session.discovered`, `session.state_changed`, `session.generation_started`, `session.activity`). It does not store the row reports themselves in `events`.
- Rollups: `usage.minute`, one per session, model and minute. The console adds it to `usage_minute` and does not store it in `events`; idempotency comes from `seq`, because a processed `seq` is skipped. When the console is unreachable for long, `atcd` caps the journaled rollups at 7 days or 50 MB and replaces the oldest payloads with `{"dropped": true, "minute_at": ...}` markers that keep their `seq` and ID, so the sequence stays gapless ([metrics.md](./metrics.md#buffering-when-the-console-is-unreachable)). The console stores a marker in `events` and applies nothing else.
- Facts: `session.launch_started`, `session.launch_failed`, `session.provider_session_bound`, `session.unbound`, `session.stopped`, `session.process_exited`, `session.worktree_removed`, `session.worktree_kept`, `session.command_typed`, `session.command_failed`, `message.report`, `usage.session`, `usage.window`, `machine.availability_changed`, and from release A2 `terminal.opened`, `terminal.open_failed` and `terminal.closed`. The console stores each one in `events` and applies it.

What the console does with each event, beyond storing it:

| Event | Applied as |
|---|---|
| `session.updated`, `session.ended` | The row rules of [Heartbeat](#heartbeat): an observed row with no lane starts a lane; a new provider session ID under a live lane starts the next generation (`clear`) and a first one binds; a new state, or a `state_reason` that starts or ends `compacting` within the same live state ([session-discovery.md](./session-discovery.md#visible-prompt-fallback)), is a state change; the end of a compaction (the stored reason is `compacting`, the row's is not, the state is the same) applies whatever the row's `state_at`, and is dated one millisecond after the start it ends when the row's date is not newer, because an `atcd` that restarts in the middle of a compaction dates its first-sight row at the start of the turn, older than the stored start (a start that is not newer still moves nothing); the other fields are patched, and `session.activity` is written at most once a minute per lane; an end ends the lane, with `end_reason` `exited` when the report names none. The lane in the row and the lane in the envelope must agree |
| `usage.minute` | Added to its `usage_minute` row. It is labelled with the envelope's lane and generation when that lane is a live or ended session of this machine, and counts as unattributed when the lane is null or unknown. The project is the payload's, else the session's |
| `session.launch_started` | The pending launch becomes `starting` with its process and tmux target, and its warnings become the session's. A repeat changes nothing. When discovery already recorded the same process as an observed session, that duplicate ends as `process_gone`, the assignment that waited for its lane is withdrawn, and the launch takes the process |
| `session.launch_failed` | The pending launch ends as `launch_failed`, or `launch_expired` for that code |
| `session.provider_session_bound` | Binds the provider session ID of the generation named; a fact about an older generation changes nothing |
| `session.unbound` | Stored only |
| `session.stopped` | Ends the lane with the report's `end_reason`, exit code and signal |
| `session.process_exited` | Applies only when the report's `launch_id` is the lane's current launch (a `/clear` keeps the launch, a relaunch makes a new one); a report about an earlier launch is stored only. A live lane ends: `exited` with the exit code or signal for `pane_dead`, `process_gone` for `tmux_gone`. Then, when the lane ended without a stop request, the console sends the unrequested-end notice of [coordinators.md](./coordinators.md#unrequested-ends). The pane's lines are redacted before the event is stored |
| `session.worktree_removed`, `session.worktree_kept` | Sets the session's worktree state |
| `session.command_failed` | Deletes only the named pending command, moves the desired revision, and sends the requester a submission-failure notice; never records command success |
| `session.command_typed` | Deletes the lane's pending command when it is the one named, and moves the machine's desired revision; a command already replaced or expired leaves the pending one alone |
| `message.report` | Moves the message along the moves table. A report of a step the message has passed (an `admitted` that arrives after the recipient's reply moved the message to `replied`) changes nothing and is not refused. The stored event omits `reply`, which goes to the message row only, so that message retention decides how long the text lives. The console redacts the reply as a message body ([security.md](./security.md#secrets-in-data)) before it stores it, and bounds it again to 8192 bytes, keeping its start. |
| `usage.session` | One `session_usage` row, labelled with the session's provider and project |
| `usage.window` | One `provider_windows` row; when the machine already has one of that window within a minute, the reading replaces it if newer than every such row and is dropped otherwise ([data-model.md](./data-model.md)); the event's `occurred_at` is the reading's `observed_at` |
| `machine.availability_changed` | Sets the machine's capacity, and moves its desired revision when it changed |
| `terminal.opened`, `terminal.open_failed`, `terminal.closed` | Moves the terminal as [data-model.md](./data-model.md#terminals) says, and moves the machine's desired revision. The envelope's `lane_id` is null; the terminal is `data.terminal_id`, which must be a terminal of this machine |
| `terminal.files_delivered`, `terminal.files_failed` | Settles the pending file delivery `data.delivery_id` of this machine ([data-model.md](./data-model.md#file-deliveries)) and moves the machine's desired revision; a delivery already settled changes nothing. The envelope's lane is the delivery's session, or null with `data.terminal_id` for a machine terminal, and must match the delivery |

Every event is about the uploading machine. A lane, a launch or a message that belongs to another machine, or does not exist, is refused with `invalid` and a detail, as is a move the data model does not allow; the stored record does not change, and the event counts toward `high_water`. A failure of the console's own, such as a database that does not answer, fails the whole batch with `503 unavailable` or `500 internal`, and nothing of it is stored.

Payloads are in the [data model](./data-model.md#event-catalog). In Go each event type has a payload type in `internal/protocol`, and `Event.ValidateUpload` runs every check the console applies on receipt: the envelope (`seq` of at least 1, a ULID `id`, `occurred_at`, a ULID `lane_id` or null, and a `generation` that is present exactly when the lane is), that `atcd` may upload the type, and the payload. A field is required when the console cannot apply the event without it; each payload type's `Validate` states which, and its error text is the `detail` of the rejection. The subject of an uploaded event is the lane for a session event, the machine for `machine.availability_changed` and for a dropped rollup marker, `message_id` for `message.report`, `terminal_id` for a terminal event, the lane, or else `terminal_id`, for a file delivery's event, and `console` for `usage.window`.

## Usage backfill

`POST /v1/machines/{id}/usage/daily` carries the daily rows of one ccusage run ([metrics.md](./metrics.md#backfill-with-ccusage)). It takes the machine's Bearer credential and no epoch, so that `atcd backfill` works with no session open. The body is `{"ccusage_version": "20.1.2", "daily": [{"provider", "day", "model", "input_tokens", "output_tokens", "cache_read_tokens", "cache_creation_tokens", "cost_estimate_usd"}, ...]}`: at most 1,000 rows, `day` a date (`YYYY-MM-DD`, in the machine's own zone, as ccusage cuts its days), `model` `all` when the report has no per-model figures, `cost_estimate_usd` ccusage's own estimate or absent. The console upserts every row into `usage_daily` with the source `ccusage` and the machine of the credential, keyed by machine, provider, day, model and source, in one transaction, and answers `{"written": <rows>}`. A rerun replaces the rows it covers. An invalid row refuses the request with `invalid` and stores nothing.

## On-demand relay WebSocket

A relay is one WebSocket that `atcd` opens to the console when a viewer needs live data from the machine. The console asks for it through desired state, so the console never dials a machine.

Relay kinds:

| Kind | Opened when | Carries |
|---|---|---|
| `attach` | A browser attaches to a session | Raw terminal bytes both ways, plus resize and exit control frames |
| `pane` | At least one viewer watches a session's non-interactive pane | Screen snapshots, input requests and scrollback reads |
| `live` | At least one browser shows the dashboard | A summary of every session on the machine every `summary_interval_ms` |
| `work` | At least one browser shows a project's Work view, or the owner tests a tracker or refreshes the project list's summaries (release A5) | Snapshots of the project's tracker, read by `atcd`, and one item's detail on request ([work.md](./work.md#the-work-relay)) |
| `folder` | The owner checks a folder (release A6) | One `folder_check` frame: what is at the folder's path on the machine ([folders.md](./folders.md#check)) |
| `files` | The owner's Files view asks for a project's roots, a listing or a file on the machine (release F2) | One answer per request: `roots_result`, `list_result`, or `file_head` and its `file_chunk`s ([files.md](./files.md#the-files-relay)) |
| `providers` | The owner refreshes a machine's subscriptions | One `providers_result` frame: each provider CLI's presence, version and sign-in, checked now ([terminal.md](./terminal.md#provider-sign-in)) |
| `login` | The owner signs a provider CLI in on the machine | The sign-in link, the code the owner pasted, and the outcome ([terminal.md](./terminal.md#provider-sign-in)) |
| `clone` | The owner asks for Clone here on a missing checkout (release P6) | Git's progress and the outcome of one `git clone` ([console-api.md](./console-api.md#projects-approvals-and-switches)) |

Opening: `GET /v1/machines/{id}/relays/{relay_id}` with `Upgrade: websocket`, `Authorization`, `Lab-Epoch` and subprotocol `lab.relay.v1`. The console answers `101`, or `404 not_found` for an unknown or expired relay, or `409 stale_epoch`. Use `github.com/coder/websocket` on both ends.

Frames: binary frames carry terminal bytes (`attach` only). Text frames carry one JSON object with a `type`:

| Direction | `type` | Fields |
|---|---|---|
| Console to `atcd` | `resize` | `cols`, `rows` (each 2 to 1000) |
| `atcd` to console | `size` | `cols`, `rows` (each 2 to 1000): the size of the session's tmux window, for a read-only `attach`; the console forwards it to the browser |
| `atcd` to console | `exit` | `reason`: `detached`, `session_ended`, `not_found`, `error`; `detail` |
| `atcd` to console | `screen` | `lane_id`, `generation`, `screen` (ANSI text from `capture-pane -p -e`) |
| `atcd` to console | `lane` | `lane_id`, `generation`, `state` (no screen to show) |
| Console to `atcd` | `input` | `req_id`, `text`, `keys` (array of tmux key names), optional `command` (boolean, absent means false). A command frame requires slash-command text and exactly the key `Enter`; it uses the empty-prompt check, post-typing verification before Enter, and literal chunks in [terminal.md](./terminal.md#slash-command-input), never bracketed paste. `atcd` types the text, waits 700 milliseconds when keys follow it, so the CLI reads the text as typing and not a paste, then sends the keys; the pane API's `enter: true` arrives as the key `Enter` |
| Console to `atcd` | `scrollback` | `req_id`, `lines` (1 to 10,000) |
| Console to `atcd` | `command_enter` | `req_id`, `generation`, `text`: one guarded Enter on a slash command left unsent in a pane ([terminal.md](./terminal.md#slash-command-input)). `atcd` presses it only if the relay's session is in `generation` and two captures 50 milliseconds apart are the same and show exactly `text`, unsent, above an idle footer; it then confirms the submission as after a command's own Enter. Sent only to an `atcd` that names the `command_enter` feature |
| `atcd` to console | `scrollback_result` | `req_id`, `lines`, `size`, `limit` |
| `atcd` to console | `ack` | `req_id` |
| `atcd` to console | `error` | `req_id` (optional), `code`, `message`. On a pane relay, `command_not_typed` refuses a command before its first keystroke, so nothing of it reached the pane (`409 busy`, which may be retried; an older `atcd` sends `command_input` instead), and its message says why without quoting the input: a running turn, an open history search, unsent input, or a prompt that is not recognized; `command_input` refuses command input after typing began, before any Enter (a command-marked request surfaces as `409 command_unconfirmed` because its text may be in the input; other pane actions retain `409 busy`); `busy` means a full request queue (`503 unavailable` with `Retry-After: 1`; for a command, nothing was typed, and own-lane queueing tries it again). `command_no_enter` refuses a `command_enter`: the session moved to another generation, or its screen did not show exactly the command above an idle prompt, and no key was sent. A command's `failed` and `invalid` follow typing in this `atcd`; the console takes them as typed, with no Enter. `command_submit` reports unconfirmed submission (`409 command_unconfirmed` with caller-visible screen-check instructions). A command is acknowledged only after a recognized empty prompt or running turn confirms submission |
| `atcd` to console | `summary` | `at_ms`, `machine` (load and memory fields of the report), `sessions` (array of `lane_id`, `generation`, `state`, `last_activity_at`, `context_tokens`, `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_creation_tokens`, `cost_usd`) |
| Console to `atcd` | `refresh` | optional `branches` item/branch/repository hints; read the tracker now (`work` only) |
| Console to `atcd` | `item` | `req_id`, `id`: read one item with its body (`work` only) |
| `atcd` to console | `work_snapshot` | `at_ms`, `items`, `dropped`, `states` ([work.md](./work.md#the-work-relay)) |
| `atcd` to console | `item_result` | `req_id`, `item` |
| `atcd` to console | `folder_check` | `path`, `exists`, `dir`, `real_path`, `refused`, `git` (`branch`, `remote`) (`folder` only) |
| Console to `atcd` | `roots`, `list`, `read` | `req_id` and what [files.md](./files.md#the-files-relay) names (`files` only) |
| `atcd` to console | `roots_result`, `list_result`, `file_head`, `file_chunk` | `req_id` and what [files.md](./files.md#the-files-relay) names (`files` only) |
| `atcd` to console | `providers_result` | `providers` (each `provider`, `present`, `version`, `sign_in`) (`providers` only) |
| `atcd` to console | `login_prompt` | `url`, `device_code` (Codex), `needs_code` (`login` only) |
| Console to `atcd` | `login_code` | `code` (1 to 2,048 visible ASCII characters), at most once per relay (`login` only) |
| Console to `atcd` | `login_cancel` | none: kill the CLI (`login` only) |
| `atcd` to console | `login_result` | `outcome` (`signed_in`, `failed`, `timed_out`, `canceled`), `reason`, `message` (sanitized, at most 200 characters), `sign_in` (`login` only) |
| `atcd` to console | `clone_progress` | `phase` (Git's step, at most 64 characters), `percent` (0 to 100) (`clone` only) |
| `atcd` to console | `clone_result` | `outcome` (`cloned`, `refused`, `failed`), `reason`, `message` (sanitized, at most 200 characters) (`clone` only) |

A `login` relay item carries `login` (`provider`, `method`) and a `providers` relay item nothing more, neither a project, lane, terminal nor pane; both are sent only to an `atcd` whose features name `provider_login`. `atcd` answers a `providers` relay with one `providers_result` and closes it with `exit` `detached`. On a `login` relay it starts the CLI at once, sends `login_prompt` when it has read the link, takes one `login_code`, and sends one `login_result` and `exit` `detached`; it kills the CLI when the relay closes, whoever closed it. Neither the code nor any output of the CLI other than the link, the device code and the sanitized status line ever crosses the relay. A `work` relay item carries `project_id` and `work` (`kind`, `ref`, `config`, `checkout_path`, `once`) and no lane, generation or tmux field; a `folder` relay item carries `project_id` and `folder` (`path`), and `atcd` answers one `folder_check`, or an `error` with `not_found` when the path is not a folder path of the project in its registry, then `exit` with `detached`; a `files` relay item carries `project_id` only, and `atcd` answers each request frame and nothing else. `atcd` sends `work_snapshot` and a failed read's `error` only when they differ from the last it sent.

A `clone` relay item carries `project_id` and `repository_id` and nothing else, neither a lane, terminal nor pane, nor a URL or path: `atcd` takes both from its registry, so the console cannot make it clone anything else or write anywhere else. It is sent only to an `atcd` whose features name `checkouts`. `atcd` refuses (`clone_result` `refused`, with no Git run) a repository its registry has no path for (`not_registered`); a path that holds anything but what `missing` allows, a file, or a link to nothing (`exists`); a URL that may carry a credential (`credentials_in_url`): a user or password over HTTP or HTTPS, `git+https` included, a password over any scheme, or a query string, where tokens travel; and a path another clone of `atcd` is writing, from a launch or a relay, or a path above or below it, through links and, on macOS, whatever the case (`busy`). Otherwise Git clones into a new directory beside the path (`.<name>.clone-*`, made with the path's parents): `git clone --progress -- <url> <dir>` with no shell, in the agents' environment ([terminal.md](./terminal.md#environment), so Git finds the owner's configuration, credential helper and SSH agent as agents do; `atcd`'s own environment while it refuses the env file), with `GIT_TERMINAL_PROMPT=0`, `LC_ALL=C` (so the progress lines are English) and a 10-minute limit. Only a clone that worked moves into place: renamed to the path when nothing was there, or moved entry by entry into the directory, refused (`exists`) before anything moves when one of its entries is already there. So a failure, a kill or a refusal removes nothing but that new directory, never the path or a checkout nested in it. `atcd` sends `clone_progress` for Git's progress lines (`Receiving objects:  45% ...`), at most two a second, checks the registry's checkouts again, then sends one `clone_result` and `exit` `detached`: `cloned`, or `failed` with `git_failed` or `timed_out` and the last line of Git's standard error with the user and password of any URL removed. When the relay closes first, `atcd` kills Git.

Limits and timing:

- The console waits up to 10 seconds for `atcd` to open a requested relay, then fails the viewer with `machine_unreachable`. Relay creation bumps desired state and pokes the watch stream immediately; it does not wait for the next heartbeat. After a live Work hub's `work` relay opens, the console requires its first snapshot or unscoped error within 45 seconds, then closes it and reports `machine_unreachable` to the Work view. WebSocket pongs and item answers do not satisfy this deadline.
- Both ends send a WebSocket ping every 15 seconds and close the socket after 30 seconds without a pong.
- A message is at most 1 MiB. `atcd` writes terminal output in frames of at most 32 KiB.
- The console closes a `pane`, `live` or `work` relay 30 seconds after its last viewer leaves, a `files` relay 30 seconds after its last request, and an `attach` relay as soon as its browser socket closes. A `work` relay with `once` is closed by `atcd` after its first snapshot or error.
- A machine holds at most 16 attach and pane relays at once, 4 `work` and `folder` relays besides, and 4 `files` relays besides those, and a session at most 4 `attach` relays. Requests past either limit fail with `409 too_many_relays`. A machine holds at most one `providers` relay (a second refresh waits for the first's answer) and one `login` relay per provider.
- A machine holds at most 2 `clone` relays at once, and one per repository; a `clone` relay lives as long as its clone, at most 10 minutes, and the console ends it 15 seconds after that if `atcd` did not.
- A `login` relay lives as long as its sign-in: at most 10 minutes from the start, after which `atcd` kills the CLI and answers `timed_out`. The console ends it 15 seconds after that if `atcd` did not.

The console owns the relay route (`protocol.PatternRelay`) and hands each socket to the module that asked for the relay (`console.RelayClaimer`): the terminal module's `attach` and `pane` relays the work module's `work` and `folder` relays, the files module's `files` relays, and the logins module's `providers` and `login` relays.

The [terminal spec](./terminal.md) defines what `atcd` does at each end of an `attach` and `pane` relay.

### Work head reads

The optional `repositories` and `default_repository` fields of a work read name the project's checkout roots on the tracker machine (repository slug, checkout path, and default branch), for [head and stale reads](./work.md#head-commit-and-stale-review). The daemon validates every path against that project's repository registry; a folder is not a Git checkout authority. Older daemons ignore these additions and return work without head verification.

A work `refresh` frame may carry `branches`, at most 2,000 `{item_id, branch, repository}` hints. An empty list clears prior hints; absence retains them. These hints contain no paths, commands, credentials, or remote URLs. The daemon validates their lengths and resolves them only through the read's registered checkouts. Both `work_snapshot` items and `item_result` may include the optional `head` object. All head and Git reads share the existing on-demand work relay lifecycle, message bounds, and read timeout; they create no background discovery or database writes.


## Messages

`atc send`, `atc sessions` and `atc mcp` reach `atcd` on its local socket, and `atcd` forwards them with its machine credential ([messaging.md](./messaging.md#sending)). Both routes are the messaging module's, and neither is in RopeShift.

`POST /v1/machines/{id}/messages` sends a message as a session of the machine, or as the owner:

```json
{
  "epoch": 7,
  "from": {"kind": "session", "lane_id": "01JF2...", "generation": 2},
  "id": "01JF7...",
  "to": "coordinator:ropeshift",
  "body": "PR 12 is ready for review.",
  "reply_to": "01JF6...",
  "kind": "answer",
  "expires_in_ms": 3600000,
  "attachments": ["01JF7..."]
}
```

`from.kind` is `session` (with its lane) or `owner` (with none). `atcd` fills `from` from the socket's peer process, and a session never says it. The console answers a `session` only for a live lane of this machine (`403 forbidden` for another machine's or an unknown lane, `409 lane_ended` for an ended one), and stores the owner's messages under `ATC_TOWER_OWNER_LOGIN`. `epoch` is the machine's current epoch (`409 stale_epoch`). `id` is optional, a ULID; `to` is optional with `reply_to`; `kind` and `expires_in_ms` are optional (1 minute to 7 days); `attachments` is optional, the IDs of at most 5 files the same sender uploaded ([Attachments](#attachments)), and an ID that is not such an upload is `400 invalid`. The answer is `201`, or `200` with `duplicate` for a message the console already had:

```json
{
  "thread_id": "01JF6...", "broadcast_id": "01JF7...",
  "messages": [{"id": "01JF8...", "to": "lane:01JF2...", "lane_id": "01JF2...", "state": "queued", "expires_at": 1765776000000}],
  "skipped": [{"lane_id": "01JF4...", "reason": "the Claude session has no messaging socket and is not in a tmux pane"}],
  "redacted": true,
  "attached": 1
}
```

`skipped`, `redacted` and `attached` (how many files the message carries) appear when they are set, and `broadcast_id` for a project broadcast. A message to `owner` has `"to": "owner"`, no `lane_id` and no `expires_at`, and a session's reply to a notice of the console has `"to": "console"`, likewise ([messaging.md](./messaging.md#replies-to-notices-of-the-console)). A refusal is the error envelope: `invalid` (400) for a malformed request, the sender's own session as the address, a body with nothing in it, a `project:` message of the owner that reaches more than 50 sessions, or the owner's reply to a notice of the console that names `to` or whose notice is about no session; `too_large` (413) for a body over 8192 bytes, the quote of a notice included; `not_found` (404) for an address that names nothing or a message to reply to that is not there; `ambiguous`, `undeliverable`, `lane_ended` (409), also for the session that would get the owner's reply to a notice; `forbidden` (403) for a reply that is not the recipient's, and for any reply to a reply to the console; `limit_reached` (429) with `retry_after_ms` and `Retry-After`, for a session's guards and for the owner's 30 broadcasts an hour, which a `project:` message of the owner counts in ([messaging.md](./messaging.md#why-browser-only)).

`GET /v1/machines/{id}/directory` with `Lab-Epoch` answers what a sender can address, for `atc sessions`:

```json
{
  "sessions": [{
    "lane_id": "01JF2...", "name": "ropeshift coordinator", "provider": "codex", "machine": "alpha", "project": "ropeshift",
    "role": "coordinator", "kind": "managed", "state": "idle", "context_pct": 42.5, "can_receive": true, "route": "codex_queue",
    "handle": "ropeshift-coordinator-1", "tier": "coordinator",
    "addresses": ["coordinator:ropeshift", "handle:ropeshift-coordinator-1", "name:ropeshift coordinator", "lane:01JF2..."], "self": true
  }],
  "projects": [{"slug": "ropeshift", "broadcast": "project:ropeshift", "coordinator": "coordinator:ropeshift", "live": 3, "paused": true}],
  "owner": "owner"
}
```

`tier` is the tier the session was launched at, absent when it has none ([coordinators.md](./coordinators.md#tiers)); `atc sessions` shows it in a `TIER` column. `escalated_from` is the handle (else the lane ID) of the failed attempt the session escalated, absent for every other session ([coordinators.md](./coordinators.md#escalation)); `atc sessions` shows it in the `TIER` column ("deep, escalated from <handle>").

It lists the live sessions of every machine. `state_reason` is why the session is in its state, when discovery says (`awaiting_input` or `awaiting_permission` for `waiting_for_input`), so a coordinator tells a question from a permission prompt before it answers with `atc_answer`, and is left out when none. `context_pct` is how full a session's context window is, from its newest usage snapshot ([metrics.md](./metrics.md)), and is left out when none says. `self` is the daemon's: `atcd` marks the session that asked, and the console never does. `atcd` also reports every step of a message it delivers as a `message.report` event ([Event upload](#event-upload)): `at_worker` when it has the message, `handed_off` with `delivered_via`, `admitted` with it again, and `refused` with a `reason` (`attachment_unavailable` when it could not fetch the message's files).

## Attachments

Attachment file parts may carry `Atc-Source-Path`, the absolute source path on the sender machine. Before creating multipart headers, atcd and the link writer omit the field when it contains any Unicode control character (including CR, LF, tab, NUL, and DEL), invalid UTF-8, or more than 2,048 bytes. The console validates absolute paths, stores valid metadata, and drops an overlong field instead of failing the upload; a missing or discarded field is stored as NULL. It never returns source paths in machine responses or desired state. Older uploads without it remain valid.

The files of messages ([messaging.md](./messaging.md#attachments)) cross the link in two routes of the messaging module. Neither is in RopeShift. Both carry `Lab-Epoch` (`409 stale_epoch`), and the console lifts its request budget for them and gives each 5 minutes; `atcd`'s client gives each 5 minutes too.

`POST /v1/machines/{id}/attachments` uploads the files of a send before `atcd` forwards it. The body is `multipart/form-data`: first a part `from`, the JSON of the send's `from` (`{"kind": "session", "lane_id": "01JF2...", "generation": 2}` or `{"kind": "owner"}`), which the console checks as it checks a send (a live lane of this machine, `403 forbidden` otherwise), then 1 to 5 parts `file`, each with its file name and at most 10 MiB. The answer is `201`:

```json
{"attachments": [{"id": "01JF7...", "filename": "report.txt", "media_type": "text/plain", "size_bytes": 4096, "sha256": "e3b0c4..."}]}
```

The console sniffs each file's type from its content, keeps the name as a plain file name, and refuses a file of a type no attachment may have (`400 invalid`), over the size (`413 too_large`), or a sixth file (`400 invalid`), keeping none of the request's files. `atcd` sends the send with these IDs in `attachments`.

`GET /v1/machines/{id}/attachments/{attachment_id}` answers the bytes of a file of a message to a session of this machine, or of a file delivery to a session or a terminal of this machine ([terminal.md](./terminal.md#files-from-the-browser)), as its media type with its `Content-Length`; any other ID, and a file whose time is up, is `404 not_found`. `atcd` reads at most 10 MiB and checks the size and the SHA-256 that the message's item gave.

## Coordination

`atc hosts`, `atc launch`, `atc relaunch`, `atc stop`, `atc command`, `atc screen`, `atc answer`, `atc project`, the owner's switch commands and the MCP tools `atc_hosts`, `atc_launch`, `atc_relaunch`, `atc_stop`, `atc_command`, `atc_screen`, `atc_answer` and `atc_project` reach `atcd` on its local socket (`GET /v1/hosts`, `POST /v1/launch`, `POST /v1/relaunch`, `POST /v1/stop`, `POST /v1/command`, `POST /v1/screen`, `POST /v1/answer`, `GET /v1/project[?project=<slug>]`, `POST /v1/switch`), and `atcd` forwards them with its machine credential, as a send ([Messages](#messages)). `atc schedule list|show` and the MCP tool `atc_schedules` read the owner's schedules through the socket's `GET /v1/schedules[/{schedule}]`, which `atcd` forwards to the read-only routes below ([schedules.md](./schedules.md#reading-from-a-shell-or-an-agent)); nothing on the socket changes a schedule. The POSTs carry `epoch` and `from` in the body; `from` is the session or the owner `atcd` found at the socket, as for a send, and the console checks it against its rows the same way (`403 forbidden` for a lane of another machine, `409 lane_ended`). Who may do what is in [coordinators.md](./coordinators.md#how-the-console-applies-this). The routes are the coordinators module's, and none is in RopeShift. The owner's switch commands are `atc pause <project>`, `atc stop-workers <project>` and `atc hands-off on`; `atc resume <project>` and `atc hands-off off` remain and are sent, and print the console's `403` message, so the owner learns where to go. The console refuses them, not `atc`, because a caller that passes for the owner could skip `atc`.

| Route | Body | Answer |
|---|---|---|
| `GET /v1/machines/{id}/hosts` (`Lab-Epoch`) | none | `{"hosts": [{"id", "name", "status", "capacity_available", "allow_workers", "memory_pressure", "memory_available_bytes", "load_1", "cores", "live_sessions", "workers", "worker_cap", "providers": [{"provider", "present", "version", "sign_in", "windows": [{"window", "used_pct", "headroom_pct", "freshness", "resets_at", "observed_at", "even_pct" (the window's pace, [coordinators.md](./coordinators.md#budget-guard); null without one)}]}], "blocked": ["why a coordinator's launch here is refused now"]}], "hands_off"}` |
| `POST /v1/machines/{id}/launches` | `{"epoch", "from", "launch_id", "machine", "provider", "project", "repository", "issue_ref", "beads_issue", "branch", "name", "prompt", "model", "mode", "directory", "add_dirs", "codex_config"}`; `add_dirs` and `codex_config` are the typed [launch options](./terminal.md#launch-options), checked by `atcd` before it forwards and by the console; `machine` and `provider` are required; `directory` names an existing directory to run in as it is (it implies `mode` `directory` and takes no `branch`); `repository` (a slug or ID of one of the project's repositories) defaults to the home repository, and one the project lacks is `404 not_found` | `201` (made), `200` (a repeat) or `202` (waiting for the owner): `{"status": "launched"\|"awaiting_approval", "launch_id", "lane_id", "handle", "approval_id", "machine", "project", "state", "generation", "expires_at", "created"}` (`handle` once the session exists) |
| `POST /v1/machines/{id}/relaunches` | `{"epoch", "from", "launch_id", "lane_id", "resume", "prompt", "expires_in_ms"}`; `lane_id` takes a handle; only a coordinator's `from`, for a worker it launched ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Relaunch"; the owner's `from` is `403 forbidden`) | As `launches`: `201`, `200` or `202`, `{"status": "launched"\|"awaiting_approval", "launch_id", "lane_id", "handle", "approval_id", "project", "state", "generation", "expires_at", "created"}` |
| `POST /v1/machines/{id}/stops` | `{"epoch", "from", "lane_id", "mode", "observed_confirmed"}` | `{"lane_id", "state", "stop_mode", "end_reason", "changed"}` |
| `POST /v1/machines/{id}/commands` | `{"epoch", "from", "lane_id", "command": "/compact"\|"/clear"\|"/new"\|"/rename", "instructions", "when_idle", "timeout_ms"}`; only a coordinator's `from`; `timeout_ms` (60,000 to 86,400,000, 1,800,000 when absent) only with `when_idle` | `200 {"lane_id", "command", "generation"}`, once the worker's `atcd` typed it; with `when_idle`, or to the coordinator itself, `202` with `"queued": true`, and with `when_idle` also `command_id`, `expires_at` and, when it replaced one, `replaced_command_id` and `replaced_command` ([coordinators.md](./coordinators.md#how-the-console-applies-this)) |
| `POST /v1/machines/{id}/screen` | `{"epoch", "from", "lane_id", "lines"}` (`lines` 1 to 300, 60 when absent); only a coordinator's `from` | `{"lane_id", "generation", "state", "state_reason", "lines"}`: the bottom lines of the worker's screen as plain text ([coordinators.md](./coordinators.md#how-the-console-applies-this)) |
| `POST /v1/machines/{id}/answers` | `{"epoch", "from", "lane_id", "key", "text", "enter"}`: a pane input, key or text, never both; only a coordinator's `from` | `{"lane_id", "generation"}`, once the worker's `atcd` typed it ([coordinators.md](./coordinators.md#how-the-console-applies-this)) |
| `POST /v1/machines/{id}/project` | `{"epoch", "from", "project"}` | `{"id", "slug", "name", "repo_url", "default_branch", "repositories": [{"slug", "name", "repo_url", "default_branch", "home"}], "tracker_kind", "tracker_ref", "memory_kind", "memory_ref", "beads_database", "engram_project", "autonomy", "paused", "hands_off", "merge_policy", "coordinator": {"provider", "model", "machine", "lane_id", "address"}, "limits": {"max_workers", "machines", "subscription_ceiling_pct", "launches_per_hour", "memory_floor_bytes", "workers_per_machine"}, "live_workers", "launches_last_hour", "pending_approvals"}` |
| `POST /v1/machines/{id}/progress` | `{"epoch", "from", "item", "state", "note"}`; only a session's `from` (the owner's is `403 forbidden`), for itself ([work.md](./work.md#atc_progress)) | `200 {"lane_id", "item", "state", "note", "changed"}` |
| `GET /v1/machines/{id}/schedules` (`Lab-Epoch`) | none | `{"schedules": [...], "time_zone"}`: the owner route's answer with each action's `body` and `prompt` replaced by their sizes. It acts as no one, like `hosts` |
| `GET /v1/machines/{id}/schedules/{schedule}?runs=<n>` (`Lab-Epoch`) | none | `{"schedule", "runs"}`, the same way; `runs` 1 to 100, 20 by default |
| `POST /v1/machines/{id}/switches` | `{"epoch", "from", "switch": "pause"\|"resume"\|"stop_workers"\|"hands_off", "project", "on"}`; only `from.kind` `owner`, and only toward stopping: `resume`, and `hands_off` with `on` false, are `403 forbidden` with the message `resuming a project and turning hands-off off are done in the console's page, not through atc: an agent can pass for the owner here, and a kill switch it could undo protects nothing` ([coordinators.md](./coordinators.md#kill-switches)) | `{"hands_off", "projects": [{"slug", "paused"}], "stopped_lanes"}` |

A refusal is the error envelope: `invalid` (400), `forbidden` (403), `not_found` (404), `paused` (409, a kill switch), `launch_id_conflict` (409), `busy` (409, a worker not at its prompt), `limit_reached` (429, with the limit and the reason in the message), `conversation_in_use` (409, a resume whose conversation a live session holds), and those of the terminal's launch, stop and pane input routes (`lane_ended`, `no_pane`, `machine_unreachable`). An `atc relaunch` against an `atcd` older than release A2 gets `404` from the socket, and `atc` says the daemon must be upgraded. Nothing on the socket or the machine routes resumes an observed session: Resume here is the owner's, in the browser ([terminal.md](./terminal.md#resume-here)).

### Issue references across versions

Phase A of [proposal 0001](../proposals/0001-portable-deployments.md#trackers-and-memory) renames a launch's Beads issue to `issue_ref` and a project's `beads_database` and `engram_project` to `tracker_kind`/`tracker_ref` and `memory_kind`/`memory_ref`. A fleet upgrades one machine at a time, so until v0.3.0 (phase D) a console and an `atcd` or `atc` of the release before work together, and the protocol version does not change:

- **Every sender writes both names** of the issue with the same value: the console in a launch item of desired state, `atc` and `atcd` in `POST /v1/machines/{id}/launches`, and the console in the `request` of an approval it stores.
- **Every reader takes `issue_ref`, else `beads_issue`.** A request that carries both with different values is `400 invalid`. An approval stored before the upgrade, whose request has only `beads_issue`, is read the same way when it is approved.
- **`atc_launch`** declares `issue_ref` in its input schema and still accepts `beads_issue`, described as its old name, so a coordinator started with an earlier brief keeps working.
- **The project answer** (`atc_project`) carries the four new fields, and also `beads_database` (the tracker's reference when the kind is `beads`) and `engram_project` (the memory's reference when the kind is `engram`), for an earlier `atc project`.
- **The launched session** gets `ATC_ISSUE`, and `LAB_BEADS_ISSUE` with the same value ([terminal.md](./terminal.md#environment)).

v0.3.0 removes `beads_issue`, `beads_database`, `engram_project` and `LAB_BEADS_ISSUE` from what is written and read.

## Owner requests

`atc ask`, `atc request answer|escalate|cancel` and the MCP tools `atc_ask`, `atc_answer_request`, `atc_escalate` and `atc_cancel_request` reach `atcd` on its local socket (`POST /v1/requests`, `POST /v1/requests/{request_id}/answer`, `POST /v1/requests/{request_id}/escalate`, `POST /v1/requests/{request_id}/cancel`), and `atcd` forwards them with its machine credential, as a send ([Messages](#messages)), with `epoch` and `from` in the body. For an ask with `files`, `atcd` first snapshots and checks each file ([owner-requests.md](./owner-requests.md#files)), uploads them with `POST /v1/machines/{id}/attachments` as the asker ([Attachments](#attachments)), and then forwards the ask with their IDs in `attachments`; a refused file stops the ask before anything leaves the machine. The routes are the requests module's, and none is in RopeShift. Who may do what is in [owner-requests.md](./owner-requests.md#checks).

| Route | Body | Answer |
|---|---|---|
| `POST /v1/machines/{id}/requests` | `{"epoch", "from", "id", "question", "options", "detail", "kind", "expires_in_ms", "attachments", "item"}`; only a session's `from` (the owner's is `403 forbidden`) | `201`, or `200` with `duplicate` for a repeat of the same `id`: `{"request_id", "thread_id", "state": "at_coordinator"\|"at_owner", "to", "expires_at", "redacted", "duplicate"}` |
| `POST /v1/machines/{id}/requests/{request_id}/answer` | `{"epoch", "from", "option", "comment"}`; only the request's coordinator | `{"request_id", "state": "answered", "option"}` |
| `POST /v1/machines/{id}/requests/{request_id}/escalate` | `{"epoch", "from", "note"}`; only the request's coordinator | `{"request_id", "state": "at_owner"}` |
| `POST /v1/machines/{id}/requests/{request_id}/cancel` | `{"epoch", "from"}`; only the asker | `{"request_id", "state": "canceled"}` |

A refusal is the error envelope: `invalid` (400), `too_large` (413), `forbidden` (403; the owner's `from` on any of the four, with the message `answer requests on the console's Approvals page: an agent can pass for the owner here`), `not_found` (404), `lane_ended` (409), `request_closed` (409, with the outcome), `request_escalated` (409), `limit_reached` (429, with `retry_after_ms` for the hourly limit). An `atc ask` against an `atcd` older than release A2 gets `404` from the socket, and `atc` says the daemon must be upgraded.

## Retry, backoff and sleep

`atcd` keeps running sessions no matter what the console does, so every failure is retried. RopeShift retries every second; `atcd` backs off instead, because a laptop that sleeps on a train must not spin.

| Item | Value |
|---|---|
| Per-request timeout (all routes except watch and relays) | 15 seconds |
| Heartbeat interval | `heartbeat_ms`, 10 seconds |
| Backoff after a failed call | 1 second, doubling per consecutive failure, capped at 60 seconds, each wait multiplied by a random factor in [0.8, 1.2] |
| Backoff reset | After any successful heartbeat |
| `429` and `503` | Wait `Retry-After` instead of the backoff |
| Sleep detection | A wall-clock jump of more than 30 seconds between two 5-second ticks of the monotonic clock |

On detected wake, `atcd` drops the watch stream, resets the backoff, heartbeats at once, and reconnects the watch. It does not reopen the epoch unless the console answers `stale_epoch`.

`atcd` runs one loop per concern, each with its own backoff, so that a stuck upload does not slow the heartbeat and a refused watch stream does not stop either: the heartbeat, the watch stream, the read of desired state (which a heartbeat answer or a hint triggers, and which the next heartbeat repeats after a failure), the upload, and the measurement of the machine. A failed call is logged at `warn` once, when the link first stops working, and at `debug` after that, and `atc status` shows the last error with any credential taken out.

A refused credential (`401 bad_credential`) parks the link: no call goes to the console, the local socket and the receiver keep running, and `atcd` looks every 10 seconds at `identity.json` and `credential`. When either differs from what `atcd` started with, the owner joined again, and `atcd` exits with status 0, so that its service manager starts it with the new identity; a journal of the old machine is moved aside then (see [Open a session](#open-a-session-and-negotiate)).

Tests drive these waits with a fake clock, never with real time: `atcd`'s timing takes an injected timer for the waits of the link (the backoff of each loop, the heartbeat interval and the poll for a new credential), and its configuration an injected clock, which the stale-epoch window reads. Production uses the real timer and `time.Now`.

## Revocation

`POST /v1/machines/{id}/revoke` (owner session required) clears the machine's credential digest, sets `revoked_at`, closes its relays and watch stream, and answers `200 {"id": "..."}`. Every later call from that machine answers `401 bad_credential`. Sessions on the machine keep running; you join it again with a new token after removing `~/.local/state/atcd/identity.json` and `~/.local/state/atcd/credential`.

The console ends the machine's live sessions as `machine_revoked` (the processes run on, but the console stops tracking them), forgets the lane assignments it still waited on, and tells every module that holds something of the machine, such as its relay sockets, to let it go. An open watch stream ends at its next look, within half a second. Revoking a revoked machine changes nothing and answers `200` again, and an unknown ID answers `404 not_found`.

## Open questions

These decisions are outside this spec or need a test before they are final.

- The `atc` CLI and `atc mcp` reach the console through the local `atcd` socket ([architecture](./architecture.md#connections)), and `atcd` forwards their calls with its machine credential. The forwarding routes of messaging (`atc_send`, `atc_sessions`) are in [Messages](#messages), and those of the coordinator tools in [Coordination](#coordination).

## Subscription detection secret

Full desired state includes `subscription_hmac_secret`, a 32-byte secret encoded as 64 lowercase hexadecimal characters, for the daemon's local subscription reader only. It must never be logged or persisted by the daemon, or exposed through local sockets, agent tools, owner APIs, or telemetry. Older daemons ignore the field; older consoles leave attribution unavailable. `usage.subscription` and optional subscription digest fields of usage events follow [metrics.md](./metrics.md#subscription-detection-and-assignment).

## Conditional idle stops

A stop may carry `idle_state_at`, the exact idle transition authorizing an automatic idle-worker stop. It is absent for explicit stops. The daemon fails closed unless current complete discovery still reports that generation idle at exactly that timestamp, with no local work barrier at or after it, and checks again immediately before signalling. Local message and command activity persists an invalidation barrier in the journal before delivery, including delivery reports. The console invalidates pending automatic stops when work arrives. See [coordinators.md](./coordinators.md#new-work-race-protection).

### Retention of idle-stopped worktrees

Automatic idle stops set `keep_worktree` in the stop request and desired-state item. The console persists this choice, and the daemon persists it in `launches.json` before signalling. When the stop ends before any signal, whether the fresh-state guard refused it or a step before the signal failed, the worker carries on and the daemon takes back the retention that stop recorded (the console withdraws the stop once work reaches the worker, so nothing retries it), and the launch's later ordinary stop or exit follows the ordinary cleanup policy; a retention an earlier stop of the same launch recorded stays, and so does one while a stop of another generation of the lane is in flight. A crash between recording the retention and the signal leaves it on the entry for the launch's lifetime: `atcd` cannot tell at startup whether a stop is still wanted, so this is a known residual, cleared by the lane's relaunch or the owner's worktree removal. Immediate cleanup, startup cleanup, and daily sweeps keep the worktree and branch, even when clean and pushed, reporting `session.worktree_kept` with reason `retained`. An explicit owner worktree removal still runs the normal checks (or confirmed force removal). Relaunching the lane starts a new retention decision. Ordinary stops keep their existing cleanup policy.

Conditional idle stops are sent only to daemons advertising `idle_worker_stops`, which promises both fresh-state guarding and persistent retention. Older daemons receive no automatic idle-stop item; explicit owner stops are unaffected.

## Configurable worktree roots

Full desired state names `worktree_root`, the machine's worktree root ([terminal.md](./terminal.md#worktrees)): an absolute path, or `""` when the machine has none, which the console sends while a home-relative root waits for the machine's home and while the root is refused there. `""` grants nothing below any root: `atcd` never falls back to the default root for it, so the Files view lists and reads only persisted lane worktrees and usage attribution places nothing by the root's layout ([metrics.md](./metrics.md#project-resolution), rule 3). Folder checks, which refuse rather than grant, keep refusing the default root `~/development/.worktrees` and paths inside it while the machine has none. A console that predates configured roots omits the field, and `atcd` then takes `~/development/.worktrees` below its home. Before its first desired state `atcd` has no root.

The daemon uses the root for worktree disk sampling, usage attribution and the Files view; persisted lane paths continue to identify existing worktrees. Each registry project carries these as `worktree_paths` ([terminal.md](./terminal.md#worktrees)), including retained worktrees of ended lanes. A scoped launch carries `add_dir_roots` so the daemon checks its extra directories against resolved project roots.
