# Metrics

**Specification · December 13, 2026.** This spec meets PRD requirements R20 to R22 within the scope of the agent command center proposal, and R38 in [Machine health](#machine-health). The console builds its own metrics and deploys no observability stack. Usage reaches people through three layers. First, Claude Code and Codex export OpenTelemetry (OTLP over HTTP, JSON encoding) to a receiver inside the `atcd` on their own machine, which labels each data point, redacts it, rolls it up per minute, and uploads the rollups to the console. Second, `atcd` reads transcripts, rollouts, and the Claude status line to report exact per-session counters and subscription limits. Third, ccusage backfills history from before telemetry was on. The console stores everything in Postgres and draws its own charts. Every dollar figure is an API-equivalent estimate, never billing. No prompt, response, or tool text enters any rollup, stored event, or forwarded record.

## Layers

Each layer has one job, and no chart depends on one layer for something another layer owns.

| Layer | Source | Destination | Owns |
|---|---|---|---|
| 1. Native telemetry | Claude Code and Codex OTLP/HTTP JSON exporters | The receiver in the local `atcd`, then `usage.minute` events to the console, stored in `usage_minute` | Time series per session: tokens, estimated cost, active time, requests, errors, and the provider detail that Claude and Codex report (lines of code, commits, pull requests, edit decisions, tool calls) |
| 2. File readers | Registry files, transcripts, rollouts, and status line drop files ([session-discovery.md](./session-discovery.md)) | The console (`usage.session`, `usage.window`, and the live summary) | Exact cumulative tokens per session for both providers, subscription windows, and the session records that label layer 1 |
| 3. Backfill | `ccusage --json` on each machine | The `usage_daily` table in `lab_console` | Daily usage before telemetry was on, and a nightly check of layer 1 |

Two facts shape this split. Codex's native metrics carry no session or thread ID: their tags are `auth_mode`, `session_source`, `originator`, `service_name`, `model`, and `app.version` (`codex-rs/otel/src/events/session_telemetry.rs`). And daemon-mode Codex threads run inside the shared app-server, so a per-session environment never reaches them. `atcd` therefore labels telemetry by joining provider session IDs against its own discovery records ([Joining sessions](#joining-sessions)), never through environment variables, and exact per-session totals come from layer 2.

The console has no OTLP endpoint. Each `atcd` receives OTLP on its own loopback address and uploads rollups as ordinary events ([worker-protocol.md](./worker-protocol.md#event-upload)).

## Local OTLP receiver

Each `atcd` runs one OTLP/HTTP receiver for the Claude Code and Codex sessions on its machine. The code is copied and adapted from RopeShift's `internal/adapters/otel/receiver.go` and `otlp.go` at `a830cb4`, keeps only the JSON encoding, and carries the usual origin header. It is the package `internal/otel`: the receiver (an `http.Handler` that hands each accepted request to a `Sink`), the decoder and redaction, the flattening of a request into records, the attribute and metric names, and a loopback-only listener. Labeling, rollups and the upload buffer are `atcd`'s and are the `Sink`'s job.

- **Address.** `127.0.0.1:7319`, loopback only; `ATCD_OTLP_ADDR` overrides it. The receiver never listens on another interface. The port is not 7318, which RopeShift's `ropeshiftd` uses, because a CLI exports to one endpoint only: a machine that runs both points the CLIs at `atcd`, and `atcd` forwards a copy ([Optional forwarding](#optional-forwarding)). When the bind fails, `atcd` keeps running, logs the error with the process that holds the port when `lsof` can name it (`held_by`), and raises the machine warning `otlp_unavailable`.
- **Routes.** `POST /v1/metrics` and `POST /v1/logs` with `Content-Type: application/json`. A protobuf body is refused with 415, a body over 4 MiB with 413, malformed JSON with 400, and every other route with 404. Another method on these routes is refused with 405. A gzip body is accepted, and its decoded size has the same limit. A request that carries an `Origin` header or names a host other than loopback is refused with 403, because that is what a rebinding page sends. Traces are not served; Codex's `trace_exporter` stays `none` and Claude Code sends none.
- **Answer.** `200` with `{}` once the request is parsed, redacted, and queued in memory. The answer never waits for an upload.
- **Temporality.** The receiver accepts delta and cumulative sums. For a cumulative series, it remembers the last value per series and adds only the increase; a lower value means the CLI restarted, and the receiver adds the new value whole, and so is the first value of a series it does not remember (after a restart of `atcd`, a cumulative series is therefore counted again from its first value, which a delta series never is). The rule is in the usage collector of `atcd` (`internal/daemon/usage`), which remembers at most 20,000 series and forgets one after 2 hours without a point; the receiver itself passes every point on. For a histogram the sum and the count are kept the same way. Unverified: which temporality each CLI uses by default.
- **Order of work.** Parse, [redact](#redaction), [label](#joining-sessions), then aggregate into [rollups](#rollups) and, when configured, [forward](#optional-forwarding).

## Native telemetry settings

These settings live in each machine's CLI configuration, written by the owner or the owner's configuration management, so they also cover sessions started by hand. Both CLIs send OTLP over HTTP with JSON to the local receiver. Verified on December 13, 2026, from the official documentation and source: Claude Code supports `OTEL_EXPORTER_OTLP_PROTOCOL` values `grpc`, `http/json`, and `http/protobuf`, and its default for HTTP endpoints is `http/protobuf`, so the JSON protocol must be set explicitly. Codex's `[otel]` table accepts an `otlp-http` exporter with `protocol = "json"`.

### Claude Code

Claude Code reads these keys from the `env` object of `~/.claude/settings.json`. The block is copy-ready: merge its `env` keys into the file's `env` object. A test (`TestSpecSnippets`) reads the block from this file and checks it against the names the receiver and the collector use.

<!-- snippet:claude-env -->
```json
{
  "env": {
    "CLAUDE_CODE_ENABLE_TELEMETRY": "1",
    "OTEL_METRICS_EXPORTER": "otlp",
    "OTEL_LOGS_EXPORTER": "otlp",
    "OTEL_EXPORTER_OTLP_PROTOCOL": "http/json",
    "OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:7319",
    "OTEL_METRIC_EXPORT_INTERVAL": "10000"
  }
}
```

Requirements:

- Claude Code appends `/v1/metrics` and `/v1/logs` to the base endpoint, which matches the receiver's routes.
- `OTEL_LOG_USER_PROMPTS`, `OTEL_LOG_ASSISTANT_RESPONSES`, `OTEL_LOG_TOOL_DETAILS`, `OTEL_LOG_TOOL_CONTENT`, and `OTEL_LOG_RAW_API_BODIES` must stay unset; all five are off by default. `atcd` raises the machine warning `telemetry_content_enabled` when the settings file sets any of them to a value other than empty, `0`, or `false`.
- `OTEL_METRICS_INCLUDE_SESSION_ID` defaults to true and must not be set to `false`, because the join needs the session ID on every metric.
- The metric export interval is 10 seconds, so a one-minute rollup holds about six exports. Logs keep their default 5-second interval.
- The settings carry no `OTEL_RESOURCE_ATTRIBUTES` and no `host.name`. `atcd` supplies the machine name itself, and the receiver ignores any resource attribute with a label key from [Labels](#labels).
- The settings do not need to turn off account attributes such as `OTEL_METRICS_INCLUDE_ACCOUNT_UUID`, because the receiver deletes them whatever the CLI sends.

The metrics used are `claude_code.session.count`, `claude_code.token.usage` (attribute `type`: `input`, `output`, `cacheRead`, `cacheCreation`), `claude_code.cost.usage`, `claude_code.active_time.total`, `claude_code.lines_of_code.count`, `claude_code.commit.count`, `claude_code.pull_request.count`, and `claude_code.code_edit_tool.decision`. The events are `claude_code.user_prompt`, `claude_code.api_request`, `claude_code.tool_result`, and `claude_code.api_error`. Docs: <https://code.claude.com/docs/en/monitoring-usage>.

### Codex

Codex reads an `[otel]` table in `~/.codex/config.toml`. The keys match `OtelConfigToml` in `codex-rs/config/src/types.rs`. An `otlp-http` exporter requires `endpoint` and `protocol` (`binary` or `json`). `exporter` carries logs and events and defaults to `none`. `metrics_exporter` defaults to `statsig`, so it must be set to the same kind of exporter. `trace_exporter` stays `none`.

<!-- snippet:codex-otel -->
```toml
[otel]
environment = "codeatc"
log_user_prompt = false
exporter = { otlp-http = { endpoint = "http://127.0.0.1:7319/v1/logs", protocol = "json" } }
metrics_exporter = { otlp-http = { endpoint = "http://127.0.0.1:7319/v1/metrics", protocol = "json" } }
trace_exporter = "none"
```

Codex sends endpoints and header values exactly as written, with no environment expansion, so the settings carry the full signal paths.

The metrics used are `codex.turn.token_usage`, `codex.turn.cost_microusd`, `codex.turn.e2e_duration_ms`, `codex.turn.ttft.duration_ms`, `codex.tool.call`, and `codex.tool.call.duration_ms`, named in `codex-rs/otel/src/metrics/names.rs`. `codex.turn.token_usage` carries its type in the attribute `token_type`, whose values are `input`, `cached_input`, `cache_write_input`, `non_cached_input`, `output`, `reasoning_output` and `total`: the strings are in the 0.177.3 binary next to the metric's name. The events are `codex.conversation_starts`, `codex.api_request`, `codex.sse_event`, `codex.user_prompt`, `codex.tool_decision`, and `codex.tool_result`. Unverified: the names other than `codex.user_prompt` and `codex.tool_result` in the 0.177 source; they come from the docs at <https://learn.chatgpt.com/docs/config-file/config-advanced>.

## Redaction

The receiver strips identity and content attributes before it aggregates or forwards anything, as a defense that holds even when a CLI setting is wrong. Nothing leaves the machine unredacted.

- On all signals, delete `user.email`, `user.account_uuid`, `user.account_id`, and `organization.id`, and every other attribute in the `user.` and `organization.` namespaces, as RopeShift does: both namespaces are identity.
- On log records, delete `prompt`, `arguments`, `output`, `last_agent_message`, and every attribute whose name ends in `_body`. Codex logs tool `arguments` and an `output` preview on `codex.tool_result` regardless of `log_user_prompt` (`codex-rs/otel/src/tool_result.rs`).
- On log records, keep the record body only when it is an event name that starts with `claude_code.` or `codex.`; otherwise replace it with an empty string.
- Keep `prompt_length` and `success`.

The rollup itself holds only numbers, model names, and the labels below, so redaction matters most for forwarded records. A test posts a record that carries every deleted attribute and checks that neither the stored rollup nor the forwarded body contains it.

## Labels

Every data point that `atcd` aggregates, and every one it forwards when `ATCD_OTLP_FORWARD_LABELS=1`, carries these attributes in addition to what the CLI sent. The `ropeshift.*` names follow RopeShift.

| Attribute | Meaning | Kept in `usage_minute` as |
|---|---|---|
| `host.name` | Machine: `alpha`, `beta`, … | `machine_id` |
| `ropeshift.worker` | The machine whose `atcd` reports the session; equal to `host.name` | `machine_id` |
| `ropeshift.project` | Project registry name, or `unassigned` | `project_id` |
| `ropeshift.lane.id` | Lane ULID | `lane_id` |
| `ropeshift.generation` | Generation within the lane | `generation` |
| `session.id` | Provider session ID: Claude `session.id`, or Codex `conversation.id` | `provider_session_id` |
| `lab.provider` | `claude` or `codex` | `provider` |
| `lab.kind` | `managed` or `observed` | Through `lane_id` to `sessions.kind` |
| `lab.role` | `driven`, `coordinator`, `worker`, or a project role's slug (release A7; at most 8 a project), as in `data-model.md` | Through `lane_id` to `sessions.role` |

`atcd` sets every attribute. A CLI value for one of these keys is overwritten. Unverified: RopeShift's exact meaning of `ropeshift.worker` and `ropeshift.generation` in its `docs/telemetry.md` at `a830cb4`, which was not at hand when this was written. Only the names are settled.

### Project resolution

`atcd` resolves `ropeshift.project` from the session's working directory, and the first matching rule wins.

1. The origin remote of the enclosing Git repository is the URL of a repository of a project in the console's project registry, which `atcd` receives with desired state. URLs compare as `<owner>/<repo>`, ignoring case, so a checkout belongs to the project that lists its repository wherever it lives: in a workspace, under another name, or away from its checkout path. A repository nested in another one has its own `.git`, so a directory resolves by its innermost repository. When several projects list the repository, the one with a checkout path that holds the directory wins, and otherwise the first.
2. The longest checkout path prefix in the registry. Every repository of a project has its own checkout path, and a working directory inside any of them resolves to the project; the longest path wins across every repository of every project. Each persisted lane worktree of a project (`worktree_paths`, [worker-protocol.md](./worker-protocol.md#configurable-worktree-roots)) is a prefix beside its checkout paths. From release A6 a project's folder paths ([folders.md](./folders.md#project-resolution)) are prefixes beside its checkout paths, so a session started by hand inside a folder lands in the folder's project; when one path is a folder of several projects, the project with `write` access to it wins, else the first in the registry, which lists projects oldest first. This places a directory that is not in a Git repository, or whose repository no project lists.
3. A worktree path below the machine's worktree root of desired state, `<worktree root>/<project>/<repository>/<lane>/` (or `<project>/<lane>/` for a worktree made before projects had repositories): the `<project>` component. While desired state names no root (`""`) this rule places nothing; from a console that sends no `worktree_root`, the root is `~/development/.worktrees`.
4. The `origin` remote of the enclosing Git repository, as `<owner>/<repo>`.
5. The base name of the Git top-level directory.
6. `unassigned`.

There is one implementation (`usage.ProjectResolver`), fed by the registry of the last desired state. The usage collector labels points with it, and session discovery takes its `ID` as `Config.Project`, so a session's row and its rollups name the same project. Rules 1 and 2 answer with the registry project's ID and slug, whichever of its repositories matched; rows and rollups carry the project, not the repository; rule 3 answers with the component, and also with that project's ID when the component is the slug of a registry project (a worktree of a registered project is that project's session); rules 4 to 6 name no registry project. The Git rules read `.git` and its config as files and cache what they read for a minute; the registry is matched on every call, so a repository added to a project places its running sessions within a discovery cycle.

### Joining sessions

`atcd` labels every session the same way, whether the console launched it, discovery found it, or the owner started it by hand, because it joins IDs instead of relying on anything the CLI was started with.

1. **Read the ID.** Claude Code puts `session.id` on its metrics and events. Codex puts `conversation.id` on its log events, but not on its metrics.
2. **Look it up.** `atcd` finds the discovery record whose provider and provider session ID match, and takes its lane ID, generation, project, kind, and role. After a Claude `/clear`, the session ID changes and the lookup finds the new generation.
3. **Wait briefly.** When no record exists yet, `atcd` holds the points for up to 30 seconds, because discovery runs within 10 seconds of a session starting. After that, it keeps them unattributed: no lane, project `unassigned`, and the provider session ID kept.
4. **Attribute Codex metrics.** A Codex metric point with no conversation ID goes to the one Codex session on that machine that was `working` during the rollup minute. When none or several were, the point stays unattributed and carries only the machine, provider, and model. Per-session Codex totals therefore come from layer 2, and the open questions list this limit.
5. **Set the machine.** `host.name` always comes from `atcd`, never from the CLI.

A managed launch sets no telemetry variables ([terminal.md](./terminal.md#environment)).

## Rollups

`atcd` aggregates the labeled points into one rollup per session, model, and minute. A rollup is one `usage.minute` event, defined in the [data model](./data-model.md#event-catalog).

- **Key.** Machine, provider, provider session ID, model, and the UTC minute. Unattributed points use an empty provider session ID.
- **Closing.** A minute closes 20 seconds after it ends, and `atcd` journals one event for it. A point stamped inside a closed minute is added to the minute that is open. Points are stamped with their own end time, or with the arrival time when they have none.
- **Shutdown.** A graceful stop closes and journals every open minute. A crash loses at most the open minute and the 20-second grace period.
- **Idempotency.** The console adds each event to its row once, because the upload's `seq` rules skip an event that was already processed ([worker-protocol.md](./worker-protocol.md#event-upload)).

Fields come from these points:

| Field | Claude Code | Codex |
|---|---|---|
| `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_creation_tokens`, `reasoning_tokens` | `claude_code.token.usage` by `type` | `codex.turn.token_usage` by type |
| `cost_usd` | `claude_code.cost.usage`; the price table when absent | `codex.turn.cost_microusd` divided by 1,000,000; the price table when absent |
| `active_ms` | `claude_code.active_time.total`, converted from seconds | Sum of `codex.turn.e2e_duration_ms`. Unverified: that turn time approximates active time. |
| `request_count` | `claude_code.api_request` events | `codex.api_request` events |
| `error_count` | `claude_code.api_error` events | `codex.api_request` events that report a failure. Unverified: the failure field. |
| `detail` | Lines of code added and removed, commits, pull requests, edit decisions by result, errors by status, and the sum of request durations | Tool calls by tool and result, errors by status, and the sums of request duration, turn duration, and time to first token |

Token types are the same for both providers. Claude's `input_tokens`, `output_tokens`, `cache_read_input_tokens`, and `cache_creation_input_tokens` in transcripts, and the `type` values `input`, `output`, `cacheRead`, and `cacheCreation` in telemetry, map to `input`, `output`, `cache_read`, and `cache_creation`. For Codex (`token_count.info.total_token_usage` in rollouts), `input` is `input_tokens` minus `cached_input_tokens`, `cache_read` is `cached_input_tokens`, `cache_creation` is `cache_write_input_tokens`, `output` is `output_tokens`, and `reasoning` is `reasoning_output_tokens`. The Codex rollout fixtures show that `input_tokens` includes the cached tokens: `cached_input_tokens` is never above it, and `total_tokens` is `input_tokens` plus `output_tokens`. Unverified: what `cache_write_input_tokens` and `reasoning_output_tokens` count, which were 0 in every fixture, and how `codex.turn.token_usage` names its types.

How the usage collector (`internal/daemon/usage`) applies these rules, where the table leaves a choice:

- **Labels in a rollup.** `project_id` of a rollup is the project's label, which is its registry slug when [rule 1](#project-resolution) matched, the project of the worktree path, `<owner>/<repo>`, or the base name of the repository otherwise; an unplaced session sends none, and the console stores none (a chart shows it as `unassigned`). A rollup of a session the console knows by lane carries the lane and the generation in its envelope. A rollup whose payload names no project takes the slug of its session's project at the console. `lab.role` is not set by `atcd`, which does not know the role of an observed session; the console reads it through the lane.
- **Time of a rollup.** The event's `occurred_at` is the last millisecond of its minute. The point's time is its own, unless that is more than an hour old or 5 minutes ahead of its arrival, and then it is the arrival time.
- **Codex types.** `input` is `non_cached_input` when Codex reports it and `input` minus `cached_input` otherwise; `cache_read` is `cached_input`, `cache_creation` is `cache_write_input`, `output` is `output` and `reasoning` is `reasoning_output`, which is part of the output and has no price of its own. `total` is ignored.
- **Requests and errors.** Only log events count as requests: `claude_code.api_request` and `codex.api_request` as `request_count`, `claude_code.api_error` as `error_count` with `errors_by_status[status_code]`. A Codex request failed when `success` is false, its HTTP status (`http.response.status_code`, `status_code` or `status`) is 400 or more, or it has an `error.message`; unverified against a failing request. Its status is the number, or `unknown`. Metrics of the same names are not counted again.
- **Detail keys.** The keys are those of `protocol.Detail*`: `lines_added`, `lines_removed`, `commits`, `pull_requests`, `edit_accepted`, `edit_rejected`, `request_ms_sum` (from the event's `duration_ms`), `turn_ms_sum` with `turn_count` and `ttft_ms_sum` with `ttft_count` (a histogram's sum and count), `errors_by_status` (an object of counts by status) and `tool_calls` (an object of objects: tool, then `ok` or `error`, which a call's `success` decides). The counts make the averages of the Codex page. Unverified: the attribute names `tool` and `success` of `codex.tool.call`.
- **Cost.** A bucket takes the CLI's figure (`claude_code.cost.usage`, or `codex.turn.cost_microusd` divided by 1,000,000) when any point of it had one, and otherwise the price table's estimate of its tokens, and none when the model is not in the table.
- **Empty minutes.** A bucket with no tokens, cost, active time, requests, errors or detail (a `claude_code.session.count` alone) is not sent.
- **Held points.** A point whose session has no discovery record, or none with a lane yet, waits for up to 30 seconds. After that it is added without a lane; when the record exists but has no lane yet, the point keeps its project. The collector's memory of resolved sessions (2,048) lets a point that arrives after its session ended, or after `/clear` changed the ID, still find its lane.

### Buffering when the console is unreachable

A laptop away from the network keeps its rollups on disk and uploads them in order when the console is reachable again. Rollups travel in the same journal as every other event (`~/.local/state/atcd/journal.db`), so no second queue exists.

- **Cap.** Rollups that have not been uploaded are kept for 7 days or 50 MB of payload, whichever limit is reached first. Other events are never dropped by this cap.
- **Drop order.** The oldest rollups go first. The journal's `seq` numbers must stay gapless, so `atcd` replaces a dropped rollup's payload with the marker `{"dropped": true, "minute_at": <its minute>}` and keeps its `seq` and ID. The console counts a marker toward the high-water mark, applies nothing, and shows the gap in charts.
- **Upload.** On reconnect, `atcd` uploads the backlog in ascending `seq`, in batches of at most 500 events, like any other event. Live state events share the same order, so a long backlog delays them by the time it takes to upload.
- **Clean-up.** Uploaded rollups follow the journal's rule: deleted 24 hours after the console confirms them.

### Optional forwarding

`atcd` can also forward a copy of the telemetry it receives to another OTLP/HTTP JSON receiver, such as RopeShift's `ropeshiftd`. It is off by default.

- **Setting.** `otlp_forward_endpoint` in `atcd`'s configuration, empty by default: the environment variable `ATCD_OTLP_FORWARD_ENDPOINT`, an `http` or `https` URL. When set, `atcd` posts each accepted request to `<endpoint>/v1/metrics` or `<endpoint>/v1/logs` as OTLP/HTTP JSON.
- **Content.** The request as the CLI sent it, with every record of every provider and every attribute the CLI wrote (the resource's `host.name` and `session.id` included), minus what [redaction](#redaction) deletes. Redaction is not optional: nothing leaves the machine unredacted. No label is added, so the receiver on the other end sees what it would have seen from the CLI.
- **Labels.** `otlp_forward_labels`: the environment variable `ATCD_OTLP_FORWARD_LABELS=1` adds the [labels](#labels) to each data point and log record instead: the labels of its session (the machine, the worker, the provider and the project `unassigned` when the session is not known, and the lane, the generation, the provider session ID and the kind when it is), a label the CLI sent is replaced, and a label key in the request's resource attributes is dropped. A point with no session ID, such as a Codex metric, carries the machine, the worker, the provider and the project `unassigned`: the forward does not wait for the join of a minute's end. Off by default.
- **Headers.** The forward carries over the headers of the request atcd received: every `x-*` header and each header named in `ATCD_OTLP_FORWARD_PASS_HEADERS` (comma-separated, optional); never `Host`, `Content-Length`, `Content-Type`, `Content-Encoding`, `Connection`, `Origin`, or a cookie. This is how a token a sender holds (RopeShift's `x-ropeshift-telemetry` lane token, which RopeShift gives the sessions it launches in `OTEL_EXPORTER_OTLP_HEADERS`) reaches the target. atcd's own receiver stays tokenless. A header value is never logged.
- **Require header.** `ATCD_OTLP_FORWARD_REQUIRE_HEADER` (optional, such as `x-ropeshift-telemetry`): when set, only requests that carry that header are forwarded, and the others are skipped silently and not counted as failures. A machine that runs RopeShift sets it to `x-ropeshift-telemetry`, because RopeShift rejects requests without a lane token (401) and sessions it did not launch have none.
- **Failure.** Best effort: a failed post is counted, never retried or buffered, and never delays the rollups. It is logged once per streak of failures, and once more when a post succeeds again; a 401 or 403 reads "the forward target refused the request (authentication)". Requests wait in a queue of 256, and one that finds it full is counted as failed.

**A machine that runs RopeShift keeps both.** `ropeshiftd` listens on `127.0.0.1:7318`, and `atcd` on `127.0.0.1:7319`. The CLIs export to 7319 only (the settings above), and `atcd` forwards the copy to RopeShift: set `ATCD_OTLP_FORWARD_ENDPOINT=http://127.0.0.1:7318` and `ATCD_OTLP_FORWARD_REQUIRE_HEADER=x-ropeshift-telemetry` in the environment of the `atcd` service. RopeShift then receives the same telemetry it did when the CLIs exported to it directly. A machine without RopeShift sets nothing.

## Live usage in the console

The console's live numbers come from `atcd`'s events and relay, which `data-model.md` and `worker-protocol.md` define. Charts read the stored rollups.

- `usage.session`: cumulative counters per generation, with `provider` (the session's; the console labels the row with the provider of the session the event names, and leaves a row unattributed when the two differ); atcd tags it with the machine's current account for that provider when it sends it, so a generation whose counters span a sign-in change, or that discovery finds again after a restart, is labelled with the account in use at the time it is sent, the token fields above, `context_tokens`, the context use (`context_used_tokens`, `context_window_tokens`, `context_pct`; see [Context use](#context-use)), `cost_usd` (the API-equivalent estimate), and `source` `transcript`. `atcd` sends it at most once per 60 seconds while counters change, and once when the generation ends. Session discovery computes `cost_usd` with `Config.SessionCost` (the status line's figure for a Claude session that has one) and then `Config.Prices` (`internal/pricing`); with neither it sends none. The daemon sets both when it runs discovery: `pricing.Default()` and the usage collector's `SessionCost`, and the collector's `SessionContext` beside them. The live summary's `cost_usd` is computed the same way.
- `usage.minute`: the per-minute rollup from the [Rollups](#rollups) section, sent when its minute closes.
- `usage.window`: one event per changed reading, with `provider`, `window_name`, `used_pct`, `resets_at`, `window_minutes`, and `source` (`statusline` or `codex_token_count`). `atcd` also sends `plan_type` when the source has it. Times in this event are epoch milliseconds: `atcd` converts `resets_at` from the epoch seconds that the drop file and Codex rollouts carry, and from RFC 3339 strings, before it reports them.
- The `live` relay's `summary`, every `summary_interval_ms` while a browser watches: per-session state and counters.
- "Today" sums UTC slots whose coverage starts in today in the display zone (`time_zone`); it does not add cumulative session snapshots again. `store.DayStart(t, zone)` computes local midnight.

## Context use

Each session shows how full its context window is: `context_used_tokens` of `context_window_tokens`, and `context_pct`, a share from 0 to 100 with two decimals. The three fields of `usage.session` are all present or all absent, and an unknown window is absent, never 0%. Both CLIs report usage, so a live session with no context use is a gap in a source, not a normal state; see the warning below.

**Claude.** The tokens in use are the input, cache read and cache creation tokens of `context_window.current_usage` in the session's status line drop file, when the file was written (`written_at`) no earlier than the newest assistant record of the transcript. Otherwise they are `context_tokens`: the same three counts of the newest assistant record of the transcript (subagents do not count; the lines of one message repeat its usage and are never summed). The window, in the order `atcd` tries:

1. `context_window.context_window_size` of the drop file (the contract below carries `context_window` unchanged);
2. 1,000,000 when the file's `model.id` ends in `[1m]`;
3. the model table, by the transcript's model id (a provider prefix or date suffix does not matter): 1,000,000 for an id with `[1m]` and for `claude-opus-5-5` and `claude-sonnet-5-5`, whose default window is 1M (Claude Code 2.1.332 on macOS and 2.1.346 on Linux report `context_window_size` 1000000 for `claude-opus-5-5` without `[1m]`); 200,000 for every other model, Haiku included, or 1,000,000 when the session holds more than 200,000 tokens, which only a 1M window can.

The percentage is used over window, so the label and the tooltip always agree. With no tokens from either source, `context_window.used_percentage` of the drop file stands in. A session with none of them has no context use. Tokens over the window mean the sources disagree: `context_pct` is clamped to 100 and `atcd` logs one warning per session while it lasts, with the model, tokens and window.

`atcd` derives the context use on every discovery cycle, not only when the transcript grows, so a drop file that appears or changes reaches the console in the next `usage.session` (at most one a minute). It reads the drop directory once on the first lookup when the 5-second poll has not run yet, so the first report after a restart already has it. A session has no drop file until Claude Code runs its status line command after the directory and the status line step exist, and that can take long: with Claude Code 2.1.346 on Linux (December 13, 2026), the step was installed at 22:01 and a session that sat at its prompt with a background task, then behind a permission prompt, wrote its first file at 22:19. Until then the model table decides the window.

**Codex.** From the newest `token_count` of the thread with an `info` (the first thread of the session, as `context_tokens`): `info.model_context_window` is the window and `info.last_token_usage.total_tokens` the tokens in use, as Codex's own status line counts them. That line takes 12,000 tokens of fixed prompt out of both sides, so `context_pct` is `(used - 12000) / (window - 12000)`, never below 0; the tokens and window shown stay the raw ones. (Verified against the `token_count` shape of Codex 0.172.0 and 0.177.3; the 12,000 baseline is Codex's `BASELINE_TOKENS`, recalled from its source and not verified against a running 0.177.3.)

**Warning.** A session that has lived 60 seconds with no context use, once its transcript is read, gets the warning `context_unknown` and one log line naming the missing source (no transcript, no assistant request and no status line reading, no `token_count`, no `model_context_window`). The owner sees it among the session's warnings.

**Console.** The owner session routes carry the three fields of the session's newest `usage.session` (`null` while unknown), and the web UI shows "ctx 54%" with the tokens as its tooltip ("536k of 1M tokens"), red from 80%, and a thin bar along the top edge of the card, neutral under 60%, amber from 60% and red from 80%.

## Subscription windows

Subscription limits belong to a subscription, not a session or provider. A provider can have several subscriptions. The console shows the newest reading per subscription and window, with every reporting machine. Old readings and usage without a subscription are explicitly unattributed. A reading is a lower bound on current use, because claude.ai, ChatGPT, and other machines spend from the same windows.

### Subscription detection and assignment

The console sends a random 256-bit per-console `subscription_hmac_secret` in authenticated desired state, never in owner or agent APIs, events, or logs. `atcd` keeps it only in memory. It derives a lowercase hexadecimal HMAC-SHA-256 over the UTF-8 JSON array `["codeatc-subscription-v1", provider, account, organization]`. Plan is metadata, not part of the identity: a plan change keeps the subscription. The console receives the digest, an allowlisted plan type, and the signed-in account's email as the provider's CLI reports it. The plan is the account's, not the machine's: the console keeps the plan of the newest event by `occurred_at`, so a backlog that an offline machine uploads later, with the plan it knew, does not set the plan back ([data-model.md, "Subscriptions"](./data-model.md#subscriptions)). No other account data leaves the machine, and none enters telemetry.

[Subscription initialization and recovery](./data-model.md#subscriptions) are enforced by the store, including reports received before the first desired-state read.

Verified locally on December 25, 2026, without recording values:

- Claude Code exposes `oauthAccount.accountUuid` and `oauthAccount.organizationUuid` in `~/.claude.json`; Linux credentials metadata also exposes `claudeAiOauth.accountUuid`, `organizationUuid`, and `subscriptionType` in `~/.claude/.credentials.json`. Read only these metadata fields, never use or forward access or refresh tokens. Prefer the credentials metadata account, falling back to the config account. A missing organization is the empty string.
- Codex's stdio app-server `account/rateLimits/read` returns `accountId` and `rateLimits.planType` together. `account/read` exposes `userId`, `account.type`, `account.email`, and `account.planType` in its schema; the rate-limit account ID is preferred for the digest because it names the account of that reading. Detection's stdio session also sends `account/read` (`refreshToken: false`, id 3) after `account/rateLimits/read` and reads only `account.email`. A null account, or one without an email (an API-key login), has none. No Codex auth file is read. The proxy did not answer the JSON-line probe; use a bounded stdio app-server read. Missing `accountId`, older CLIs, API-key accounts, and unreadable metadata remain unattributed and support manual assignment.

Account email. The email that `atcd` reports comes from the provider CLIs' own commands, run in the agents' environment, and never from a file atcd reads.

- **Claude:** `claude auth status --json`, with a 10-second limit, no stdin, and at most 64 KiB of standard output kept. Read only `loggedIn`, `orgId`, `email` and `subscriptionType`. It runs when the file metadata changes, five minutes after an answer, ten minutes after a lookup without a usable answer, and on a wake (a provider sign-in or the panel's Refresh), so a stale file cannot hide a live account switch. It starts a Node CLI, which is why it does not run every pass. [Claude live identity](#claude-live-identity) says which key and email a lookup gives.
- **Codex:** every detection pass, in the same stdio session that reads the rate limits. It starts no other process. A failed lookup (a timeout, output that is not JSON, a refused read, or one the app-server did not answer within 3 seconds of the rate-limit read) keeps the last email of the same digest. An answer without an email reports none.
- **Both:** an email is 3 to 254 bytes with one `@`, something on both sides, and no space, control character, `<`, `>`, `"` or `,`; anything else counts as none. `atcd` logs neither the email nor the command's output, at any level.

Unverified: the output of `claude auth status --json` when signed out or signed in with an API key, and `account/read` for an API-key login. For Claude, a signed-out answer (`loggedIn` false) clears detection, and an answer without `orgId` (as an API-key login would give) counts as no usable answer. For Codex, an API-key login has no email.

Detection reads where the agents' environment puts the credentials ([terminal.md](./terminal.md#environment), steps 1, 3 and 4): Claude Code's metadata under `CLAUDE_CONFIG_DIR` (`.credentials.json` and `.claude.json` there; checked on December 26, 2026 with Claude Code 2.1.353 in a disposable home directory, where it wrote `.claude.json` inside that directory) when the env file sets it, and Codex's app-server, and the rate-limit probe, run with that environment, so `CODEX_HOME` applies. While `atcd` refuses the env file, detection reports nothing rather than read another root, and the machine carries the warning `env_refused`, which its Subscriptions panel shows ([console-api.md](./console-api.md#subscriptions-and-provider-sign-in)). Detection is sampled once a minute and on receipt of a new secret. The bounded Codex stdio read also supplies fresh windows from the same response. Historical rollout or drop-file readings older than the first detection of the current login by more than one minute are left unattributed; the daemon does not guess which account produced them. A status line reading more than one minute older than the provider's first detection of the current `atcd` run is not journaled while detection has a key for the provider. This includes both a replay after a restart (`atcd` keeps no memory of what it reported) and a reading written while `atcd` was down that the console never received. A replay could add an unattributed row beside an attributed one; the never-sent reading is also discarded because the drop file names no login, and attributing it would guess. With no key (signed out, or no detection), the reading is journaled unattributed, since the machine's own readings are all its usage view has. A reading written after the first detection, but before a later change of login in the same run, is unaffected by this discard rule. `usage.subscription` reports the current digest, plan and email for each provider, including an empty digest when detection becomes unavailable. A Codex read that fails (a timeout, or an app-server that does not answer) is not unavailability: the last answer's detection stands, and the pass reports nothing for Codex, until reads have failed for 10 minutes since the last one that answered (or since `atcd` started, before any has); then detection reports an empty digest. The keep has a cost: when the login changes outside CodeATC and the reads then fail, a Codex window that session discovery reads from a rollout of the new login carries the previous login's digest, for at most those 10 minutes (the probe's windows are unaffected, since they come only from a read that answered). After a provider sign-in through CodeATC ([terminal.md](./terminal.md#provider-sign-in)), which may have changed the account, the next read that fails keeps nothing: the pass reports an empty digest. `usage.minute`, `usage.session`, and `usage.window` carry the digest at collection time, whichever part of `atcd` read them: a Codex window that session discovery reads from a rollout is tagged like one from the app-server, and a session's `usage.session` with the login of the provider it names. The exception is a status line window of a Claude session of an earlier login, which carries that login's digest ([Claude status line drop file](#claude-status-line-drop-file)). For 5 minutes after `atcd` starts, a `usage.window` reading or a `usage.session` whose provider has had no detection pass since the secret arrived waits in memory (at most 256 of both kinds together; past that, a newer one is journaled at once, with whatever detection knows, ahead of the waiting ones) and is journaled with the digest once the pass has run; when no pass comes in that time (an older console that sends no secret, a refused env file), the waiting readings are journaled with none, as before, on the first detection tick after the 5 minutes: up to about 6 minutes after the start, plus the Codex read's 15-second timeout. A graceful stop of `atcd` journals the waiting readings at once, with whatever detection knows then (none when no pass has run), because a waiting reading lives only in memory and its source (session discovery's offsets, for one) already counts it journaled. A waiting reading whose journal write fails on release is logged and dropped, not retried. A reading waits so that a restart does not leave the readings of its first seconds unattributed. Buffered events keep their original digest. Detection never retrospectively attributes old rows. A changed login starts a different subscription; missing metadata, with no live Claude answer to name the account, must clear the previous detection.

The owner can rename a subscription, merge subscriptions of the same provider, and split by creating a subscription and assigning a machine/provider to it. A manual assignment overrides detection when the console ingests subsequent reports until cleared; reports queued on an offline daemon use the override in effect when uploaded. Stored rows do not change on assignment. Merge moves existing attributed usage and detection aliases to the target; split does not rewrite historical rows. The UI adds plan and machine names. Launch ceilings, role machine ranking, and the current windows in `atc hosts` give each machine the newest reading of each window of its effective current subscription, whichever machine reported it: a window is the account's, so a machine that reports none of its own (a new machine whose status line writes no drop file, say) shows, and is limited by, what its account's other machines report. Of two readings of a window at the same instant, the one of the lowest machine ID counts. Readings of older subscriptions remain in historical Usage views. With no effective subscription, only the machine's own unattributed readings apply. Missing matching readings remain unknown. The Machines page and `atc hosts` show the effective subscription per provider.

The Usage page shows tokens, API-equivalent estimate, and distinct sessions by subscription over the selected range, stacked by provider. Its window charts are per subscription and include the machines of each reading. Historical rows remain “Unattributed”; no plan-based guessing is allowed. Subscription summaries respect the provider, machine, project, and lane filters. Daily subscription rollups preserve attribution beyond minute retention; pre-migration daily rows are unattributed.

#### Claude live identity

The files can be stale: on macOS the credentials live in the Keychain, so `~/.claude.json` can still name the account that was signed in before a switch. Detection therefore reads both the files and the live answer of `claude auth status --json`, which gives an organization (`orgId`) and an email but no account ID. One answer decides the key and the email together, so a key is never paired with another answer's email.

The live `orgId` is the same value as `oauthAccount.organizationUuid`, and the same file holds `oauthAccount.emailAddress`. `atcd` reads that file email only to compare it with the live one; it never reports, stores or logs it.

- **The files are current** only when the live `orgId` equals the files' organization and, when `oauthAccount.emailAddress` is present, it equals the live email, ignoring case. The key is the files' digest, unchanged, so existing subscriptions and their history stay; the email is the live one. The email check tells two seats of one organization apart.
- **Otherwise** the key is the HMAC-SHA-256 over the JSON array `["codeatc-subscription-v1", "claude", "live:" + orgId + ":" + lowercase(email), orgId]`, with the live email. When the live answer has no email, the third element is `"org:" + orgId`. These are four elements and no plan, like every subscription key, so a plan change keeps the subscription; the `live:` and `org:` prefixes keep the input apart from every account UUID. The plan reported with the key is the live `subscriptionType`, when it is an allowlisted one. When the files name no account, the live answer alone gives the key. When they name one, `atcd` logs the mismatch once at info level, with no identifier and no email.
- **No usable answer** (the CLI is missing, fails, prints something else or names no organization) keeps the last live identity, key and email, while the file metadata is the same as when that answer was read; a change of the files or the next answer ends it. With no earlier answer, the key is the files' and no email is reported. A failure never moves the machine back to a stale file's subscription.
- **A signed-out answer** (`loggedIn` false) clears detection: the provider has no key, and the machine's usage is unattributed until a sign-in.

The CLI runs when the file metadata changes, on a wake (including a console sign-in), five minutes after a usable answer, and ten minutes after a lookup without one. Detection passes run once a minute, so a live sign-in change shows within six minutes, or within eleven after a lookup without a usable answer. The newest nonempty email for a key replaces the stored email, repairing an earlier incorrect label on the next correct report while preserving owner names. Switching accounts moves the machine's current assignment; old subscription labels and usage history stay with their original keys. No migration rewrites history.

One account on two machines can get two subscriptions: where the files are current it has the files' key, and where they are stale, the live one. The console's merge ([Subscription names](#subscription-names)) joins them and keeps both histories.

### Subscription names

A subscription's display name is, in this order:

1. The owner's name, when the owner set one: a rename, or a subscription the owner created.
2. The account's email, as last detected for the subscription.
3. The generated name, numbered per provider: "Codex subscription 1".

One SQL expression in the store (`subscriptionDisplayName`) implements the rule, and every reader gets the result in its `name` field. The Usage page (totals, limit cards, window charts and the Subscriptions tab), the Machines list (as each provider chip's title, the chip showing an email's domain or the name cut short) and Details, a machine's Subscriptions panel, and `atc hosts` and `atc_hosts` show the display name. Nothing else decides it, and no notification names a subscription.

- The owner's name is plain text of 1 to 80 characters, with no line break. It stays when the email changes. The Subscriptions tab shows the email under it ("Signed in as ...").
- An empty name (after trimming) in a rename clears the owner's name: the subscription shows its email again, or, with no email, a generated name, the next free "Codex subscription N", as for a new detection. The Subscriptions tab offers it as "Use the email", or "Use the generated name" when there is no email, for a subscription the owner named. Clearing a name the owner did not set changes nothing.
- The stored email follows the newest detection that has one; a report without an email never clears it. The email is display data on the subscription: the digest alone decides which subscription a report belongs to, and the email never takes part in matching, merging or attribution.
- A merge keeps the target's name, owner's or not, and gives the target the source's email when the target has none.
- Two subscriptions with the same email (one account in two organizations or workspaces) show the same name, with their plans beside it in the Subscriptions tab and panel, until the owner renames one. They are not told apart automatically.
- An older `atcd` reports no email, so its subscriptions keep their generated names. An older console ignores the field.
- The console shows the email unmasked, to the owner and to agents ([security.md](./security.md#subscription-fingerprints)).

### Window names

`atcd` names windows by duration, never by their position in the source.

| Duration | `window_name` |
|---|---|
| 300 minutes, or Claude `five_hour` | `five_hour` |
| 10,080 minutes, or Claude `seven_day` | `weekly` |
| Any other duration `N` in minutes | `m<N>` |

On one macOS machine, Codex rollouts showed two shapes within 14 days: plan `plus`, with a 300-minute `primary` and a 10,080-minute `secondary`; and plan `prolite`, with a 10,080-minute `primary` and a null `secondary`. The three newest Claude status line records there had `seven_day` without `five_hour`. A missing window is reported as absent, never as 0%.

### Freshness

The console computes freshness when it reads a window.

| State | Rule | Console shows |
|---|---|---|
| `fresh` | Observed in the last 15 minutes, and the reset time is still ahead | The percentage |
| `aged` | Older than 15 minutes, and the reset time is still ahead | The percentage, its age, and "at least" |
| `expired` | The reset time has passed | "Reset at <time>, no reading since". The percentage is unknown. |

Consumers such as the coordinator ceiling must treat `expired` as unknown. So must the [budget guard](./coordinators.md#budget-guard), whose pace of a window, `even_pct`, is where use would be now on an even pace through it: `100 × (1 − (resets_at − now) / window)`, the window's length its `window_minutes` or what its name says. A reading without a reset time or a length has no pace. While a live project's guard is on, the Usage page's window cards and a machine's Subscriptions panel draw a **pace mark** on each window's bar, a thin line at `even_pct`, and write the pace after the reading ("Pace 40%, 22 points ahead"); an expired card says "No reading: pacing cannot apply".

### Claude status line drop file

Claude Code passes the status line command a JSON object on stdin with `rate_limits.five_hour.used_percentage`, `rate_limits.five_hour.resets_at`, the same under `seven_day`, and `session_id`, `cwd`, `model`, `cost`, and `context_window`. The rate limits appear on Pro and Max plans after the first reply. The owner's status line script (the command `statusLine` names in `~/.claude/settings.json`) gains one step that writes a drop file for `atcd`. A record such a script may already keep is not reused: the one this was designed against floored percentages, mixed reset formats, and had mode 0644.

The contract:

- **Directory:** `$HOME/.local/state/atcd/claude-limits/`, the path `architecture.md` names. `atcd` creates it with mode 0700. The script writes only when the directory exists, so machines without `atcd` see no change.
- **File name:** `<session_id>.json`. The script writes nothing when `session_id` is absent or does not match `^[A-Za-z0-9_-]+$`.
- **Atomic write:** under `umask 077`, write `.<session_id>.json.tmp.$$` in the same directory, then `mv -f` it to the final name. The file mode is 0600. `atcd` ignores names that start with `.`.
- **Shape:** schema 1. `model`, `rate_limits`, `cost`, and `context_window` are copied from stdin unchanged, or null when absent.

```json
{
  "schema": 1,
  "source": "claude-statusline",
  "written_at": 1797185412,
  "ppid": 17869,
  "session_id": "6f0c2c1e-0000-4000-8000-000000000000",
  "cwd": "/home/user/development/owner/repo",
  "version": "2.1.332",
  "model": { "id": "claude-opus-5-5", "display_name": "Opus 5.5" },
  "rate_limits": {
    "five_hour": { "used_percentage": 41.5, "resets_at": 1797196800 },
    "seven_day": { "used_percentage": 12.0, "resets_at": 1797638400 }
  },
  "cost": { "total_cost_usd": 3.21 },
  "context_window": {
    "total_input_tokens": 177742, "total_output_tokens": 242, "context_window_size": 1000000,
    "current_usage": { "input_tokens": 2, "output_tokens": 242, "cache_creation_input_tokens": 492, "cache_read_input_tokens": 177248 },
    "used_percentage": 18, "remaining_percentage": 82
  }
}
```

Rules for both sides:

- `written_at` is epoch seconds from jq's `now`, so the step starts no extra process. `ppid` is the script's `$PPID` and is advisory; `session_id` is the join key. Unverified: that `$PPID` is the `claude` process, and that stdin carries `version` on 2.1.33x.
- The step runs inside the script's existing jq error handling. It must never fail the status line or delay its output.
- `atcd` requires `schema` 1, ignores files over 64 KiB, and accepts `resets_at` as epoch seconds or an RFC 3339 string. It reads files written in the last 7 days and deletes older ones.

How `atcd` reads the directory (`internal/daemon/usage`):

- **Which files.** Every 5 seconds it lists the directory. It reads a regular file (never a symbolic link) named `<session_id>.json` whose stem matches the pattern, whose `schema` is 1, whose `session_id` is its own name and whose `written_at` is within 7 days. A name that starts with a dot, a larger file, another schema and a file that is not JSON are ignored and counted. A file whose modification time is older than 7 days is deleted.
- **Which windows.** `rate_limits.five_hour` is the 300-minute window `five_hour` and `rate_limits.seven_day` the 10,080-minute window `weekly`; a key it does not know is ignored, and a window with no `used_percentage` is absent, never 0%. Each window takes the newest reading over the files of each login (next item), observed at the file's `written_at`.
- **Which login.** A Claude session keeps the token of the login it started under, so after a sign-in to another account the sessions started before it go on writing the earlier account's windows. A session takes the Claude login that detection reports when `atcd` first reads its file, with or without windows in it, and keeps it while the file exists. A reading of a session of the current login is tagged with the current key, like every reading. A reading of a session of an earlier login carries that login's key and plan, so it counts in that subscription's history and never against the current one's ceiling. A session first read while no login was detected reports no window once one is: its account is unknown. `atcd` keeps the logins in `claude-session-logins.json` in its state directory (mode 0600, written through a temporary file and a rename): by session ID, the key and plan of its login, and a keyed digest of the console secret they were derived with; never the secret, an email or an account ID. A session leaves the file with its drop file. After a restart, a session with a stored login reports no window until the first detection pass, and then keeps its stored login; other readings wait for that pass as every reading does. When the console secret changes (re-enrollment, another console), a stored key can't be compared with the current one: the sessions stored then report no window until their files go, rather than move onto the current login. A session that starts in the minutes between a sign-in and its detection takes the earlier login.
- **What it reports.** A `usage.window` event when a reading differs from the last one reported and at least 60 seconds have passed since that report (the console keeps one reading per minute, and a newer reading within the minute replaces the stored one), and the same reading again every 5 minutes while the status line keeps writing it newer, so that it stays `fresh`. A window whose reset time has passed is not repeated. A reading counts as reported only after its journal write succeeds. A failed write is eligible again on the next poll, even if the file is unchanged; each window independently retains its last successful report and its gap and refresh intervals.
- **Context.** `context_window.context_window_size`, `used_percentage` and the input and cache counts of `current_usage`, dated by `written_at`, are the session's reading for [Context use](#context-use), through the `SessionContext` hook of session discovery.
- **Silent status line.** A live Claude session that session discovery has followed, with its transcript, for 30 minutes and that has no file in the directory means the status line writes nothing for `atcd`: the step is missing, or it writes to another directory. `atcd` then logs one warning with the directory and the number of such sessions, at most once every 6 hours. The account's windows still reach the console from its other machines ([Subscription detection and assignment](#subscription-detection-and-assignment)).
- **Cost.** `cost.total_cost_usd` of each file is the status line's cost of that session. It is `cost_usd` of the Claude session's `usage.session` (see [Cost semantics](#cost-semantics)), through the `SessionCost` hook of session discovery.

A change in the selected session cost, its availability, or its source counts as a usage change even when tokens and context stay unchanged. Cost-only corrections obey the existing 60-second usage reporting gap; a final correction when the generation ends bypasses that gap. An unchanged cost and source do not cause repeated reports.

The step that writes the file goes into the owner's status line script, which owns that file; CodeATC does not install it. The block is copy-ready, and a test runs it against a sample of the status line's input and reads the file it writes with the reader above. `$input` is the JSON of stdin. The step starts one `jq` process, which the script's existing jq error handling already allows for, and prints nothing:

<!-- snippet:statusline-step -->
```sh
limits_dir="${ATCD_STATE_DIR:-$HOME/.local/state/atcd}/claude-limits"
if [ -d "$limits_dir" ]; then
  sid=$(printf '%s' "$input" | jq -r '.session_id // empty' 2>/dev/null)
  case "$sid" in
    '' | *[!A-Za-z0-9_-]*) ;;
    *)
      (
        umask 077
        tmp="$limits_dir/.$sid.json.tmp.$$"
        if printf '%s' "$input" | jq -c --argjson ppid "$PPID" '{
              schema: 1, source: "claude-statusline", written_at: now, ppid: $ppid, session_id: .session_id,
              cwd: (.cwd // .workspace.current_dir // null), version: (.version // null), model: (.model // null),
              rate_limits: (.rate_limits // null), cost: (.cost // null), context_window: (.context_window // null)
            }' >"$tmp" 2>/dev/null; then
          mv -f "$tmp" "$limits_dir/$sid.json"
        else
          rm -f "$tmp"
        fi
      ) >/dev/null 2>&1 || true
      ;;
  esac
fi
```

### Codex rollout readings

`atcd` reads `rate_limits` from the newest `token_count` event across the rollouts it tails. The fields are `limit_id` (`codex` seen), `plan_type`, and `primary` and `secondary`, each null or `{used_percent, window_minutes, resets_at}`, with `resets_at` in epoch seconds. `observed_at` is the event's `timestamp`. Each non-null window becomes one reading, named by `window_minutes`.

The subscription detector calls the official `account/rateLimits/read` source once a minute, even without a recent Codex session. It uses `codex app-server --listen stdio://`, the JSON-line `initialize` / `initialized` handshake, the read, and `account/read` for the account's email ([detection](#subscription-detection-and-assignment)), with a 15-second deadline. The rate-limit response supplies the account fingerprint and fresh window readings. No identity, email, response body, or provider error text is logged. The older optional proxy probe remains available when configuration sets `codex_rate_limit_probe = true` (default false; `ATCD_CODEX_RATE_LIMIT_PROBE=1`), at most once per 10 minutes, and only while the Codex daemon already runs. It supplies window readings only.

- **Response shape (verified).** `codex app-server generate-json-schema` on 0.177.3 gives `GetAccountRateLimitsResponse`: `rateLimits` holds `planType`, `primary` and `secondary`, each null or `{usedPercent, windowDurationMins, resetsAt}` with `resetsAt` in epoch seconds, and `rateLimitsByLimitId` holds the other limit buckets, which `atcd` does not read. A window with no `windowDurationMins` cannot be named and is skipped. Each other window becomes one reading, named by its duration, with the `source` `codex_token_count`, which the console accepts for every reading of the Codex family (the `provider_windows` check lists no other).
- **Legacy proxy transport (unverified).** The optional probe runs `codex app-server proxy`, which relays its standard input and output to the daemon's control socket, and writes three JSON lines: `initialize` (with `clientInfo`), `initialized`, and `account/rateLimits/read`. It reads lines until the one with the read's `id`. Whether the proxy relays JSON lines and not a framed protocol is not verified; a probe that fails is the normal outcome of a machine with no Codex daemon, is logged at debug level, and is tried again after the interval.

## Console dashboard fields

The console's usage view shows these fields.

- **Limit cards**, one per subscription and window: used percentage, time until reset, freshness, the machine and time of the reading, and `plan_type` when known.
- **Today**: tokens by type and the API-equivalent estimate, per provider, machine, and project.
- **Session table**: machine, project, provider, title, state and its age (stalled shown as defined in `session-discovery.md`), model, total tokens with types on hover, context use, API-equivalent estimate, kind, role, Beads issue, and warnings.
- **Session detail**: every reported field, earlier generations, subagent count, and the session's charts ([Console charts](#console-charts)).
- **Fleet health**: machines online, `atcd` and CLI versions with `untested_version` flags, `watch_degraded`, `telemetry_content_enabled`, `otlp_unavailable`, `env_refused`, and parse rejects in the last hour.

## Console charts

The console draws every chart itself from the stored rollups, with no external dashboard service. The charts sit on the console's own pages.

- **Library.** uPlot, vendored into `web/vendor/uplot/dist/` with its MIT license file and embedded in the `atc-tower` binary (`web.UPlot`), as xterm.js is. The UI loads nothing from a CDN. `scripts/vendor-uplot.sh` vendors release 1.6.32 and writes a `SHA256SUMS` file that a test checks. The vendored files are not in the repository yet, because the build that wrote this part had no network access; until they are, `web/usage/charts.js` draws with a small renderer of its own that takes the same aligned data (a `null` is a gap, a touch or a pointer reads the values) and switches to uPlot by itself when `/ui/vendor/uplot/uPlot.iife.min.js` exists.
- **Component.** `web/usage/` holds the usage views as a component, `LabUsage.mount(element)`, which the console's UI can mount in any page of its own, and `/usage`, a page that does nothing else. The page has no inline script or handler and is served with `script-src 'self'`. Everything the data holds goes into the page as text, never as markup.
- **Answers.** The views read these routes of the owner ([console-api.md](./console-api.md#usage)): `GET /v1/usage/overview`, `/v1/usage/series`, `/v1/usage/windows`, `/v1/usage/windows/history`, `/v1/usage/sessions`, `/v1/usage/sessions/{lane_id}`, `/v1/usage/history`, `/v1/usage/fleet`, and the ledger's `/v1/usage/tasks`, `/v1/usage/wakes` and `/v1/usage/points` ([Spend per task](#spend-per-task)).
- **Data.** Charts read `usage_minute` for ranges up to 30 days, at 1-minute, 5-minute, or hourly steps that the console aggregates in SQL, and display-day sums of UTC slots beyond that, with separately labeled legacy history. Subscription window charts read `provider_windows`, and state timelines read `session.state_changed` events.
- **Scope.** Every chart that groups usage also filters by one session, project, machine, or provider. The machine and project pages show their [stats panels](#stats-panels) instead of the Usage overview, and link to the Usage page with their filter set.
- **Gaps.** A minute with no row is a gap, not zero. A dropped-rollup marker and an unreachable machine draw as a break in the line.
- **Estimates.** Every cost axis, legend, and tooltip says "API-equivalent (estimate)".
- **Providers.** A chart grouped by provider draws Claude Code in `--claude` and Codex in `--codex`, the brand colours of [console-api.md](./console-api.md#web-ui), and its other series in the chart palette. The limit cards and the tables name a provider with its label (`.prov`).
- **Phones.** Charts use the full width, one column, with touch tooltips.

Panels by page:

| Page | Panels |
|---|---|
| Usage overview | Tokens by provider over time; tokens by machine; tokens by project (top 10); API-equivalent estimate by provider, titled as an estimate; sessions by state; current windows per subscription, with their pace marks while a budget guard is on |
| Sessions | Lanes with project, machine, provider, model, tokens, estimate, and first and last activity; one lane's tokens by type over time; one lane's state timeline; one lane's events from the `events` table, without content |
| Subscription windows | Used percentage per subscription and window over time, with reset markers; reading age; projected time to 100% at the trailing one-hour rate; the pace mark on each card while a budget guard is on |
| Claude Code | Estimate by model; active time; lines of code added and removed; commits and pull requests; edit decisions by result; API errors per minute by status; average request duration |
| Codex | Turn token usage by model; average turn duration and time to first token; tool calls by tool and result; API request errors per minute |
| History | From `usage_daily`: daily tokens and estimate by provider, model, and machine since the earliest backfilled day; the daily gap between rollup rows and ccusage rows |
| Fleet | Machine reachability over time, from `machine.reachable` and `machine.unreachable` events; CLI versions per machine; parse rejects; sessions with warnings |
| Per task | The ledger of [Spend per task](#spend-per-task): per project, tasks, delivered, spend per task delivered and the coordinator's share, wakes per task delivered, review rounds and same-tier retries; the items with their attempts, reviews, outcome, estimate and window points; each coordinator's wakes by class and sender; and each subscription window's points per dollar. Ranges of 1 hour to 30 days; the 90-day choice reads 30. The ledger reads every provider and machine, so this tab shows only the Range and Project filters |

The detail columns hold sums and counts, so the Claude Code and Codex pages show averages, not percentiles.

## Stats panels

**Release A4** ([proposal 0005](../proposals/0005-stats.md)). Each machine page and each project page has a **Stats** panel: what ran there, what it used and how it went, over a range. The panels only read: U2 sums the retained UTC slots and separately labeled legacy days ([data-model.md](./data-model.md#usage-snapshots)). The routes and their answers are in [console-api.md](./console-api.md#stats), and the layout in its [Web UI](./console-api.md#web-ui) section. The routes belong to the usage module (`internal/console/metrics`) and the queries to `internal/store` (`stats.go`).

### Ranges

| Range | `from` | Chart step | Usage read from |
|---|---|---|---|
| `24h` | The start of the current UTC hour, minus 23 hours | 1 hour, on UTC hours | UTC usage slots |
| `7d` (the default) | Midnight in the console's time zone, 6 days before today | 1 day of the time zone | UTC slots grouped into display days, plus separately labeled legacy history ([Daily and minute parts](#daily-and-minute-parts)) |
| `30d` | Midnight in the console's time zone, 29 days before today | 1 day of the time zone | The same |

`to` is the console's clock when the answer is computed. Every number of an answer (tiles, tables and charts) counts the same `[from, to)`, so a tile and its chart agree. A day's midnight is `store.DayStart` of a date that Go moves by days (`time.Date` with the day changed, never 24 hours added), so a day of a daylight-saving change has 23 or 25 hours, and a daily point's time is its day's midnight. A machine's range starts no earlier than its `created_at`, and a revoked machine's ends at its `revoked_at`.

### Daily and minute parts

All numeric usage in the stats panels comes from retained UTC 15-minute slots. A 24-hour chart sums slots into hours; a 7-day or 30-day chart groups covered slots by the current display zone's calendar days. No read splits usage between a daily table and raw minutes. The compatibility field `rolled_through` is the current-zone midnight of the newest slot write (zero without slots), and is not a data-source boundary. Changing the zone also changes the stats cache key, so an answer in the prior zone is never reused.

Before migration 0043's fixed cutover, the panels include immutable legacy days from the daily tables. Each carries its original zone and exact epoch coverage, contributes once to totals, and appears in a separate Legacy days table. Legacy days are not merged with slot-derived chart points, including when both have the same date in the new display zone. See [UTC usage slots](./data-model.md#utc-usage-slots) for the cutover and partial-coverage rule.

Tokens count input, output, cache read, and cache creation. Reasoning remains part of output and is not counted twice. Unknown costs remain null. Raw minute detail charts continue using the minute table for their retained 30 days; numeric daily histories use slots indefinitely.

### Machine panel

| Number | Source | Filter |
|---|---|---|
| Live sessions, by state | The machine page's own read of `GET /v1/sessions?machine=<id>&live=1`. No query of its own | Not ended |
| Workers of the cap | The same list, against `effective_worker_cap` of the machine view, with "takes no workers" when `allow_workers` is false | `kind` `managed`, `role` `worker`, not ended (pending launches count): the count the limits apply ([coordinators.md](./coordinators.md#how-the-console-applies-this), step 2) |
| Tokens and the estimate, by provider over time; totals | UTC slots and separately labeled legacy history, as above | `machine_id` |
| Sessions ended in the range, by end reason; the latest 20 | `sessions` | `state` `ended`, `ended_at` in the range, `machine_id` |
| Launches, by role and start reason; failed launches | `session_generations` joined to `sessions` by key | A generation that a launch or relaunch started (`start_reason` `initial`, `resume` or `relaunch`) in the range, of a `managed` session of the machine. Failed: the generation ended `launch_failed` or `launch_expired` (ending a lane gives its generation the lane's `end_reason`) |
| Launch failures by code | `session.launch_failed` events joined to `sessions` by key | `recorded_at` in the range, the session's `machine_id` |
| Reachable share and unreachable spans | `machine.unreachable` and `machine.reachable` events (`store.MachineBreaks`, as the Fleet panel) | The machine |
| Connected since | The newest `machine.session_opened` event: when `atcd` opened its current epoch | The machine |

The reachable share is `1 - unreachable / span`, where `span` is the range (as clipped above) and `unreachable` the time of the unreachable spans inside it. It is the console's view: time the heartbeat was missing, whether the machine was off, asleep, or off the network. The host's uptime, which `atcd` reports, does not enter it.

The machine's load, memory and the rest of its heartbeat readings, now and over the last 24 hours, are the [Health panel](#machine-health)'s, at the top of the same page; the Stats panel does not repeat them.

### Project panel

| Number | Source | Filter |
|---|---|---|
| Live sessions, by state and role | The project page's own read of `GET /v1/sessions?project=<id>&live=1`. No query of its own | Not ended |
| Workers of `max_workers`, and per machine | The same list | `kind` `managed`, `role` `worker`, not ended: the limit's count (step 3) |
| Worker launches in the last hour, of `launches_per_hour` | The launches query below, in a column of its own | The limit's count (step 4): worker generations started by a launch or relaunch since an hour ago |
| Tokens by machine over time; the estimate by provider over time; usage by machine and provider | UTC slots and separately labeled original-zone legacy project days, as above | `project_id` in slots, or `project` in legacy project days, equal to the project's slug |
| Sessions ended in the range, by end reason; the latest 20 | `sessions` | `state` `ended`, `ended_at` in the range, `project_id` |
| Launches, by role and start reason; failed launches; failures by code | As the machine's | The session's `project_id` |
| Approvals, by kind and state; the median time to a decision | `approvals` | `project_id`, `created_at` in the range; the median over `approved` and `denied`, `decided_at - created_at` |
| Approvals pending now | The project page's own read of the pending approvals | — |
| Owner requests, by kind and state; escalated; answered by the owner or by a coordinator; the median time to an answer | `owner_requests` | `project_id`, `created_at` in the range; escalated: `escalated_at` set; answered by the owner: `answered_by` `owner`, by a coordinator: any other `answered_by`; the median over `answered`, `closed_at - created_at` |
| Schedules, each with its runs by outcome and its skips by reason | `schedules` whose action names the project, then their `schedule_runs` | The schedules the archive of the project would pause ([data-model.md](./data-model.md#schedules)): `action->>'project'` is the project's ID, or a `resume` whose lane is the project's. A `send` to a lane names no project and is not counted. Runs: `fired_at` in the range |

### Queries

`$1` is the machine's ID, or the project's ID (the slug for usage), `$2` and `$3` are `from` and `to`. Each query is a constant string of `internal/store/stats.go`; nothing a request sends reaches the SQL text. "Rows read" assumes the [open question](#open-questions)'s 50,000 `usage_minute` rows a day for the whole fleet.

| # | Query | Index | Rows read |
|---|---|---|---|
| U1 | Sum retained UTC slot counters in the requested machine or project range into hourly buckets | `usage_slot_machine` or `usage_slot_project` | The requested slots |
| U2 | Read original-zone legacy machine days, attach immutable coverage, and sum current UTC slots into display days | `usage_daily` primary key, `usage_legacy_day` primary key, `usage_slot_machine` | Legacy days plus the requested slot range |
| U3 | Read original-zone legacy project days, attach immutable coverage, and sum current UTC slots into display days | `usage_daily_project` primary key, `usage_legacy_day` primary key, `usage_slot_project` | Legacy days plus the requested slot range |
| S1 | `SELECT end_reason, count(*) FROM sessions WHERE state = 'ended' AND ended_at >= $2 AND ended_at < $3 AND machine_id = $1 GROUP BY 1` (or `project_id = $1`) | `sessions_ended` (`ended_at`, where `state = 'ended'`) | The fleet's sessions ended in the range: hundreds to a few thousand in 30 days |
| S2 | `SELECT lane_id, handle, project_id, machine_id, provider, kind, role, title, started_at, created_at, ended_at, end_reason FROM sessions WHERE state = 'ended' AND ended_at >= $2 AND ended_at < $3 AND machine_id = $1 ORDER BY ended_at DESC LIMIT 20` (or `project_id = $1`) | `sessions_ended`, read backward | Until 20 match |
| L1 | `SELECT s.role, g.start_reason, count(*), count(*) FILTER (WHERE g.end_reason IN ('launch_failed', 'launch_expired')), count(*) FILTER (WHERE s.role = 'worker' AND g.started_at >= $4) FROM session_generations g JOIN sessions s ON s.lane_id = g.lane_id WHERE g.start_reason IN ('initial', 'resume', 'relaunch') AND g.started_at >= $2 AND g.started_at < $3 AND s.kind = 'managed' AND s.machine_id = $1 GROUP BY 1, 2` (or `s.project_id = $1`), `$4` an hour before `to` | `session_generations_started` (`started_at`, where the start reason is one of the three), then `sessions` by its primary key or by `sessions_machine_state` or `sessions_project_state` in a hash join, as the planner prefers; never a scan of `sessions` | The fleet's launches in the range: hundreds to a few thousand |
| L2 | `SELECT e.data->>'code', count(*) FROM events e JOIN sessions s ON s.lane_id = e.subject_id WHERE e.type = 'session.launch_failed' AND e.subject_kind = 'session' AND e.recorded_at >= $2 AND e.recorded_at < $3 AND s.machine_id = $1 GROUP BY 1` (or `s.project_id = $1`) | `events_type` (`type, rev`), then the primary key of `sessions` | Every stored `session.launch_failed` (180 days of them): failures are rare, tens to hundreds |
| R1 | `store.MachineBreaks($2, $3, $1)` as it stands | `events_type` | The machine's reachability events: a few a day, 180 days |
| R2 | `SELECT coalesce(occurred_at, recorded_at) FROM events WHERE subject_kind = 'machine' AND subject_id = $1 AND type = 'machine.session_opened' ORDER BY rev DESC LIMIT 1` | `events_subject` (`subject_kind, subject_id, rev`), read backward | The machine's newest events until one matches: few, since a machine is the subject of few events |
| A1 | `SELECT kind, state, created_at, decided_at FROM approvals WHERE project_id = $1 AND created_at >= $2 AND created_at < $3 LIMIT 10000`; Go counts and takes the median | None: a sequential scan | The whole table: 180 days of approvals, a few thousand rows at most |
| Q1 | `SELECT kind, state, answered_by, escalated_at IS NOT NULL, created_at, closed_at FROM owner_requests WHERE project_id = $1 AND created_at >= $2 AND created_at < $3 LIMIT 10000`; Go counts and takes the median | None: a sequential scan | The whole table: 180 days of requests, a few thousand rows at most |
| H1 | `SELECT s.id, s.name, s.action->>'kind', s.paused, s.next_run_at, s.last_run_at, s.last_outcome FROM schedules s WHERE <the archive's predicate> ORDER BY s.name`, the predicate shared with `pauseSchedulesOfProject` as one constant | None: a sequential scan, and the primary key of `sessions` for a `resume` | Every schedule: tens |
| H2 | `SELECT schedule_id, outcome, coalesce(reason, ''), count(*) FROM schedule_runs WHERE schedule_id = ANY($1) AND fired_at >= $2 AND fired_at < $3 GROUP BY 1, 2, 3`, only when H1 found a schedule | `schedule_runs_fired` or `schedule_runs_schedule`, as the planner picks | At most 1,000 runs per schedule, the retention's cap |

A cold machine answer runs up to 11 queries including its lookup; a project answer up to 14 including its lookups and schedule runs. Daily ranges read legacy rows, their coverage, and UTC slots; 24-hour ranges sum slots directly. Both read the compatibility slot-write marker. A query-counting test enforces these budgets. Answers are cached for 60 seconds per scope, range, and display zone; a cache hit reads no database row. A median over no row is `null`.

**No new index.** The scans of `approvals`, `owner_requests` and `schedules` read tables that retention keeps small, in well under a millisecond; an index on `project_id` would cost a write on every insert of the hottest of them for no measurable gain. U2 adds slot indexes on UTC time, machine/time, and project/time; legacy project days keep their existing primary key ([data-model.md](./data-model.md#database-cost-of-the-stats-panels)).

### When the panels read

- **Live numbers** (sessions and workers) come from what the page reads already, on the page's own refresh: the machine page on a `machine.`, `session.` or `terminal.` event and every 30 seconds; the project page on a `project.`, `approval.` or `session.` event and every 30 seconds ([console-api.md](./console-api.md#web-ui)). The panel is built once and updated in place, so a refresh of the page neither redraws its charts nor reads the range again.
- **Range numbers** are one request, `GET /v1/stats/machines/{id}` or `GET /v1/stats/projects/{project}`. The panel sends it when it first comes into view (an `IntersectionObserver`; at once in a browser without one), when the owner picks another range, on a trigger event, and every 5 minutes. A trigger on the machine page is `session.launch_requested`, `session.launch_started`, `session.launch_failed`, `session.ended`, `machine.reachable`, `machine.unreachable` or `machine.session_opened`; on the project page `session.launch_requested`, `session.launch_started`, `session.launch_failed`, `session.ended`, `approval.`, `request.` or `schedule.fired`. A trigger within 60 seconds of the last request waits for the 60 seconds to pass, and several triggers then make one request. While the document is hidden the panel sends nothing; when it shows again it sends one request if a trigger or the 5 minutes fell due meanwhile. `usage.minute` rollups are not events of the live feed, so tokens move only with the 5-minute refresh or a trigger.
- **The resource ring** is the Health panel's to read ([When the Health panel reads](#when-the-health-panel-reads)); the Stats panel does not request it.
- **The console's cache.** The module keeps each answer of a stats route for 60 seconds, keyed by the route, its scope as the request names it and its range (and the ring's step), at most 64 answers, dropping the oldest. A request for an answer being computed waits for that computation, and a refusal (`400`, `404`, an error) is not kept. Any number of tabs and devices therefore costs at most one run of the queries per scope and range a minute. An answer carries `computed_at`, which the panel shows as "as of 14:05".

The project page's header reads `GET /v1/stats/projects/{id}?range=7d` when it opens and at most every 5 minutes for the week's estimate on its state line ([console-api.md, "The project page"](./console-api.md#web-ui)); the console's cache answers it and the panel's 7-day read from one run of the queries.

At most, an open machine page costs one run of the machine queries when it scrolls into view and one every 5 minutes, and none while hidden; the faster of the two existing fallbacks (20 to 60 seconds) stays the page's own, which reads nothing new.

### Resource ring

The heartbeat report's `machine` section ([worker-protocol.md](./worker-protocol.md#heartbeat)) is the only source of load, CPU, memory, swap and pressure. Since v0.2.26 the console keeps the newest report per machine in memory and checkpoints it into `machines.last_report` at most every 5 minutes ([data-model.md](./data-model.md#machines-and-credentials)), so the database holds one report per machine and no history; release A4 stores none either.

The console keeps a ring in memory instead: one sample per minute per machine, for the last 24 hours (1,440 samples), in `internal/store` beside the heartbeat memory (`Queries.beats`), as `store.ResourceRing`.

- **Fed by** every report the heartbeat accepts that has a `machine` section, at the report's time (the console's clock minus `age_ms`), in the sample of that UTC minute. A report dated before the newest sample's minute changes nothing.
- **A sample** holds the minute's last `load_1`, `load_5`, `load_15`, `cores`, `memory_total_bytes` and `memory_available_bytes`; `load_1_max` (the largest `load_1`); `memory_available_min_bytes` (the smallest); `memory_pressure` (the worst: `normal`, then `warn`, then `critical`); `memory_pressure_some_avg10_max` (the largest); `sessions_running_max` (the largest `sessions_running`); the last `cpu_used_pct` and `cpu_used_pct_max` (the largest); the last `swap_total_bytes` and `swap_used_bytes`; and `cpu_pressure_some_avg60_max`, `memory_pressure_some_avg60_max` and `io_pressure_some_avg60_max` (the largest of each). A reading that no report of the minute had is absent from the sample, and "the last" is the last report that had it. About 200 bytes, so about 300 KB per machine.
- **Gaps.** A minute in which the machine sent no report has no sample, and its charts draw a gap.
- **Lifetime.** The ring starts empty when the console starts and is not seeded from the checkpoint. Only the demo puts samples into it otherwise, a day of its invented machines' measures (`store.SeedResourceSample`, [demo.md](./demo.md#history)). Revoking a machine drops its ring. Nothing reads or writes the database for it.
- **Reading.** `ResourceSamples(machineID, stepMs)` answers the samples, oldest first, at a step of 1 minute or 5 minutes; a 5-minute sample takes the last of the lasts, the largest of the largests, the smallest of the smallests and the worst pressure of its minutes. `LatestResourceSamples(machineID, minutes)` answers the one-minute samples of the newest `minutes` minutes up to the console's clock, oldest first, for [machine health](#machine-health).

Why a ring and not more: 24 hours answer what a machine was doing when a worker stalled or a launch failed, which the panel exists for; anything longer needs a write per machine on the heartbeat path, which v0.2.26 removed on purpose. Why a minute and not each 10-second beat: six times the memory for detail a phone's chart cannot draw.

### Empty states

| Part | Shows |
|---|---|
| Tokens, with no usage in the range | "No usage on <machine> in this range." On a machine with the warning `otlp_unavailable` or `telemetry_content_enabled`, also "Telemetry does not reach atcd on this machine (<warning>)." On a project: "No usage labelled <slug> in this range. Sessions count when their directory resolves to this project." |
| Estimate `null` | "n/a", with the title "No model of these rows has a price." |
| Launches | "No launch on this machine in this range." (or "in this project") |
| Ended sessions | "No session ended in this range." |
| Reachability, never unreachable in the range | "Reachable the whole range." A machine that never sent a heartbeat: "No heartbeat yet." |
| Resource ring, empty | "No report since the console started at <time>." A revoked machine shows no resource charts |
| Approvals | "No approval in this range.", and under it, when the project is not `supervised`, "Coordinators ask for approval only at supervised autonomy." |
| Owner requests | "No owner request in this range." |
| Schedules | "No schedule acts on this project." when H1 finds none, else each schedule with "No run in this range." |
| The range request fails | The answer's message in an error box with "Try again"; the live tiles stay |

### Tests of the stats panels

- **Store, on both backends:** exact slot backfill and migration reruns; rollback and retry of schema plus data; preserved original-zone legacy coverage; scope filters; spring/fall DST in America/New_York and Europe/Berlin; fractional-hour offsets; zone roundtrips; subscription attribution and merges; atomic slot rebuilds; whole-UTC-day minute retention and indefinite slots; backend cost precision and null costs. Query-plan checks on Postgres verify slot indexes. Launch, schedule, and historical-migration checks remain part of the store suite.
- **Resource ring:** with a fake clock, six reports in a minute make one sample with the last values, the largest load, the smallest memory, the worst pressure, the largest CPU use and pressures, and the last swap; a reading no report of the minute had stays absent, and one that only the earlier reports had is their last; a minute with no report is absent; a sample older than 24 hours is gone; an old report sent again changes nothing; revoking drops the ring; the 5-minute steps; and a counting store sees no query.
- **Console:** each route's answer shape, `400 invalid` for another range or step, `404` for an unknown machine or project, a machine by name and a project by slug; the 60-second cache (a second request within a minute runs no query, with a counting store; another range runs its own; the 65th answer drops the oldest).
- **UI,** with `node --test web/app`: the throttle (a trigger within 60 seconds waits, several make one request, none while hidden and one when shown), the tiles' texts, the constant series, the `bytes` unit, the empty states, and that a page refresh calls `update` without a request.

## Machine health

Each machine's page and the Machines list show how the machine is doing: a state, the reasons for it, and the readings behind them. `atcd` measures the readings and sends them in the heartbeat report's `machine` section ([worker-protocol.md](./worker-protocol.md#heartbeat)). The console evaluates them when it builds a machine view, in memory: health stores nothing, writes no event and sends no notification. Health is for the owner to read and changes nothing else: capacity, the launch limits and the safeties keep their own rules ([coordinators.md](./coordinators.md#how-the-console-applies-this), [terminal.md](./terminal.md#owner-override)).

### Readings

| Reading | Report fields | Linux | macOS |
|---|---|---|---|
| CPU use | `cpu_used_pct`, the share of time the cores were busy since the previous measurement, 0 to 100, for all cores together | `/proc/stat`, its `cpu` line: busy is `user + nice + system + irq + softirq + steal`, the total adds `idle + iowait`, and the share is the busy difference over the total difference between this measurement and the previous one | Mach's `host_statistics` with `HOST_CPU_LOAD_INFO`, its `cpu_ticks`: busy is `user + system + nice`, the total adds `idle`, and the share is the busy difference over the total difference between this measurement and the previous one. The counters are 32 bits and wrap, so each difference is taken modulo 2^32. `atcd` calls it through libSystem without cgo and starts no process |
| Load | `load_1`, `load_5`, `load_15`, `cores` | `/proc/loadavg` | `sysctl vm.loadavg` |
| Memory | `memory_total_bytes`, `memory_available_bytes`, `memory_pressure` | `MemTotal` and `MemAvailable` of `/proc/meminfo`; the level from `/proc/pressure/memory` | `hw.memsize`; the free, inactive and speculative pages of `vm_stat`; `kern.memorystatus_vm_pressure_level` |
| Swap | `swap_total_bytes`, `swap_used_bytes` | `SwapTotal`, and `SwapTotal - SwapFree`, of `/proc/meminfo` | `sysctl vm.swapusage`: `xsu_total` and `xsu_used` |
| Pressure | `cpu_pressure_some_avg10`, `cpu_pressure_some_avg60`, `memory_pressure_some_avg10`, `memory_pressure_some_avg60`, `io_pressure_some_avg10`, `io_pressure_some_avg60`: the share of time at least one task stalled on the resource, 0 to 100, over 10 and 60 seconds | The `some` line of `/proc/pressure/cpu`, `/proc/pressure/memory` and `/proc/pressure/io` | Absent: macOS has only the memory level |
| Disks | `volumes`: path, roles, `free_bytes`, `total_bytes` | `statfs`; volume deduplication uses the native unsigned `stat` device ID | `statfs`; volume deduplication converts the signed `stat` device ID to `uint64` in the platform-specific sampler |
| Uptime | `uptime_ms` | The first number of `/proc/uptime` | The time since `sysctl kern.boottime` |
| Agent sessions | `sessions_running` | The live rows of session discovery's snapshot | The same |

Which directories the disks are, and the rules of each field, are in [worker-protocol.md](./worker-protocol.md#heartbeat). The report keeps no per-core CPU, and of processes only the short names of the three busiest on Linux with their CPU, never an argument (`top_processes`). The console derives the rest: memory used (`memory_total_bytes - memory_available_bytes`), load per core (`load_5 / cores`), the share of swap used, and each disk's share free (`free_bytes / total_bytes`). A reading the report lacks (an older `atcd`, macOS, a kernel without pressure files) is unknown: it is never read as zero, and the rule that needs it is not evaluated.

### States

A machine's health is one of four states:

- **`unknown`** when the console cannot tell: the machine is revoked; it is `unreachable` (no heartbeat for 30 seconds, `protocol.MachineStaleAfter`, the rule of [worker-protocol.md](./worker-protocol.md#heartbeat)); it has no report at all (a report that lacks some readings is a report: each rule that needs an absent reading is left out); or its report is older than those 30 seconds by the console's clock (`reported_at`). The state then has one reason, which says which, and no rule is evaluated.
- **`critical`** when at least one reason is critical.
- **`warning`** when at least one reason is a warning and none is critical.
- **`ok`** when no rule finds a reason.

### Thresholds

The thresholds are constants of `internal/health`, the same for every machine; they are not settings. "Below" and "above" are strict.

| Code | Metric | Measure | Warning | Critical | Evaluated when |
|---|---|---|---|---|---|
| `cpu_busy` | `cpu` | `cpu_used_pct` of the ring's one-minute samples | 90 or more in each of the 10 minutes that end with the newest sample's minute | Never: a busy CPU alone is a warning | The [resource ring](#resource-ring) holds a sample with `cpu_used_pct` for each of those 10 minutes |
| `load_high` | `load` | `load_5 / cores` | Above 1.5 | Above 3 | `cores` is above 0 |
| `memory_available_low` | `memory` | `memory_available_bytes / memory_total_bytes` | Below 10% | Below 5% | `memory_total_bytes` is above 0 |
| `memory_pressure_high` | `pressure` | `memory_pressure_some_avg60` | Above 10 | Above 25 | The report has it (Linux with pressure files) |
| `memory_pressure_high` | `pressure` | `memory_pressure` | `warn` | `critical` | The report has no `memory_pressure_some_avg60` (macOS, an older `atcd`) |
| `swap_used_high` | `swap` | `swap_used_bytes / swap_total_bytes` | Above 50% while memory available is below 20% | Above 80% while memory available is below 10% | `swap_total_bytes` is above 0 and the machine's `os` is not `darwin` |
| `disk_free_low` | `disk` | `free_bytes / total_bytes`, of each volume | Below 15% | Below 5% | The volume's `total_bytes` is above 0 |

The CPU, load and pressure rules read smoothed measures (10 minutes of samples, the 5-minute load, the 60-second pressure), so a short burst changes no state; no rule has hysteresis besides. Swap on macOS grows in files as it is needed, so its share used says little and only shows; swap on Linux counts only while memory is short, because a machine that pushed idle pages out long ago and has memory to spare is healthy. The CPU and IO pressures show and are not evaluated.

### Reasons

A reason is `{"code", "state", "metric", "text"}`, and a `disk_free_low` reason also has `path`, the volume's. `state` is `warning` or `critical` (`unknown` for the reasons of an unknown state), `metric` names the tile it marks (`cpu`, `load`, `memory`, `pressure`, `swap`, `disk`, or `heartbeat` for an unknown state's), and `text` is one English sentence for the owner, with the measure, what it is out of, and the threshold it crossed. A rule gives at most one reason, the more severe one, except `disk_free_low`, which gives one per volume. Critical reasons come first, then warnings; within a state, by the metric's order above, and disks in the order of `volumes`.

| Code | State | Text |
|---|---|---|
| `cpu_busy` | warning | `CPU at 90% or more for the last 10 minutes (now 96.0%).` |
| `load_high` | warning, critical | `Load 1.82 per core over 5 minutes (21.8 on 12 cores), above 1.5.` |
| `memory_available_low` | warning, critical | `Memory available 7.9% (2.8 GiB of 36.0 GiB), below 10%.` |
| `memory_pressure_high` | warning, critical | `Memory pressure 14.2% over the last minute, above 10%.`, or from the level, `The system reports memory pressure warn.` |
| `swap_used_high` | warning, critical | `Swap 62.0% used (5.0 GiB of 8.0 GiB) while memory available is 15.1%, above 50%.` |
| `disk_free_low` | warning, critical | `Disk 4.0% free at /home/user (18.6 GiB of 465.0 GiB), below 5%.` |
| `unreachable` | unknown | `No heartbeat for 30 seconds.` |
| `revoked` | unknown | `The machine is revoked.` |
| `no_report` | unknown | `No report from atcd yet.` |
| `report_stale` | unknown | `The newest report is more than 30 seconds old.` |

Shares have one decimal, load per core two and the load one, and sizes are GiB with one decimal (MiB below 1 GiB), as the UI's `bytes` unit writes them.

### Where health is computed

`health.Evaluate` (package `internal/health`, which imports `internal/protocol` only) takes the machine's status, its `os`, its newest report and that report's time, the console's clock, and the ring's one-minute samples of the last 10 minutes (`store.LatestResourceSamples`), and answers the state, the reasons and a few derived readings. The console core calls it each time it builds a machine view, so `GET /v1/machines` and `GET /v1/machines/{id}` carry `health` ([console-api.md](./console-api.md#machines)), and the Machines list needs no request per machine. It reads the heartbeat memory and the ring, which the view reads already or which live in memory beside it, and runs no query. Worktree-root validation loads checkout and folder paths once per machine list, independently of reports and health samples; it adds no query per machine.

### When the Health panel reads

- **The state, the reasons and the tiles** come from the machine view that the machine page reads already, on its own refresh: on a `machine.`, `session.`, `terminal.` or `launch.` event and every 30 seconds ([console-api.md](./console-api.md#web-ui)). A heartbeat writes no event, so the readings move with the 30-second refresh.
- **The charts** are the resource ring, `GET /v1/stats/machines/{id}/resources`, read from memory. The panel sends it when it first comes into view (an `IntersectionObserver`; at once without one) and every 5 minutes, never while the document is hidden, and once when it shows again if the 5 minutes fell due meanwhile: the scheduler of the stats panels with no trigger event. The console keeps the answer 60 seconds ([When the panels read](#when-the-panels-read)). A revoked machine's panel sends nothing.
- **The Machines list** reads `GET /v1/machines` as it does already, with the weekly windows of `GET /v1/usage/windows` for its provider chips: on a `machine.` or `join_grant.` event and every 20 seconds.

### Tests of machine health

- **`atcd`, parsing,** against fixtures in `internal/daemon/testdata/resources/`: `/proc/stat` twice (the CPU share between them, none from the first alone, none when the total did not move), `/proc/meminfo` with and without swap, each `/proc/pressure` file (the `some` line's `avg10` and `avg60`, never the `full` line), `/proc/uptime`, and `vm.loadavg` and `vm.swapusage` as the bytes `sysctl` gives. `kern.boottime` is read as a `timeval` by the system call and has no parser of its own, so it has no fixture. Mach's CPU ticks come as numbers from the call, so they have no fixture either: a table test takes the share between two readings, none from the first alone, none when the total did not move, and the right share when a counter or a sum wrapped at 2^32 between them; on macOS, tests read the machine's own ticks twice and get a share from 0 to 100, and ten reads take less than 2 seconds. A missing pressure file leaves that resource's pressures absent and the others present.
- **`atcd`, disks,** against real directories in the test's temporary directory and a fake filesystem probe: a home that holds the worktree root and every checkout is one volume with three roles; a probe that gives another device makes another volume, in order; a missing path is skipped; the ninth device is left out; a probe that blocks makes the report carry the last finished volumes, and no second disk part starts while it blocks.
- **Protocol:** the heartbeat example of worker-protocol.md, with every reading, round-trips; a report without them validates and decodes with each one absent; a `cpu_used_pct` of 100.1 or a pressure of -1 does not validate.
- **Ring:** as [Tests of the stats panels](#tests-of-the-stats-panels) says; `LatestResourceSamples` answers only the minutes asked for.
- **Health,** a table test of `health.Evaluate`: each rule just inside and just outside each threshold; each unknown reason; a reading that is absent leaves its rule out and does not make the state unknown; swap ignored on `darwin` and counted on `linux` only while memory is short; the memory level used only without `memory_pressure_some_avg60`; `cpu_busy` with 10 full minutes at 90 or more, and not with 9 or with a gap; one reason per volume; the order of the reasons; the texts of the table above.
- **Console:** `GET /v1/machines` and `GET /v1/machines/{id}` carry `health` for each machine, `unknown` with `unreachable` once the heartbeat is 30 seconds old and with `report_stale` for an old report; a counting store sees no more queries than without health; the resources route answers the new columns, with `null` where a sample lacks a reading.
- **UI,** with `node --test web/app`: the badge of each state, the tiles' texts and marks from the reasons (a disk tile by its path), "—" for a reading that is absent, which charts draw (no CPU or pressure chart while the ring holds none of them), and that an update reads nothing. The Machines list's meters and statuses are `fleet.js`'s and its tests' ([console-api.md](./console-api.md#web-ui)). A browser test (`TestTheMachineHealthInABrowser`) shows the panel and the list in both themes at a desk's and a phone's size ([console-api.md](./console-api.md#tests-of-the-ui)).
- **Demo:** the running demo's machines have the states [demo.md](./demo.md#machines) gives them.

## Spend per task

**Slice E0** of [proposal 0011](../proposals/0011-economy.md). Economy mode prices the task, not the launch: what a work item cost in every attempt, review and coordinator turn it took. This section is the measurement that the proposal's later slices compare against. It only reads rows the console already keeps, stores nothing new but `sessions.tier`, and changes no behaviour. The routes are in [console-api.md](./console-api.md#usage) and the queries in `internal/store/ledger.go`; the usage module (`internal/console/metrics/ledger.go`) builds the answers.

### Range

A ledger read takes `range` or `from` and `to` as the other usage routes do, 7 days by default and at most 30: the counters come from `session_usage`, which keeps 30 days ([Retention](#retention)). `project` (a slug) narrows it to one project. A session belongs to the range when it started before its end and did not end before its start, and it counts whole: a work item that began before the range shows all its sessions.

### Items and their sessions

A **work item** is a project's `issue_ref`. Its sessions, from `sessions`:

- **Attempts:** each session of the project with that `issue_ref` that is not a coordinator and is not a review (below). A relaunch is a new generation of the same lane, so an attempt is a lane, and a crash relaunched is not a second attempt. A session that moves to another item with `atc progress --item` carries its whole cost to the new item, since `issue_ref` is one per session.
- **Reviews:** a session is a review when, in this order:
  1. its launch names `for_lane` ([roles.md](./roles.md#atc_launch-role)): it reviews the item of that lane, whatever its own `issue_ref`. A review of a lane that is on no item of the range counts nowhere;
  2. its role is the project's role marked `reviews` ([roles.md](./roles.md#data)), on the project's roles as they are now: it reviews its own `issue_ref`;
  3. as a fallback for a reviewer launched as a plain `worker`, its launch's worktree branch starts with `review/` or its handle ends in `-review` (`example-bd-1-review`): it reviews its own `issue_ref`. These are names the coordinator chose at launch, not text of the brief.

  A review by `issue_ref` of an item with no attempt in the range counts nowhere, as a stray `for_lane` does. **For a review to count, a coordinator launches it with `for_lane`, or with the role marked `reviews`, and names the item with `--issue`;** a reviewer launched as a plain worker counts only through the fallback's names, and otherwise counts as an attempt. `review_rounds` counts review sessions: a fix round that the same reviewer reviews again by message is not a second round, since no stored row tells one. So `review_rounds` of 0 means no session was classed a review, not that the item was never reviewed.
- **Counters** of each session are the newest `session_usage` row of each generation, summed (as `GET /v1/usage/sessions` sums them), with the tokens (input, output, cache read, cache creation), the API-equivalent estimate, and the estimate per subscription.

For each item the ledger gives:

| Field | Rule |
|---|---|
| `attempts`, `review_rounds` | The counts above |
| `tiers` | The tiers of its attempts, in launch order, each once. `sessions.tier` is the tier a launch resolved ([coordinators.md](./coordinators.md#tiers)), empty for launches from before slice E1 |
| `same_tier_retries` | Attempts without `escalates` at a tier an earlier attempt of the item already ran at ([coordinators.md](./coordinators.md#escalation)): the console cannot tell a failure from a task split in two, so it allows them and counts them here. With every tier empty, as before slice E1, it is the attempts without `escalates` less one |
| `escalations` | Attempts launched with `escalates` (`sessions.escalated_from_lane_id`), which the console accepted only at a tier above the failed lane's; an escalation is never a same-tier retry. Each session of the item carries `escalated_from_lane_id` when it has one |
| `report` | The newest `work_state` an attempt reported with `atc_progress` (by `work_at`), or `null`. A review's report never counts, so a reviewer's later `in_progress` or `blocked` does not take a delivered item back to open or abandoned |
| `live` | Some session of the item has not ended |
| `outcome` | `delivered` when `report` is `done` or `in_review`: finished from the worker's side, whether the pull request merged or not, which is the tracker's and not stored. Otherwise `open` while `live`, and `abandoned` when every session ended without such a report |
| `total_tokens`, `cost_usd` | The sums over its attempts and reviews; `cost_usd` is `null` when no session has an estimate |
| `window_points` | For each subscription window with a [rate](#window-points-per-dollar), the item's estimate on that subscription times the rate |

### The coordinator's spend

The coordinator's turns are spent for every item at once, so the ledger does not split them among items by guesswork. Per project, it reports the spend of each coordinator lane inside the range: for each generation, its newest counters before the range's end less its newest counters before the range's start (counters are cumulative, and a coordinator runs for days). A generation with no counters before the range counts from zero when it started inside the range. When it started before the range (or its start is unknown) and retention already deleted its counters from before the range, its oldest counters inside the range are the baseline instead: the spend between the range's start and that reading is left out, a slight undercount rather than the generation's whole cumulative counter. Then, per project:

| Field | Rule |
|---|---|
| `tasks`, `delivered` | Items of the range, and those delivered |
| `attempts`, `review_rounds`, `same_tier_retries`, `escalations` | Summed over the items |
| `task_cost_usd`, `coordinator_cost_usd` | The items' estimate, and the coordinators' |
| `coordinator_share` | The coordinators' part of the two, 0 to 1 |
| `cost_per_delivered` | Both together, divided by `delivered`; `null` without a delivered item |
| `coordinator_cost_per_delivered` | The coordinators' alone, divided by `delivered` |
| `wakes`, `wakes_per_delivered` | Messages admitted to its coordinators in the range ([below](#wakes)), and divided by `delivered` |

### Wakes

A message admitted to a coordinator starts a turn on its whole context, so each one is a **wake**. The ledger counts the messages addressed to a coordinator lane of the project, created in the range, that reached it: state `admitted`, or `replied`, which a message passes admission to reach. It groups them by coordinator, by sender (the owner, a session by its handle and role, or the console) and by message kind, and classes each by the table of [the quiet coordinator](../proposals/0011-economy.md#the-quiet-coordinator), from what a stored message says of itself (`metrics.WakeClass`):

| Class | Messages |
|---|---|
| `wake` | The owner's; a session's instruction or answer (a request, a report, a verdict); a notice of the console that asks for a reply (`notice_kind` `acknowledgement`, as the idle-worker warning) or carries an owner request (`request_id`). Any other `notice_kind`, such as `input_waiting`, asks for no reply and is `console` |
| `digest` | A session's notice |
| `console` | Every other notice of the console. No stored field tells a launch failure from a queue notice, so these notices stay classed `console` until slice E2 records the class of each notice and splits this row into wake and digest |

### Window points per dollar

The dollar figure is comparable across sessions and models; the budget that runs out is a subscription window's `used_pct`. The ledger measures how many **window points** one estimated dollar takes, per subscription and window, from attributed readings (`provider_windows` with a subscription) and attributed usage (`usage_slot` with the same subscription):

1. The readings of the range are grouped by subscription, window and reset time (`resets_at`, to the minute). A group with fewer than two readings measures nothing.
2. A group's **points** are its highest reading less its lowest; its **spend** is the subscription's estimate in the UTC slots from the slot that holds its first reading to its last reading.
3. `points_per_usd` is the sum of the points over the sum of the spend, and `null` without spend.

A reading is a lower bound and other clients spend from the same windows ([Subscription windows](#subscription-windows)), so the rate overstates what CodeATC's own dollar costs; a window that reset inside the range counts each period apart. Readings and slots of no subscription are left out. Slot boundaries make the spend a 15-minute approximation.

### What the console does with it

Nothing automatic: the ledger is read on the Usage page's **Per task** tab and through the routes. The coordinator's brief, launches and limits are unchanged. Slices E1 to E6 add the settings that act on it, each compared with the baseline this slice measures: spend per task delivered, the coordinator's share, wakes per task, review rounds and same-tier retries.

### Database cost

Each answer is a few queries, none of which scans a large table without a bound:

| Query | Reads |
|---|---|
| `LedgerSessions` | Sessions of the range (on `sessions_project_state` for a project, else a scan of `sessions`, hundreds to a few thousand rows), then `session_usage` by its primary key for those lanes |
| `CoordinatorSpendInRange` | The coordinator lanes of the range, then their `session_usage` rows twice by the primary key |
| `CoordinatorWakes` | Those lanes' messages of the range on `messages_to_lane` |
| `LatestProviderWindows`, then `WindowPeriods` per provider and window | One pass over `provider_windows` (as the limit cards make), then each window's readings of the range on `provider_windows_latest` |
| `SubscriptionSlotSpend` | `usage_slot` of the range on `usage_slot_time`, grouped by subscription and slot: at most 2,880 rows per subscription for 30 days |

`GET /v1/usage/tasks` runs all of them; `GET /v1/usage/wakes` the third; `GET /v1/usage/points` the last two.

The [budget guard](./coordinators.md#budget-guard) reads the same rows for a launch's expected cost: `LedgerSessions` of one project over the last 7 days, of which the median priced estimate of the sessions counted as attempts (`MedianAttemptCostUSD`), and `WindowPeriods` and `SubscriptionSlotSpend` for one subscription's window over those days, measured as window points are (`PointsPerUSD`). Each is measured at most once every 10 minutes per project and window. Its daily cap sums `usage_slot` of one project since midnight on `usage_slot_project` (`ProjectSpendSince`).

## Backfill with ccusage

ccusage v20 reads the same local files for both providers and fills in history. The owner installs it at one pinned version, through mise for example. Unverified: which v20 release to pin. `atcd` runs it from the absolute path in its configuration, because LaunchAgent and systemd environments have a minimal `PATH`.

- **Commands:** `ccusage claude daily --json` and `ccusage codex daily --json`, with `--since <YYYYMMDD>` and `--until <YYYYMMDD>`.
- **When:** once per machine at enrollment, for all history; then nightly at 03:30 machine-local time, for the previous two days.
- **Storage:** `atcd` posts the output to the console, which upserts the table `usage_daily` with `source` `ccusage`, keyed by machine, provider, date, model, and source, with token counts, ccusage's `costUSD` as `cost_estimate_usd`, and the ccusage version. Reruns are safe. Model is `all` when the output has no per-model breakdown. Unverified: the per-model field in v20's daily JSON. The DDL and retention are in [data-model.md](./data-model.md#usage-snapshots).
- **How `atcd` runs it.** The environment variable `ATCD_CCUSAGE` is the absolute path of ccusage; unset, the scheduled backfill is off. `atcd` runs `ccusage --version` and then each provider's daily report, and posts the rows to `POST /v1/machines/{id}/usage/daily` ([worker-protocol.md](./worker-protocol.md#usage-backfill)) in requests of at most 1,000 rows. The first run, with no `--since`, happens once per machine: `atcd` writes `backfill.json` in its state directory when it succeeded, and tries again every 30 minutes until it does. The nightly run is at 03:30 machine-local time and covers the two days before today (`--since` the day before yesterday, `--until` yesterday). `atcd backfill [--since YYYYMMDD] [--until YYYYMMDD] [--provider claude|codex] [--dry-run]` runs one backfill on demand; `--dry-run` posts nothing and prints the rows. Nothing runs it except these.
- **What the rows are (unverified against v20).** A day with a per-model breakdown in which every model has its own cost is one row per model; any other day is one row with the model `all` and the day's totals and cost, so a day's cost is never dropped or counted twice. For Codex, ccusage's `inputTokens` includes the cached part, so the row's input is the input minus `cachedInputTokens`, and `cachedInputTokens` is the cache read; reasoning tokens are part of the output and the daily row has no field for them. The field names are those of ccusage's documented daily reports (`modelBreakdowns`, `cacheCreationTokens`, `cacheReadTokens` and `totalCost` for Claude; `models`, `cachedInputTokens` and `costUSD` for Codex); a name that a report does not carry reads as zero. A day is `YYYY-MM-DD`, `YYYYMMDD`, `Jan 2, 2006` or `2006/01/02`.
- **Which source a chart reads.** A day that atcd's rollups cover for a machine and provider is charted from them, and from ccusage otherwise, so a day is never counted from both. Days before the machine’s telemetry therefore show ccusage’s numbers.
- **Why not the minute table:** `usage_minute` holds 30 days and only the time since telemetry was turned on. ccusage history is older and has no lanes. `session_usage` does not fit either, because that table keeps 30 days.
- **Reconciliation:** the console sums UTC slots into current display days and compares them with the independent ccusage rows. Legacy days keep their original zone and exact coverage in a separate table; they are not merged into current-zone reconciliation. A gap above 5% on a full day is a receiver or tailing defect, or a machine whose telemetry was off.

## Cost semantics

The owner pays flat subscription prices, so the real limits are the subscription windows, not dollars. Every dollar figure is an API-equivalent estimate: what the same tokens would cost at public API list prices.

- Every label, column, and chart title says "API-equivalent (estimate)". The words "cost", "spend", and "bill" never stand alone.
- Four estimators exist and can disagree: Claude Code's own (`claude_code.cost.usage`, and the status line's `cost.total_cost_usd`), Codex's own (`codex.turn.cost_microusd`; Unverified: its meaning), `atcd`'s price table, and ccusage. Chart titles and tooltips name their estimator.
- `cost_usd` in `usage.session` uses the status line figure for Claude when present, and `atcd`'s price table otherwise. `cost_usd` in `usage.minute` uses the CLI's own figure when a data point carries one, and the price table otherwise. The table is `internal/pricing/prices.json`, with an `as_of` date and per-million-token prices for input, cache read, cache creation, and output per model. An unknown model yields null, never 0. The table of December 30, 2026 holds the Claude models and the OpenAI models of the two public price lists (December 30 added the `gpt-6` family, among them `gpt-6.1-sol`, the Codex model of the runs [proposal 0011](../proposals/0011-economy.md#measured) measured) (platform.claude.com `about-claude/pricing` and developers.openai.com `api/docs/pricing`), at the standard tier. A model name is lower-cased and loses a provider prefix, a context tag such as `[1m]`, a date suffix and `-latest`, and a Claude name has its dots as dashes (`claude-opus-4.5` is `claude-opus-4-5`). Claude Haiku 5.5 carries the price for prompts up to 100,000 tokens, since a rollup cannot tell a longer prompt; OpenAI models carry the price up to 272K input tokens, have no cache-write price, and price reasoning tokens inside the output. A model of the owner's that the lists do not name, such as the codenames of the fixtures, has no estimate until the table gets a line for it.
- Limit percentages are never converted into dollars.

## Retention

Each store keeps data for a fixed period. The console database periods, on SQLite and Postgres, are the ones in `data-model.md`.

| Store | Data | Kept for |
|---|---|---|
| Console database | `usage_minute` | 30 days, in whole UTC days, after slot counters are safely retained |
| Console database | `session_usage` | 30 days |
| Console database | `provider_windows` | 400 days |
| Console database | `usage_slot`, legacy day metadata, `usage_daily`, `usage_daily_project`, `usage_session`, `usage_subscription_daily` | Kept |
| Console memory | The [resource ring](#resource-ring) | 24 hours, and until the console stops |
| `atcd` state | Offset cache; drop files | Entries for files modified in the last 30 days; 7 days |
| `atcd` state | Journaled rollups | Until uploaded, within the 7 day and 50 MB cap, then 24 hours |

Rollup integration tests wait for the complete expected token and request totals, as well as session labels, before checking series. The presence of a row alone does not mean all points have been journaled.

## Privacy

No prompt, response, tool argument, tool output, or file content reaches any rollup, event store, console table, forwarded record, or fixture.

- **Claude Code:** `OTEL_LOG_USER_PROMPTS`, `OTEL_LOG_ASSISTANT_RESPONSES`, `OTEL_LOG_TOOL_DETAILS`, `OTEL_LOG_TOOL_CONTENT`, and `OTEL_LOG_RAW_API_BODIES` stay unset (all off by default). `claude_code.user_prompt` then carries only the prompt length.
- **Codex:** `[otel] log_user_prompt = false`, also the default, so `codex.user_prompt` carries `[REDACTED]`. The receiver deletes the tool `arguments` and `output` that Codex logs anyway.
- **Identity:** the receiver deletes email and account attributes from both providers.
- **`atcd`:** reads only the fields in `session-discovery.md`; never reads history files, Codex auth files, or `.key` files; the subscription reader reads only the Claude metadata fields listed above; and never sends content fields.
- **Labels:** contain no secrets. A session title can contain words a person typed, so it goes to the console only, never into a label or a forwarded record.
- **Fixtures:** are redacted by allowlist and checked by a test, as `session-discovery.md` describes.

## Open questions

These questions remain open. The owner or the owner of `data-model.md` settles each one.

- Does the coordinator ceiling accept an `aged` reading, or does it require `fresh` before an autonomous launch?
- Is attributing Codex metrics to the only working Codex session good enough, or must Codex charts show per-session usage from layer 2 only? Codex metrics carry no conversation ID, and sessions in the shared app-server make the rule weaker.
- How many `usage_minute` rows do the four machines produce per day? The 30-day retention assumes fewer than 50,000 per day; the deployment measures it after one week.
- The Fleet chart's parse-reject counts and the machine warnings travel in the heartbeat report (`parse_rejects_1h` and `warnings`, [worker-protocol.md](./worker-protocol.md#heartbeat)). The console keeps the last report of each machine as `machines.last_report`, which `GET /v1/usage/fleet` reads, so the Fleet panel shows the latest values; their history is not stored, so the chart of parse rejects over time is not drawn. Release A4's [resource ring](#resource-ring) keeps 24 hours of load, CPU, memory, swap, pressure and sessions running in memory, and could carry `parse_rejects_1h` the same way if the owner wants that chart.
