# Session discovery

**Specification · December 13, 2026.** This spec meets PRD requirements R1 to R3 within the scope of the agent command center proposal. `atcd` runs as the owner's user on every machine, macOS or Linux. It finds every Claude Code and Codex CLI session on its machine, whether the console launched it or a person started it by hand in tmux on any socket or in a plain terminal. It derives each session's state and reports it to `atc-tower` through the events in [data-model.md](./data-model.md) and the live summary in [worker-protocol.md](./worker-protocol.md). The operating system process that owns a session is the primary key. `atcd` joins that process to its tmux pane and to the provider's session file or rollout. Every file format here is undocumented, so `atcd` validates each record, falls back to another source when validation fails, and never guesses a mapping it cannot prove.

## Terms

These terms have one meaning throughout this spec and [metrics.md](./metrics.md).

| Term | Meaning |
|---|---|
| Owner process | The process that writes the session's records. For Claude Code, it is the `claude` process named in `~/.claude/sessions/<pid>.json`. For Codex, it is the process that holds `~/.codex/thread-writer-locks/<thread-id>.lock`: either a TUI started with `--no-daemon`, or the shared app-server daemon. |
| Client process | A Codex TUI attached to the shared daemon. It runs in the pane the person sees, but the daemon writes its rollout. |
| Process key | `(machine, pid, process start time)`, the identity of an observed session in `data-model.md`. The start time guards against PID reuse. |
| Lane | A ULID that never changes for one session. The console assigns it at launch (managed), and for an observed session when it first receives a row with no `lane_id` ([worker-protocol.md](./worker-protocol.md#heartbeat)); `atcd` never makes one up. Discovery keeps the console's assignment in `~/.local/state/atcd/lanes.json`, keyed by process key, as the cache that lets a restart of `atcd` report the same lane at once; the entry carries `adopted` when the lane replaced a managed lane the console does not know. The console stays the authority over the lane of an observed session: a lane lost with the file is assigned again to the same process, and a lane the console replaces is replaced. A managed session keeps the lane of its launch, unless the console adopts it (see `AssignLanes`). |
| Generation | A counter within a lane, starting at 1. Discovery raises it when the provider session ID changes under the same owner process, for example after `/clear` in Claude Code (`start_reason` `clear`). |
| Managed, observed | Launched by the console in tmux on the console's socket, or found by `atcd` |

## Package layout

The discovery code lives in these packages of the `atc-tower` repository.

```text
internal/discovery/proc/         process table: ps_darwin.go and openfiles_darwin.go (ps, lsof); procfs.go and proc_linux.go (/proc, read from a root so a test can use a tree of its own); parse.go (ps, lsof and fixture text); static.go (a source of fixed data)
internal/discovery/tmux/         tmux.go: socket enumeration and list-panes, through the restricted Observer of internal/tmux
internal/discovery/claude/       registry.go (sessions/<pid>.json), transcript.go (projects/**/*.jsonl)
internal/discovery/codex/        locks.go, rollout.go, index.go (session_index.jsonl)
internal/discovery/merge/        merge.go (join algorithm), state.go (state machine)
internal/discovery/watch/        poll.go (macOS and fallback), inotify_linux.go (fsnotify)
internal/discovery/intervals.go  every interval and limit in this spec, as constants
internal/discovery/tested_versions.go
internal/discovery/              the Engine: engine.go (API), step.go, sources.go, records.go, usage.go, state.go (lanes.json, offsets.json)
internal/daemon/discover/        the adapter that runs the Engine inside atcd as a daemon.SessionSource (see "Inside atcd")
internal/fixtures/capture/       `atcd fixtures capture`, the redactor and the redaction check
testdata/fixtures/               captured, redacted samples (see "Test fixtures")
```

Intervals and limits are constants in `intervals.go`, not user settings, in the first release. `Config.Scale` multiplies the intervals of the loop (`Intervals`: the cycle, the process, pane, socket, tail and index reads, the reconcile, the minimum gaps between reports) so that a test runs a minute of the spec in a fraction of a second; the daemon never sets it. What is measured in CPU time or kept for days is never scaled.

### Engine API

The engine imports nothing of the daemon or the console link. The daemon drives it and journals what it emits.

- `discovery.New(Config)` builds an `Engine` and reads `lanes.json` and `offsets.json`. `Config` names the home directory and, for tests, replaces each source: the process table (`proc.Source`), tmux (`tmux.Source`), the file system, the clock, the Codex version lookup and the project resolver.
- `Run(ctx, emit)` starts the watcher, runs one `Step` every 500 ms or when a watched directory changes, and passes each event to `emit` in order. On return it saves the caches (`Flush`). `Step(ctx)` is the same cycle for a caller with a loop of its own; it returns the events.
- An emitted `protocol.Event` carries `type`, `occurred_at`, `lane_id`, `generation` and `data`. It carries no `seq` and no `id`: the journal assigns both.
- `Snapshot()` returns the live rows (the heartbeat's `sessions.snapshot`), the rows of sessions that ended in the last 24 hours, the entries of the live summary, the machine warnings `watch_degraded` and `untested_version`, `parse_rejects_1h`, and `Complete`. It is the state as of the last cycle, and it never waits for a cycle that is running (a cycle reads `ps`, `lsof` and `tmux`, and the daemon's heartbeat must not stand behind them). `Complete` says discovery has seen the whole machine: the process table was read and is not stale, and tmux's sockets and the panes of each were read in one whole pass. It is false before the first cycle ends, whenever the last read of the process table failed, and until a first pass over tmux went through, because the console ends every lane that a snapshot leaves out. `ParseRejects()` returns the counter `atcd.parse_rejects{source,reason}`.
- `AssignLanes` takes the lane assignments of a heartbeat or upload answer. It never waits either: the assignments are queued, applied at the start of the next cycle, and applied by `Flush` before it saves, so an `atcd` that stops between an answer and the next cycle keeps what the console assigned. A session with no lane takes the lane, and adopts its generation when that is higher than its own. An observed session that has another lane takes the new one too, because the console is the authority: it assigns a new lane to a process whose lane it ended in error or never stored ([worker-protocol.md](./worker-protocol.md#heartbeat)). The session then reports as new under the new lane (its row, its provider session and its usage again, and nothing that waited for the old lane), and an answer that still names the lane it left is ignored. Discovery remembers each lane a session gave up (for a new assignment, for a noted launch, or by adoption), with the time it was given up; an assignment that names it is ignored and sets that time again, because the console repeats an assignment until it withdraws it, which for the duplicate of a launch is when it applies `session.launch_started`. A lane that no assignment named for 24 hours is forgotten (`AbandonedKeep`), in the cycle's housekeeping, under the engine's lock and with no I/O. So a late assignment is ignored for as long as the console still sends it, and no answer can still be on its way a day after the last one that named the lane, while the set no longer grows by one lane for every re-lane and adoption. A managed session never takes another lane, and an assignment for it is ignored, with one exception: an assignment that carries `replaces` with the session's lane is the console adopting a managed lane it does not know. The session then becomes observed under the assigned lane, keeps `adopted` in `lanes.json`, and does not take the managed lane back. The sessions of a daemon thread that shares its daemon's process key never switch. `NoteLaunch` takes what a managed launch knows before the provider writes anything (the lane and generation, the PID, and for Claude the `--session-id`): the session of that process is managed under the launch's lane, whatever else it holds or is assigned (see "Merge algorithm", step 8). A noted launch is kept while the session of its process lives, and forgotten when that session ends or the console adopts it; a launch whose process has no live session is forgotten 24 hours after it was noted (`LaunchKeep`). `SetOrphans` names the managed lanes the console does not know. `Flush` saves the caches.

### Inside atcd

`internal/daemon/discover` runs the engine as the daemon's `daemon.SessionSource`, and `atcd run` uses it by default (`discover.New` over `$HOME`, `${TMUX_TMPDIR:-/tmp}/tmux-<uid>`, the real process table, and the daemon's state directory for `lanes.json` and `offsets.json`). A daemon built with no source (`daemon.NoSource`) discovers nothing and never sends a snapshot. The adapter does four things:

- **Journal.** Each event the engine emits goes to `Host.Emit`, which validates it as the console will, numbers it and writes it to the journal before anything uploads it. An event the host refuses as invalid is a bug of the engine: it is logged at error level and dropped, never offered twice. An event the journal fails to take is offered again up to five times, a pause doubling between the offers, and then dropped and logged; the engine has already counted it as reported, so what is lost is one row (the next change sends another) or one fact.
- **Snapshot and summary.** `Snapshot()` returns the engine's rows and `Complete`, and `Summary()` its live counters; the daemon sends the heartbeat snapshot only while `Complete` is true.
- **Lanes.** `AssignLanes` hands the valid assignments of every heartbeat and upload answer to the engine. The daemon keeps no lane file of its own: `lanes.json` has one writer, the engine, whose entry for a process holds its lane, generation and last reported provider session, so that a restart neither reports a binding again nor takes a `/clear` that happened meanwhile for none.
- **Health.** Every two seconds the adapter tells the daemon which of `watch_degraded` and `untested_version` the engine raises, and the count of records it refused in the last hour; the next heartbeat carries them.
`atcd` sets `Config.Project` to the resolver of the usage collector (`usage.ProjectResolver.ID`), so that a session's row and its rollups name the project the same way and there is one implementation of [metrics.md](./metrics.md#project-resolution). The row carries a registry ID when rule 1 matched (the origin remote is a repository of a project), when rule 2 matched (the longest checkout path of any repository of a project), or when the component rule 3 found is the slug of a registry project; rules 4 to 6 name a project for a metric label and give no registry ID. Rows are rebuilt every cycle, so a registry change moves a running session without a restart. `atcd` sets `Config.Prices` and `Config.SessionCost` from the same collector. Without a `Config.Project` (a test of the engine alone) a row names no project.

`internal/integration` tests the whole path: the console on a real Postgres, `atcd` in the same process, real tmux and fake agents on a disposable socket, and the fixtures of this spec laid out in a home directory of the test's own. It checks that sessions reach the owner's API with their state and a lane, that lanes survive a restart of `atcd`, that no snapshot is sent before discovery has looked at the machine, that a console restart loses and repeats nothing, that a lane the console ended in error comes back with a new one that `atcd` takes, and that OTLP points of discovered sessions are labeled with their lane and project and reach the console's usage API.

## Sources

`atcd` reads the sources in the following tables and nothing else. It never reads `~/.claude/history.jsonl`, `~/.codex/history.jsonl`, `~/.codex/auth.json`, or any `*.key` file, and it never opens a `*.key` file in `~/.claude/sessions/`, not even to watch it for changes.

### Claude Code sources

Claude Code 2.1.33x writes a registry file per live process and an append-only transcript per session.

| Source | Fields used | Verified on macOS (2.1.332) |
|---|---|---|
| `~/.claude/sessions/<pid>.json` | `pid` (number), `sessionId`, `cwd`, `startedAt` (epoch ms), `procStart` (string in `ps -o lstart` format), `version`, `kind` (`interactive` seen), `entrypoint` (`cli` seen), `pidDomain` (`darwin` seen), `name`, `nameSource`, `tmux` (`<session>:@<window>.%<pane>`), `status`, `statusUpdatedAt` (epoch ms), `updatedAt` (epoch ms), `messagingSocketPath` (`/tmp/cc-socks/<pid>.sock` seen), `peerProtocol`, `peerFeatures`, `crossSessionInbound` (read when present; none seen) | Yes. `bridgeSessionId` and `asksForConvertedSkills` also appear; `atcd` ignores them. |
| `~/.claude/sessions/<pid>.<hex>.key` | None. Skipped by name. | Present |
| `~/.claude/projects/<encoded-cwd>/<sessionId>.jsonl` | Records with `type` `assistant` and `user`. From `assistant`: `timestamp`, `cwd`, `gitBranch`, `sessionId`, `requestId`, `message.id`, `message.model`, `message.stop_reason`, `message.usage`, and the `type` of each `message.content` block. From `user`: `timestamp` and the `type` of each content block. | Yes. A transcript holds about 25 other record types; `atcd` skips them. |
| `~/.claude/projects/<encoded-cwd>/<sessionId>/subagents/*.jsonl` | Same as the transcript, counted into the parent session | Directory present |
| Status line drop file | Rate limits, cost estimate, and context use (`context_window`, and the model id for a `[1m]` window); the contract is in `metrics.md` | Not written yet |

Spike S2 (December 13, 2026, 2.1.332 on macOS, scratch sessions) recorded these registry `status` values:

| `status` | When | `waitingFor` |
|---|---|---|
| `idle` | The turn ended; the prompt is empty | Absent or null |
| `busy` | The model is generating, or a non-shell tool runs | Absent |
| `shell` | A Bash tool command is running | Absent |
| `waiting` | A permission prompt is open | `permission prompt` |

Other `waitingFor` values (a question, a plan approval) were not seen in a run. The Claude Code 2.1.346 binary for Linux holds exactly two candidates, side by side in its string table next to `onHostStatusChange`: `permission prompt` and `input needed`; nothing else sits with them. The binary is compiled bytecode, so when each is written could not be read from it. More facts from the spike:

- `procStart` is in UTC, while `ps -o lstart=` prints local time. `atcd` runs `ps` with `TZ=UTC` so the two strings compare directly, and it parses both as UTC.
- A clean `/exit` deletes the registry file. A crash leaves it behind, which is the stale case below.
- `/clear` keeps the process and the registry file and writes a new `sessionId` into it.
- `claude -p` writes a registry file too, with `entrypoint` `sdk-cli` (and `kind` `interactive`), and deletes it on exit.
- A subagent writes `<sessionId>/subagents/agent-<hex>.jsonl` and a sidecar `agent-<hex>.meta.json`. A named session also has `<sessionId>/custom-title.json`.

Assistant lines repeat: one API message spans several lines with the same `message.id`, each with the full `usage`. On one macOS machine, one transcript had 23,296 assistant lines for 12,979 distinct message IDs. Token totals must count each `message.id` once, with the values from the last line seen for that ID.

Transcripts are large: on one macOS machine, the median is 1.7 MB, the largest is 338 MB, and the total is 7.2 GB. `atcd` must never read a whole transcript on the hot path (see "Resource limits").

### Codex sources

Codex writes one rollout per thread and runs most TUIs through a shared app-server daemon.

| Source | Fields used | Verified on macOS |
|---|---|---|
| `~/.codex/thread-writer-locks/<thread-id>.lock` | The file name (thread ID) and the PID that holds the file open | Yes. The daemon holds it for daemon threads, and the TUI holds it for `--no-daemon` threads. |
| `~/.codex/sessions/YYYY/MM/DD/rollout-<timestamp>-<thread-id>.jsonl` | Top level: `type`, `timestamp`, `ordinal`, `payload`. `session_meta`: `id`, `cwd`, `git.branch`, `cli_version`, `source`, `originator`. `turn_context`: `model`, `effort`, `cwd`, `turn_id`. `event_msg` with `payload.type` `task_started`, `task_complete`, and `token_count`. | Yes, in rollouts created by 0.172.0 and 0.174.0 |
| `~/.codex/session_index.jsonl` | `id`, `thread_name`, `updated_at` | Yes. Only `thread_name` appeared; the parser also accepts `name`. |

Facts that shape the design:

- A default `codex` TUI connects to the shared daemon. `codex --help` says `--no-daemon` runs "without the shared background server, even if it is already running". On macOS, the daemon (`~/.codex/packages/app-server-daemon/releases/<version>/bin/codex --listen --managed-daemon`) held three rollouts open, and the daemon-mode TUI held none. Matching a TUI to the rollout it holds open works only for `--no-daemon` TUIs.
- `session_meta.cli_version` is the version that created the thread, not the one running it. On macOS, a 0.177.3 `--no-daemon` TUI was writing a rollout whose `session_meta` says 0.174.0.
- `session_meta.source` is a string (`vscode` seen, with `originator` `codex-tui`) or, for a subagent thread, an object `{subagent: {thread_spawn: {parent_thread_id, depth, agent_path, agent_nickname, agent_role}}}`.
- `token_count` carries `info.total_token_usage` (cumulative for the thread) and `rate_limits`. Rate-limit windows are identified by `window_minutes`, as `metrics.md` describes.
- These processes are not sessions: `codex-code-mode-host`, the daemon updater, and the ChatGPT extension host under `~/.codex/plugins/`.

Codex 0.177.3 writes no rollout record while it waits for an approval (spike S2, a `--no-daemon` TUI with `-a on-request -s read-only`). The open prompt left the rollout unchanged. After approval, the command appeared as an `event_msg` `item_completed` record with `item.type` `CommandExecution`. So the rollout cannot show `waiting_for_input` for Codex. Rollouts from 0.177.3 also contain record types the table above doesn't list: top-level `token_usage_record` and `world_state`, `event_msg` `thread_settings_applied`, and `item_completed` items of types `UserMessage`, `AgentMessage`, `CommandExecution`, and `McpToolCall`. `token_count`, `task_started`, and `task_complete` are still written.

### Operating system sources

`atcd` reads the process table, open files, and tmux on each OS as follows.

| Need | macOS | Linux |
|---|---|---|
| Process table | `TZ=UTC ps -axo pid=,ppid=,lstart=,tty=,comm=`, one call (UTC, to match the registry's `procStart`) | `/proc/<pid>/stat`, `/proc/<pid>/comm`, `/proc/<pid>/exe` |
| Codex flags, to tell a daemon from a TUI | `ps -o args= -p <pid>`; flags are kept and values discarded | `/proc/<pid>/cmdline`, flags only |
| Working directory | `lsof -a -p <pid> -d cwd -Fn` | `readlink /proc/<pid>/cwd` |
| Executable of a Codex process, when the table row names no path | `lsof -a -p <pid> -d txt -Fn`, once per process | `readlink /proc/<pid>/exe` |
| Holder of a lock file | One `lsof -w -p <codex pids> -Fpn` call; the files under `thread-writer-locks/` are the answer. (`lsof -t` names no file, and a file argument per lock would grow with the number of threads ever written.) Both systems name an open file by its real path, so the directory is matched by its real path as well as by the name it is given: a home on another volume, or a `~/.codex` that is a symbolic link, still finds its holders | Scan `/proc/<pid>/fd` of Codex processes only |
| CPU time | `ps -o time= -p <pids>` | `/proc/<pid>/stat` fields 14 and 15 |
| tmux panes | `tmux -S <socket> list-panes -a -F '#{pane_pid}\t#{session_name}\t#{window_id}\t#{pane_id}\t#{pane_tty}\t#{@lab_lane}'` | Same |

Spike S2 checked these on Linux (Ubuntu, Linux 7.0, Claude Code 2.1.346, Codex 0.172.0, tmux 3.6):

- `procStart` is not a date on Linux. It is the process start time from field 22 of `/proc/<pid>/stat`, in clock ticks since boot, as a decimal string (`137975287`). `atcd` compares it with the same field as a string. Only macOS uses the `lstart` format, in UTC.
- `pidDomain` is `linux:<machine-id>:pid:[<pid namespace inode>]`, where `<machine-id>` is `/etc/machine-id`. On macOS it is `darwin`.
- `messagingSocketPath` is under `/run/user/<uid>/cc-socks/`, not `/tmp/cc-socks/`.
- The tmux socket directory is `/tmp/tmux-<uid>/`, and the tmux server's `comm` is `tmux: server`. Panes have TTYs like `pts/0`.
- Codex is a native binary (`comm` `codex`), with no Node.js wrapper. The shared daemon runs from `~/.codex/packages/app-server-daemon/releases/<version>-x86_64-unknown-linux-musl/bin/codex`; it was 0.177.4 while the CLI was 0.172.0.
- Codex 0.172.0 also writes no rollout record while an approval prompt is open.
- Claude Code 2.1.346 reports `busy`, not `shell`, while a Bash command runs, and writes `waiting` with `permission prompt` about 1.5 seconds after a prompt opens. `atcd` maps `busy` to `working`, and `shell` to `working` while the main turn runs, so this needs no version switch.
- Claude Code 2.1.353 writes `shell` while a background shell lives, after the main turn ended. Observed with Claude Code 2.1.353 on Linux on December 22, 2026: a coordinator's transcript ended its turns with `end_turn` while a background `eza` its Bash tool started on December 20 still ran (its output went to the session's `tasks/*.output`): the registry said `shell`, with a fresh `statusUpdatedAt`, from 08:46 to past noon. Read as `working`, the coordinator never reached its prompt for the console, and none of the `/compact` commands it queued for itself in that time was typed. The 2.1.332 `working-tool` capture is the same case: its `sleep 25` went to the background, its `tool_result` came a second after the `tool_use`, and the turn ended before the registry said `shell`.
- Claude Code 2.1.346 also writes `busy` and `waiting` while the main conversation sits at its prompt with background work running. Observed on Linux on December 13, 2026: a coordinator session ended its main turn at 22:00:51 (an `assistant` record, then two `system` records) with a background agent running ("1 running task"). The registry then said `busy` until 22:14:09, and `waiting` with `permission prompt` until 22:19:09, while the main transcript got only `system` and `queue-operation` records and two short turns that answered the agent (22:17:11 and 22:18:57), and the agent's transcript resumed each time right after a `queue-operation`. The owner saw the session idle at its prompt, not waiting for the owner. atcd had shown `waiting_for_input` (`awaiting_permission`) for those five minutes; rule 2 below now shows `working`.

## Process identification

`atcd` decides which processes are sessions before it joins anything.

- A Claude process is one whose PID appears in a valid registry file, whose `comm` is `claude` (or `node` with a registry file that names it), and whose start time matches `procStart`. A `claude` process without a registry file stays `starting`, and after 30 seconds it gets the warning `no_registry`. A registry file whose start time differs belongs to a dead process whose PID was reused: it is ignored, and the new process is judged on its own. A `claude` process with no registry file that has a session's `claude` process among its ancestors is a helper of that session, not a session.
- A process that is a child of `atcd` itself (`ps`, `lsof`, `codex --version`) is never a session.
- A Codex process is one whose executable base name is `codex`. It is the daemon when its flags include `--listen` or its executable is under `~/.codex/packages/app-server-daemon/`. Otherwise, it is a TUI: a writer with `--no-daemon`, a client without it. When a Node.js wrapper and a native `codex` child both match, the deepest `codex` process wins.
- A Codex daemon is never a session by itself. Each thread it holds can be one.

## Merge algorithm

`atcd` builds the session list in one pass per reconcile cycle and after each change event. The steps run in order, and each step uses only the results of earlier steps.

1. **Scan processes.** Read the process table once. Keep the Claude and Codex processes defined above and up to 8 ancestors of each.
2. **Map tmux panes.** For every live socket (see "tmux sockets"), run `list-panes -a` once. Build a map from `pane_pid` to socket, session, window, pane, TTY, and `@lab_lane`. The map is as old as the last read, up to 5 seconds, so a process first seen between two reads has no pane in it yet.
3. **Claude sessions.** For each valid registry file, drop it if its PID is dead or its start time does not match (a stale file). Otherwise, the process key gets a session with `provider_session_id = sessionId`, bound with method `registry`. Join the pane by walking the process's own PID and then its ancestors until one is a `pane_pid`; on macOS, the pane's shell was two levels above `claude`, and a managed launch runs `claude` as the pane's own process. A process whose walk passes another session's process before it reaches the pane, the pane's own process included, is an agent that session started (Claude Code's Bash tool running `codex` or `claude -p`): it is in no pane (see "Agents in another session's pane" below). Another session's process is a session of the cycle or any Claude Code process; a Codex ancestor with a bound thread is another session, including when both sessions use Codex. A Codex ancestor without a bound thread is a wrapper only along a shell-free launcher path; a shell between it and a nested Codex makes it a separate session and removes the child from the pane. When the walk disagrees with the registry's `tmux` field, including when it finds no pane, the walk wins, and the session gets the warning `tmux_mismatch`. A rejected registry file gives the session the warning `registry_invalid` and no provider session: the newest transcript of the process's directory decides the state, but nothing proves it is this process's, so nothing binds to it.
4. **Codex writers.** Resolve the holder of each lock in `thread-writer-locks/` with one `lsof` or a scan of the Codex processes' descriptors. For each thread held by a live Codex process, find the rollout by thread ID: the three newest date directories first, then the whole tree. Cache the path.
5. **Codex sessions.** A thread held by a `--no-daemon` TUI belongs to that TUI's process key, bound with method `writer_lock`; a TUI that holds several threads is the session of the one written most recently. For a thread held by the daemon, attach a client:
   - Candidates are the daemon's threads whose `source` is not a subagent and whose latest `cwd` (from `turn_context`, else `session_meta`) equals the client's working directory.
   - Exactly one candidate, and no other client in that directory: the session's process key is the client's, it is bound with method `rollout_match`, the row carries `client_pid`, and the pane join uses the client's ancestors.
   - Several candidates, or one candidate that several clients of one directory could own: `atcd` emits `session.unbound` with reason `ambiguous` and the candidate thread IDs, for each of those clients. It never picks one by recency.
   - No candidate after 30 seconds: `atcd` emits `session.unbound` with reason `no_rollout`. A `--no-daemon` TUI that holds no thread after 30 seconds gets the same fact.
   - An unbound client is a session in state `starting`, with no provider session.
   - A daemon thread with no client is a session only while a turn runs (from an IDE or the ChatGPT extension, for example), keyed by the daemon's process key and the thread ID. It stays a session after the turn until 30 minutes after its last rollout append, and then ends with `end_reason` `dormant`. An idle daemon thread that never ran a turn since `atcd` started watching is not a session.
6. **Subagents.** A Codex thread whose `source` names a `parent_thread_id` is not a session. Its tokens add to the parent session, and the parent's `subagents` count rises. Claude subagent transcripts work the same way.
7. **Generations.** When a session's provider session ID changes under the same process key, `atcd` raises the row's `generation`, reports the last counters of the old generation in a `usage.session` (see "Report to the console"), and emits `session.provider_session_bound` with the new generation. The console derives `session.generation_started` (`start_reason` `clear`) from the row. A change that happened while `atcd` was down counts too: `lanes.json` remembers the last provider session ID reported. A session whose provider session ID is not seen for a moment (an unreadable registry file) keeps its binding; only a different ID starts a generation.
8. **Managed or observed.** A session is managed when its pane is on the console's socket and its tmux session has `@lab_lane` set to a ULID; that value is its lane, `@lab_launch` its launch, and `@lab_generation` its generation. The pane's lane belongs to the pane's session alone: an agent that another session's process started in the pane is in no pane (step 3), so it is observed, its rows never name the pane's lane, and its end never ends it. Observed on Linux on December 22, 2026: a managed Claude Code worker ran `codex` with its Bash tool; the Codex process took the pane's lane, and its exit a few seconds later reported `session.ended` for the worker's lane while the worker ran on. A session whose process has a launch noted by `Engine.NoteLaunch` is managed as well, under the launch's lane and generation, from its first cycle or, when it was first seen before the launch was noted, from the cycle after: it does not wait for its pane, and it leaves a lane the console assigned to it in the meantime, which is not taken back. Every other session is observed: its first rows carry `lane_id` null, the console assigns a lane, and `atcd` keeps it in `lanes.json`. A session the console adopted in place of a managed lane it does not know is observed under the lane it was given, whatever its pane or launch says.
9. **Ended.** Unless a verified managed handoff succeeds, a process key that disappears ends its session: `session.ended` with `end_reason` `process_gone`. A daemon thread that went dormant ends with `end_reason` `dormant`, the value `data-model.md` lists. A process scan that failed ends nothing. For managed sessions, [terminal.md](./terminal.md) decides between `exited`, `stopped`, and `killed`. `atcd` keeps ended sessions for 24 hours in memory, for the live summary.

Before ending a managed process that disappeared, discovery checks for exactly one replacement session on the same console socket and pane, with the same lane, launch ID, provider, and launch generation (the pane option; `/clear` can raise the cached conversation generation independently). A successful process scan must show the old process key gone. The launch's pane process may instead be a still-running wrapper, but only when it has no bound provider session, is an ancestor of the new owner with only Codex or Node launcher processes between them (a direct child also qualifies), and is not itself a session of the cycle. Unbound Codex wrappers with bound Codex descendants and that same shell-free ancestry are omitted from the session list. A previously bound owner stays an owner when its writer lock is temporarily unreadable, including after a daemon restart; it never becomes a wrapper merely because the lock read failed. A matching handoff transfers the cached generation and provider binding, emits the new row with `replaces_process` ([worker-protocol.md](./worker-protocol.md#heartbeat)), and suppresses an end for the replaced owner. The lane cache retains the launch ID, pane identity, and replacement attestation over daemon restarts. A direct child of a non-Codex launcher can hand off before binding its provider session. A wrapper replacement must appear in the same discovery cycle as its predecessor disappears; a replacement across cycles is not joined. A process that merely execs another executable keeps its process key and requires no handoff. A new launch generation resets the old process key through the console's relaunch path before discovery reports it.

A managed Claude launch passes `--session-id <uuid>`, so its binding uses method `flag` before the registry file appears; the launch path tells discovery the ID, with the lane and generation (`Engine.NoteLaunch`), because discovery never reads the values of a command line. A managed Codex launch always uses `--no-daemon`, so it binds through the lock file without the client heuristic.

## State machine

`atcd` reports five of the six stored lane states that `data-model.md` defines (`pending`, `starting`, `working`, `waiting_for_input`, `idle`, `ended`); `pending` belongs to the console before a launch starts. `unreachable` is a UI condition derived from a stale machine heartbeat, and `stalled` is a display flag; neither is a stored state.

| State | Meaning | Reason on entry (`state_reason` of the row, and of the console's `session.state_changed`) |
|---|---|---|
| `starting` | The process exists, but its provider session is not bound yet | Not applicable (initial) |
| `working` | A turn is in progress: the model generates or a tool runs | `turn_started` |
| `waiting_for_input` | A turn is blocked on a person: a permission prompt, a question, or a plan approval | `awaiting_permission` when the source says so, else `awaiting_input` |
| `idle` | The last turn finished, and the CLI waits for the next prompt | `turn_finished` |
| `ended` | The owner process exited, or a daemon thread went dormant | `process_exited` |

When no source yields a state, the session keeps its last state and gets the warning `state_unknown`. A session that never had a derived state stays `starting`, with no such warning: a `claude` process without a registry file, and a Codex client with no thread, have their own warnings and facts. A state is dated by its source (`statusUpdatedAt` for the registry, the last task event for a rollout) and by the clock when the source does not say; the row's `state_at`, `state_reason` and `state_source` (`registry`, `transcript`, `rollout` or `process`) carry it, and the console derives `session.state_changed` from the change. A state is always dated after the one it replaces, by at least a millisecond, whatever its source says, because the console keeps the state with the newest `state_at`: `starting` is dated by the cycle that first saw the process, which can be later than the registry file that decides the state a moment after, and a state dated before it would never replace it.

### Claude Code derivation

`atcd` applies these rules in order, and the first match wins.

1. The process key is gone: `ended`.
2. The registry `status` is valid: `busy` is `working`, `shell` is `working` unless the main conversation has finished its turn, and `idle` is `idle`. A `shell` after the turn finished (by rule 3 below) is a background shell that outlived the turn, and the session waits at its prompt: it is `idle` with the reason `turn_finished`, dated by the transcript's last record, with `state_source` `transcript`. A Bash command of the turn leaves its `tool_use` as the newest record, so it stays `working`. `waiting` is `waiting_for_input` only when `waitingFor` names a person's decision and the main conversation has not finished its turn: `permission prompt` gives the reason `awaiting_permission`, and `input needed` gives `awaiting_input`. The turn has finished when the transcript tail would say `idle` by rule 3 (the newest `user` or `assistant` record is an `assistant` record with `stop_reason` `end_turn` or `stop_sequence`); a prompt of the main conversation leaves its `tool_use` as the newest record. Otherwise `waiting` is `working` with the reason `turn_started`: the prompt belongs to background work (a background agent or task) while the main prompt is free, which is how `busy` is read in the same case. A `waitingFor` that is absent or another value is also `working`, with the warning `unknown_status`, so a value a new version adds shows up.
3. The registry `status` is missing or unknown: the session gets the warning `unknown_status`, and the transcript tail decides. Take the newest `user` or `assistant` record. An `assistant` record with `stop_reason` `end_turn` or `stop_sequence` means `idle`. An `assistant` record with a `tool_use` block and no later `user` record means `working`. A `user` record newer than the last `assistant` record also means `working`. The transcript alone cannot show `waiting_for_input`.

### Codex derivation

`atcd` applies these rules in order, and the first match wins.

1. The owner process is gone, or a daemon thread is dormant: `ended`.
2. An approval or input request event after the last `task_started`, with no later resolution: `waiting_for_input`. The request events are the `event_msg` types `exec_approval_request`, `apply_patch_approval_request` and `request_permissions` (reason `awaiting_permission`), and `request_user_input` and `elicitation_request` (reason `awaiting_input`), the names of earlier Codex releases. Any later `event_msg` other than `token_count`, `thread_settings_applied` and `agent_reasoning`, and a `task_started` or `task_complete`, resolves the request. Codex 0.177.3 and 0.172.0 write no such event (spike S2), so this rule never fires for them; a Codex session waiting for approval shows as `working`. The case `waiting-request` is synthetic.
3. The last of `task_started` and `task_complete` is `task_started`: `working`.
4. The last is `task_complete`, or the rollout has no task events yet: `idle`.

### Stalled sessions

Stalled is a display flag, not a lane state. The console derives it when it reads a session: a session in `working` whose `last_activity_at` is more than 15 minutes old is shown as stalled. `atcd` advances `last_activity_at` on any registry change, on any append to the transcript, a subagent transcript, or the rollout, and whenever the owner process and its descendants have used 2 more seconds of CPU time since the last advance. The CPU time is read with the process scan, in one call, only for sessions that are `working` or `waiting_for_input`. The CPU rule keeps a long build or test run, which writes nothing to the transcript, from showing as stalled. A change of `last_activity_at` alone reaches the console in a row report at most once per 30 seconds per session; a change of anything else reaches it within a second.

## Polling and file watching

`atcd` uses inotify, through `github.com/fsnotify/fsnotify`, on Linux and `stat` polling on macOS. On macOS, fsnotify uses kqueue, which opens a file descriptor for every file in a watched directory, including the `.key` files in `~/.claude/sessions/` and every rollout under `~/.codex/sessions/`. Both paths feed one change queue, and the full reconcile catches missed events.

| What | Linux | macOS |
|---|---|---|
| `~/.claude/sessions/` | inotify on the directory | `ReadDir` and `stat` every 2 s |
| `~/.codex/thread-writer-locks/` | inotify on the directory | `stat` of the directory every 2 s: its modification time and size change when a lock file is added or removed |
| `~/.local/state/atcd/claude-limits/` | inotify on the directory | `ReadDir` and `stat` every 2 s. The reader of the drop files is T8's; discovery does not watch the directory. |
| Process table | Every 3 s | Every 3 s |
| tmux `list-panes`, per live socket | Every 5 s, and at once when a new session process appears | Same |
| tmux socket enumeration | Every 30 s | Same |
| Transcript and rollout tails | `stat` every 1 s for `working` and `waiting_for_input` sessions, every 5 s for `idle` and `starting` | Same |
| `~/.codex/session_index.jsonl` | `stat` every 5 s, then read the appended bytes | Same |
| Full reconcile | Every 30 s | Same |

If inotify setup fails or reports an overflow, `atcd` polls that directory at the macOS interval and adds the machine warning `watch_degraded`. A directory that does not exist yet (for example `~/.codex` on a machine without Codex) is polled until it appears, without the warning: only a real inotify failure, such as the watch limit, degrades. A change of a `*.key` file is never news. The engine checks what is due every 500 ms, so a tail interval is a lower bound. With these intervals, a new session appears in the console within 10 seconds, which is the plan's check for build step 2.

## Resource limits

`atcd` must stay inside these limits on a machine with 20 live sessions. `internal/discovery/bench_test.go` runs the merge against 20 fixture sessions and checks the work per cycle.

| Resource | Limit |
|---|---|
| CPU, 5-minute average, steady state | Under 1% of one core |
| Resident memory | Under 96 MB |
| Open file descriptors for discovery | Under 64. A tail read opens the file, reads the appended bytes, and closes it. No transcript or rollout stays open between cycles. |
| Child processes | At most 2 at a time (`ps`, `lsof`, `tmux`). `ps` and `lsof` have a 10-second timeout, because a loaded laptop with many sessions needs seconds for them; tmux calls have 10 seconds as well. A process table that is not read in time keeps the previous table, makes the snapshot incomplete (so no session ends on it), and is tried again after 3 seconds, then after twice the last wait up to 30 seconds. The failure is logged once per streak |
| `lsof` on macOS | Only for a new Codex process, for lock holders after the lock directory changes, and in the 30-second reconcile. Never in the 3-second scan. |
| First read of a session file | The last 1 MiB, to derive state, model, and branch at once. Full token totals come from a background scan, limited to 32 MiB/s and one file at a time. |

The background scan reads each Claude transcript and subagent transcript front to back, at most 16 MiB per 500 ms cycle, and then follows its end; `usage.session` waits until the scan has reached the end of every file of the session once. The Codex totals need no scan: a thread's `total_token_usage` is cumulative, so the newest `token_count` is the total. When the last 1 MiB of a rollout holds none, the first read goes back one MiB at a time, up to 8 MiB, to find it.

The scan keeps an offset cache at `~/.local/state/atcd/offsets.json`, mode 0600, keyed by path and valid for the inode it was written for. It holds offsets, token totals, the newest model and context size, and the last 32 messages' usage for Claude deduplication, and no content. The lines of one message are written one after another, so a window of recent message IDs counts each message once; in memory the window is 1,024 messages. After a restart, `atcd` resumes from the cached offsets. A file smaller than its cached offset was replaced, or has another inode, and `atcd` rescans it. Entries for files not modified in 30 days, or gone, are dropped.

`internal/discovery/bench_test.go` (`TestResourceLimits`) builds 20 sessions with 1.7 MB transcripts among 400 other processes, runs five simulated minutes of cycles with nothing changing, and checks the child-process, file-read, descriptor, memory and CPU limits above. In that test the engine's own work comes to about 0.1% of one core, with no file read and one process-table read per 3 seconds; the `ps` that read costs is not in the figure.

## Format drift

The Claude registry, the Claude transcript, and the Codex rollout are undocumented and change between releases. `atcd` survives drift through validation, version warnings, and fallbacks.

- **Validation.** Each parser declares its required fields and their JSON types and decodes into typed Go structs. A record with a missing required field or a wrong type is rejected, and the counter `atcd.parse_rejects{source,reason}` rises (`source` is `registry`, `transcript`, `rollout` or `index`; `reason` is `not_json`, `bad_type`, `missing_field`, `too_large` or `line_too_long`). Unknown fields and unknown record types are ignored, and so is a wrong type in a field of a record type discovery skips. A transcript `user` record also needs its `timestamp`.
- **Required fields.** Registry: `pid`, `sessionId`, `cwd`, and `procStart`. Transcript `assistant`: `timestamp`, `message.id`, `message.usage.input_tokens`, and `message.usage.output_tokens`. Rollout: `type`, `timestamp`, and `payload`; `session_meta` also needs `payload.id` and `payload.cwd`. In `token_count`, `payload.info` and `payload.rate_limits` may be null.
- **Fallbacks.** A rejected registry file falls back to the transcript rules, using the newest transcript in the folder for the process's working directory, with the warning `registry_invalid`. A rejected transcript or rollout record is skipped. When more than half of the records a tail has seen are rejected (at least 4, counted over roughly the last 2,000 records), the session gets the warning `format_drift` and keeps its last state.
- **Version gating.** Versions decide warnings, never parsing. `tested_versions.go` lists one entry per fixture set. The running version is the registry `version` for Claude, and `<executable> --version` for Codex, cached by executable path and modification time. On macOS, `ps` names a Codex TUI by the name it was started with, so `atcd` reads its path once from the program text (`lsof -d txt`). `session_meta.cli_version` is never used for this. An unlisted version gets the warning `untested_version`. When the executable cannot be run, because an upgrade replaced it while the TUI keeps running (on macOS, a TUI ran from `…/codex/0.174.0.upgrading/bin/codex`, which no longer existed), the version is unknown: the row has no `cli_version`, and no warning is raised.
- **Visibility.** Every warning reaches the console, and nothing is dropped silently.

On the macOS machine of the spike, the running Codex processes were 0.174.0 (the daemon and one TUI) and 0.177.3 (one `--no-daemon` TUI). The tested versions must therefore cover 0.174.0 as well as 0.177.x.

## Plain-terminal sessions

A session whose ancestor walk reaches no tmux pane is a plain-terminal session. `atcd` sets `terminal_kind` from the first ancestor it recognizes, nearest first: `ssh` (`sshd`, `sshd-session`), `ide` (a VS Code, Cursor, or JetBrains helper, by its name or the path of its executable), or `terminal` (a terminal application). A login shell, or any shell, on a TTY is `terminal` only when nothing stronger sits further up the chain, so a shell under `sshd` is `ssh`. A session on a TTY with no recognized ancestor is `terminal`; otherwise, it is `unknown`. The session carries `tty` from the process table. The console lists it and can message it, but it offers no attach. State derivation is the same as in tmux. A session in tmux is `tmux`, and carries no `tty`.

## tmux sockets

`atcd` reads every tmux server that belongs to its user, not only the default one, because PRD R1 requires tmux on any socket.

- **Enumeration.** The socket directory is `${TMUX_TMPDIR:-/tmp}/tmux-<uid>/`. `atcd` runs `list-panes` on every socket file there, through the restricted `Observer` of `internal/tmux`, which runs no command that changes a server. A socket that answers "no server running" is skipped, and `atcd` never deletes it; a socket that fails to answer keeps the panes of its last answer. On one macOS machine, five sockets existed, and only the one named `default` had a server.
- **The console's socket.** Managed sessions run on the socket file `codeatc` (`tmux -L codeatc`), which the row marks with `tmux_console` true. Until v1.0.0 the socket `lab-console`, which holds the sessions a `labd` launched before the rename, is a console socket too ([deployment.md](./deployment.md#old-tmux-socket)). The socket `lab-console-pilot` of an early prototype is an ordinary other socket. Each managed tmux session is named `atc-<handle>` (`atc-<lane ULID in lowercase>` for one launched before handles, until `atcd` renames it, [terminal.md](./terminal.md#session-naming)), and its session option `@lab_lane` holds the lane ULID. Discovery recognizes a managed session by `@lab_lane` only, never by its name, so a rename changes nothing but the `tmux_target` it reports.
- **Machine terminals.** The owner's shells run on the same socket in tmux sessions named `term-<terminal ID in lowercase>`, with the session option `@lab_terminal` and no `@lab_lane` ([terminal.md](./terminal.md#machine-terminals)). A shell is no Claude Code or Codex process, so discovery never reports it as a session. An agent CLI started inside a terminal is an observed session like any other pane without `@lab_lane` on this socket.
- **Restarts.** After an `atcd` or console restart, a session on `codeatc` with `@lab_lane` set is managed again with no other state, unless `lanes.json` holds an adopted lane for its process: the console did not know the managed lane and adopted the process as an observed session, naming the managed lane in the `replaces` of its assignment (worker-protocol.md, "Heartbeat"), and the session stays observed under that lane. A lane in `lanes.json` without `adopted` is one the console assigned to an observed session, and it never replaces the lane of a managed pane. `atcd` learns that the console does not know a managed lane from `replaces`, and adopts the session at once, so the warning `orphan_lane` is not raised; `Engine.SetOrphans`, which would raise it, has no caller.
- **Hand-made sessions on the console's socket.** A pane on `codeatc` without `@lab_lane` is observed.
- **Agents in another session's pane.** An agent CLI that a session starts in its pane, in any tmux server (a Claude Code worker that runs `codex` or `claude -p` with its Bash tool), is a session of its own, observed, and reported in no pane: no `tmux_socket`, `tmux_console`, `tmux_target` or `tty`, and `terminal_kind` `unknown`. Every key typed for it would reach the parent's prompt, so no keyboard route may find a pane for it: a message goes by the Claude Code messaging socket or `codex queue`, and is refused (`channel_unavailable`) when the session has neither, the console answers `no_pane` to a command, an answer, the screen and an attach, and `atcd` types no pending command. The parent keeps its pane and its lane, and the console refuses a row of another provider than a live lane's ([worker-protocol.md](./worker-protocol.md#heartbeat)).
- **Attach targets.** `tmux_socket` is the full socket path for every socket, and `tmux_console` is true only for the console's own socket (`/tmp/tmux-<uid>/codeatc`). `tmux_target` is `<session>:<window_id>.<pane_id>` on every socket.

## Report to the console

Discovery reaches the console in two ways. Journaled events (`POST /v1/machines/{id}/events`) carry every change, and the `live` relay's `summary` message carries the dashboard numbers every `summary_interval_ms` while a browser watches. The heartbeat's `sessions.snapshot` repeats one row per live session every 30 seconds ([worker-protocol.md](./worker-protocol.md#heartbeat)).

`atcd` uploads the events a machine may upload: row reports and facts. The events the console derives from a row (`session.discovered`, `session.state_changed`, `session.generation_started` and `session.activity`) are not uploaded; the console writes them when a row shows a first sight, a changed state, a new provider session ID under the same process key, or a later `last_activity_at`. The state machine above is still what gives the row its `state`, `state_reason`, `state_source` and `state_at`.

| Event | When | `data` |
|---|---|---|
| `session.updated` | A row changed: first sight, any field, or the arrival of a lane. At most one per row per second, and a change of `last_activity_at` alone at most once per 30 seconds | The row, in the field list below. The envelope carries the lane and generation, and neither while the lane is not assigned |
| `session.ended` | The process key disappears, or a daemon thread goes dormant | The final row, with `end_reason` |
| `session.provider_session_bound` | A provider session ID binds, and again for each new generation | `generation`, `provider_session_id`, `method` (`registry`, `flag`, `writer_lock` or `rollout_match`) |
| `session.unbound` | A Codex client cannot be bound | `reason`, `candidates` |
| `usage.session` | The counters of a generation changed, at most once per 60 seconds, and once when the generation ends | `generation`, `model`, the token counters, `context_tokens`, the context use (`context_used_tokens`, `context_window_tokens`, `context_pct`; [metrics.md](./metrics.md#context-use) derives them), `source` `transcript`. `cost_usd` is left out until `atcd` has the price table of [metrics.md](./metrics.md#cost-semantics); an unknown price is never 0 |
| `usage.window` | The newest reading of a Codex rate-limit window changed | `provider` `codex`, `window_name`, `used_pct`, `resets_at`, `window_minutes`, `plan_type`, `source` `codex_token_count`; `occurred_at` is the reading's own time |
| `usage.minute` | The rollups of the local OTLP receiver | As described in `metrics.md` |

A fact names its session's lane in its envelope, so it waits until the console knows the lane: the row that carries the lane goes first, then the facts, oldest first, each with the time it happened. The queue of facts is bounded, and a newer `usage.session` of a generation replaces an older one. The tokens of `usage.session` are Claude's `input_tokens`, `output_tokens`, `cache_read_input_tokens` and `cache_creation_input_tokens`, counted once per `message.id` over the transcript and its subagents, and for Codex the newest `token_count` of the thread and its subagent threads, in the types of [metrics.md](./metrics.md#rollups) (`input` is `input_tokens` less `cached_input_tokens`). `context_tokens` is the input and cache tokens of Claude's newest assistant line, and for Codex the `input_tokens` of `last_token_usage`.

The row, in the field list of `protocol.SessionRow`:

- **Identity:** `lane_id` (null until assigned), `generation`, `provider`, `kind`, `launch_id` (managed), `pid`, `process_started_at`, `client_pid` (a Codex TUI attached to the shared daemon), `provider_session_id`, `project_id`, and optional `replaces_process` (the previous owner key of a verified managed handoff).
- **Place:** `cwd`, `branch`, `tmux_socket`, `tmux_console`, `tmux_target`, `terminal_kind`, `tty`. The project comes from `cwd`, resolved as `metrics.md` describes.
- **Description:** `title` (Claude `name`, or Codex `thread_name`; the console keeps the launch's name for a managed Codex session and ignores this title for it), `model`, `effort`, `cli_version`, `entrypoint` (Claude `entrypoint`, or Codex `originator`).
- **Progress:** `state`, `state_reason`, `state_source`, `state_at`, `started_at`, `last_activity_at`, `subagents`, and the token and context counters in `usage.session`.
- **Health:** `warnings`, an array that contains any of `untested_version`, `format_drift`, `registry_invalid`, `unknown_status`, `state_unknown`, `no_registry`, `tmux_mismatch`, `orphan_lane`, and `context_unknown` (a session that lived 60 seconds with no context use).
- **Messaging:** for Claude, the object `messaging` with `socket_path`, `peer_protocol` (a number), `peer_features` and, when the registry file has the key `crossSessionInbound`, `cross_session_inbound` (`allow`, `hold` or `refuse`: the setting that [messaging.md](./messaging.md#claude-code) reads; none of the captured registries has it), sent in the row and stored as the session's `messaging` column; for Codex, the thread ID is enough for `codex queue`, and the row says `queue_capable`.

**Times.** Every time field `atcd` reports to the console (`process_started_at`, `last_activity_at`, `state_at`, `started_at`, `resets_at`, and the rest) is UTC epoch milliseconds, as in `worker-protocol.md` and `data-model.md`. The files `atcd` reads keep their native formats, and `atcd` converts them: the registry's `startedAt` is already epoch milliseconds, `procStart` and `ps` start times are parsed from `lstart` format, rollout and transcript `timestamp` values are RFC 3339 strings, and rate-limit `resets_at` values are epoch seconds.

`atcd` never reports message or prompt text, tool arguments or output, `last_agent_message`, `base_instructions`, account or user IDs, email addresses, `bridgeSessionId`, or anything from `*.key` or `auth.json` files.

## Test fixtures

Parsers, the merge and the engine are tested against real samples captured on macOS and on Linux for each CLI version, after redaction, and against synthetic cases built by editing copies of those samples.

- **Capture.** `atcd fixtures capture --provider <claude|codex> --case <name> --out testdata/fixtures/<provider>/<version>/<os>/<case>/` with `--pid <pid>` for Claude, or `--thread <thread id>` for Codex and, for a TUI attached to the shared daemon, `--client-pid <pid>`. It copies the registry file, the last 2,000 lines of the transcript or rollout (a rollout keeps its first line, the `session_meta`, as well), the matching session index lines, and the text of the process table, the tmux panes and the working directory of the processes involved. The owner runs it on each machine; nothing captures remotely. `ATC_FIXTURE_KEY` (hex) keeps fake IDs consistent across the cases of one session, and `ATC_FIXTURE_SHIFT_DAYS` changes the shift. The tool runs the redaction check on its own output and fails when it finds a problem. It never opens a `*.key` file, `auth.json` or a history file. It replaced the interim `spikes/s2/capture.py` (Python), which was removed.
- **Redaction by allowlist.** Only allowlisted keys keep their values: record and block `type` fields, `status`, `kind`, `entrypoint`, `pidDomain`, `nameSource`, `version`, `cli_version`, `source`, `originator`, model names, `effort`, `stop_reason`, `role`, `waitingFor`, `peerFeatures`, `subtype`, `approval_policy`, `sandbox_policy`, `plan_type`, all numbers, and all usage and rate-limit fields (short identifier strings only). Every other string becomes `"<redacted>"`, and content arrays keep one object per block with only its `type`. IDs become deterministic fake UUIDs from an HMAC whose random key is discarded after the capture, so joins across files still work. The home directory becomes `/home/user`, and other path components become `p1`, `p2`, and so on (in fact a short token of their own). Timestamps shift by one constant, so intervals stay intact; the seconds of `started_at` and `completed_at` in a rollout shift with them. A tmux socket keeps its name when it is `default`, `codeatc`, `lab-console` or `lab-console-pilot`, because the rules depend on them; any other name is a token. A managed session's name (`atc-<lane>`, or `atc-<handle>`, whose handle becomes a token) and its `@lab_*` options keep their shape with fake ULIDs, and a terminal's `term-<id>` keeps its shape with a fake ULID. A process name in an ancestor chain stays only when it names a shell, terminal, multiplexer, IDE or agent.
- **Redaction check.** `TestFixturesAreRedacted` runs in `make test`. It fails on a fixture that contains the real home path or an email address, on a key named `text`, `content`, `prompt`, `arguments`, `output`, `last_agent_message`, or `base_instructions` with a value other than a placeholder, and on any file name that ends in `.key`. A value under such a key may be a structure when every string in it is the placeholder, a fake ID, a redacted path, or the value of an allowlisted key such as `type` or `model`. The same check runs at the end of every capture.
- **Files of a case.** `case.json`; `registry.json`, `transcript.jsonl` and `subagents/*.jsonl` (Claude); `rollout.jsonl`, `rollouts/*.jsonl` for more threads, and `session_index.jsonl` (Codex); `ps.txt`, `tmux-list-panes.txt` and `cwd.txt`; `expected.json`. `ps.txt` has one process per line with tab-separated columns pid, ppid, start (an `lstart` in UTC), tty, comm, flags (space-separated, values dropped) and the start key (the clock ticks of `/proc/<pid>/stat` on Linux). `tmux-list-panes.txt` starts with the header `socket`, `pane_pid`, `session_name`, `window_id`, `pane_id`, `pane_tty`, `@lab_lane` and optionally `@lab_launch` and `@lab_generation`. `cwd.txt` has `pid<TAB>cwd` lines for Codex TUIs. `case.json` names the provider, the case, the OS and a note, and for Codex the lock holders (`lock_holder_pids`, or `locks`: `{rollout, holders}` for a case with several threads) and the running CLI version. A synthetic case adds `synthetic: true` and `derived_from`; a case may set `steps_seconds` (the clock offsets of its cycles, default 0 and 31), `now` (the first cycle's clock, for a case whose files carry no time) and `invalid_registry` (what a registry file that is meant to be rejected would have said). The spike S2 captures were normalized once: darwin `ps.txt` start times, which were printed in local time, converted to UTC, the `--no-daemon` flag added to the lock holder of each Codex case, and the registry's `procStart` added as the start key of each Linux Claude case, because `ps.txt` had no clock ticks. `case.json` says so in `normalized`.
- **Cases.** The captured cases are Claude Code 2.1.332 on macOS (idle, working-tool, waiting-permission, after-clear, subagent), Claude Code 2.1.346 on Linux (idle, working-tool, waiting-permission, after-clear), Codex 0.177.3 on macOS (no-daemon-idle, waiting-approval, queued-while-busy), and Codex 0.172.0 on Linux (no-daemon-idle, waiting-approval). The synthetic cases are, for Claude Code on both OSes, `plain-terminal`, `stale-registry`, `pid-reuse` and `pid-reuse-other-process`, on Linux `subagent`, and on macOS `no-registry`, `registry-invalid`, `unknown-status`, `format-drift`, `untested-version`, `tmux-mismatch`, `managed` and `observed-on-console-socket`; for Codex on both OSes `daemon-one-candidate`, `daemon-two-candidates`, `subagent-thread`, `dormant-daemon-thread`, `compacted-thread`, `window-plus-plan` (300- and 10,080-minute windows) and `window-weekly-only` (a 10,080-minute window in the secondary slot), and on macOS `daemon-no-candidate`, `daemon-idle-thread`, `untested-version` and `waiting-request`. A synthetic case marks what it was derived from, and its files are copies of captured ones with the edits that make the case.
- **Golden output.** Each case has `expected.json`: for each cycle of the case, the events `atcd` emitted, without the journal's `seq` and `id`. The cycles of a case run at the clock offsets of `steps_seconds`; between cycles a fake console answers each row that has no lane with a lane assignment, as the heartbeat does. `go test ./internal/discovery/...` compares the output exactly; `-update` rewrites the goldens, and the diff is read before it is committed. `tested_versions.go` lists one entry per captured set, and a test keeps it and the fixture tree in step.

What the fixtures do not yet cover: the daemon cases are synthetic, because the shared daemon on the macOS capture machine was a stale 0.174.0 that other sessions used; a real capture with `--client-pid` should replace them once the daemon is updated. Codex 0.174.0, which ran there, has no fixture, so a session on it carries `untested_version`. A plain-terminal session was not captured on either machine. Spike S2 is done when every required case exists as a capture for Claude Code 2.1.33x and for Codex 0.174.0 and 0.177.x, on both macOS and Linux, and the tests pass.

## Open questions

These questions remain open. Spike S2, the owner, or the owner of `data-model.md` settles each one.

- When does Claude Code write `input needed`, and does a question or a plan approval of the main conversation use it? It is in the 2.1.346 binary but was not seen in a run. And does a permission prompt of a background agent, which rule 2 reads as `working`, need the owner after all? The December 13 case looked like one to the registry, and not to the owner.
- How can `atcd` see a Codex approval prompt, since the rollout doesn't record it? Candidates: the app-server's thread state, or the tmux pane's text.
- Can `atcd` bind a daemon-mode Codex TUI to its thread through the app-server, for example with a loaded-threads request on `~/.codex/app-server-control/app-server-control.sock`, instead of by working directory? Unverified: that such a request exists.
- Does the way Codex and Claude Code are installed on a Linux machine (mise, npm, a package manager) change what discovery sees, and are `pidDomain` and the tmux socket directory the same on Linux distributions other than the one checked?
- A daemon thread that runs with no client is keyed by the daemon's process key and the thread ID, but `data-model.md` makes `(machine_id, pid, process_started_at)` unique among live sessions, so a daemon can hold one such session at a time, and a lane assignment (which names a process key) cannot tell its threads apart. The engine gives the assignment to the first such session without a lane.

The store rechecks `state_at` under the session row lock. A stale report cannot replace a newer state, including snapshots racing with event uploads. Equal timestamps retain the existing state except for the initial pending-to-starting transition.
