# Terminal

This spec defines how `atcd` launches, attaches to and stops Claude Code and Codex sessions in tmux, how it opens machine terminals (the owner's own shells), how sessions are named by their handles, and how your browser reaches those terminals through `atc-tower`. Managed sessions run on a private tmux server (`-L codeatc`) that `atcd` owns and that outlives `atcd`; observed sessions stay on your own tmux servers, which `atcd` only reads, plus attach and confirmed input. Every terminal byte travels browser to console to `atcd` over WebSockets that `atcd` opens on demand, so the console never connects to a machine. The tmux adapter, the terminal port and the pane API shapes are copied from RopeShift at commit `a830cb4`.

The code is in three places. `internal/daemon/terminal` is `atcd`'s side: a `daemon.DesiredHandler` (and `daemon.Binder`, which hands it the daemon's journal, event queue and relay dialer before the link opens) that launches, stops, renames, relays, cleans worktrees, and opens and closes machine terminals. `internal/console/terminal` is the console's side: a `console.Module` with the attach and pane routes, the relay registry, the owner's launch, stop, rename and worktree routes, and the machine terminals' routes. `internal/tmux` is the adapter. The managed socket's name is a setting of the handler (`terminal.Config.SocketName`, `atc-tower` by default), so tests run on a disposable server and never touch the real one.

## Launch effort

`effort` is an optional launch setting beside `model`. Empty selects the CLI's default. Claude Code takes `low`, `medium`, `high`, `xhigh`, `max` (`claude --help`); atcd passes `--effort <value>`. The Codex UI offers `low`, `medium`, `high`, `xhigh`, `max`, `ultra`, a snapshot of the values advertised in the installed CLI's model cache (`supported_reasoning_levels`, Codex 0.172.0). The console accepts Codex effort matching `^[a-z][a-z0-9_-]{0,31}$`, as its generated app-server JSON schema defines ReasoningEffort as a nonempty string; support varies by model. atcd passes `-c model_reasoning_effort="<value>"` (a TOML string). An unsupported Claude value is `400 invalid`, naming its accepted values. `model_reasoning_effort` is refused in `codex_config`: use `effort` instead.

Every launch entry point accepts effort, including `POST /v1/sessions/{lane_id}/resume-here`: the owner route, coordinator start, role start, schedule launch, `atc_launch`, and `atc launch --effort`. The launch item and stored launch spec carry it; launch events record it. Relaunch and coordinator restart keep the last generation's model and effort unless explicitly replaced, including an empty value to restore the CLI's default. A nonempty effort requires the machine's `launch_effort` manifest feature; otherwise the console refuses `409 launch_effort_unsupported`, naming the machine. Empty effort remains compatible with older daemons.


## Sources and deliberate differences

Code copied from these RopeShift files keeps a header comment `Copied from RopeShift <path> at a830cb4.` The adapter is `internal/tmux`: the `Console`, which has full control of `tmux -L codeatc`, and the `Observer`, which refuses every command outside the table below with `ErrForbidden`. The pane API shapes and the key grammar are in `internal/protocol` (`pane.go`, `panekeys.go`).

| Part | Mirrors | Deliberate difference |
|---|---|---|
| tmux adapter | `internal/adapters/tmux/tmux.go` | Adds options for human attach (history, mouse, window size); adds a second, restricted adapter for every other socket |
| Terminal port | `internal/ports/terminal.go` | Same methods; `Attach` takes a PTY from the relay instead of the local console |
| Pane API | `internal/api/pane.go`, `internal/api/server/pane.go` | Same routes, shapes, limits and key grammar; screens come from `atcd` over a `pane` relay instead of an in-process terminal |
| Session start | RopeShift's Claude driver | No screen scraping, receipt socket or read-allowlist hooks; Claude's session ID is set with the documented `--session-id` flag |

## tmux sockets

`atcd` treats the console's own tmux server and every other tmux server differently. `atcd` runs with `TMUX_TMPDIR` unset, so its socket directory is `/tmp/tmux-<uid>/`, the same one your shells and the [session discovery](./session-discovery.md#tmux-sockets) enumeration use.

| Server | Socket | Holds | `atcd` may run |
|---|---|---|---|
| Console | `tmux -L codeatc`, that is `/tmp/tmux-<uid>/codeatc` | Managed sessions | Every tmux command |
| Every other server (the `default` socket and any other socket in the directory) | Its full path, passed with `-S` | Sessions you start by hand, observed read-only except for attach and confirmed input | `list-sessions`, `list-panes`, `list-clients`, `display-message`, `capture-pane`, `attach-session`, and `send-keys` for confirmed input |

Until v1.0.0 a second console server may run: `tmux -L lab-console`, which holds the managed sessions a `labd` launched before the rename. `atcd` treats it as the console's server for every session in it and never starts it or makes a session there ([deployment.md](./deployment.md#old-tmux-socket)).

The demo alone gives the terminal handler a `TMUX_TMPDIR` of its own (`terminal.Config.TmuxTmpDir`), so that each of its invented machines' servers is `<demo dir>/tmux/tmux-<uid>/atc-demo-<machine>` ([demo.md](./demo.md#isolation)); `atcd` itself always runs with it unset.

On any server other than the console's, `atcd` never runs `start-server`, `new-session`, `kill-*`, `set-option`, `load-buffer` or `paste-buffer`.

Every call on the console server follows RopeShift's `invoke`: `tmux -u -f /dev/null -L codeatc ...`, a 10-second limit per call, and "can't find", "no server running", "error connecting" with the reason "No such file or directory", "server exited" and "no current target" read as not found. "error connecting" with any other reason, and a call past its limit, is a read that did not finish: it ends no session. `-f /dev/null` keeps your `~/.tmux.conf` out, so managed sessions behave the same on every machine. `atcd`'s own tmux clients run with the base environment of [Environment](#environment) (steps 1 to 3, without `SSH_AUTH_SOCK`, which each launch sets itself), so the server it starts has that environment and not the service manager's.

macOS's periodic cleanup of `/tmp` can delete an idle tmux socket. If the socket file (`/tmp/tmux-<uid>/codeatc`) is missing while a `tmux` server process for `codeatc` still runs, `atcd` sends that process `SIGUSR1`, which makes tmux recreate its socket, before it reports any managed session as gone. Verified against tmux 3.8 on macOS by a test that deletes the socket of a running server: `SIGUSR1` brings it back with the sessions in it. `atcd` finds the server in `ps -axo pid=,ppid=,uid=,command=`: a process of its user whose command line is `tmux: server (<socket path>)` (what tmux sets as its process title where it can) or a tmux started with `-L codeatc` (what macOS shows), and that has a child process. A server holds the processes of its panes, and a tmux client with the same command line holds none, which matters because `SIGUSR1` ends a client. `atcd` tries the recovery when a call on the console server answers "not found" before it acts on that answer (a launch looking at its lane, an attach, the upkeep below) and before an attach starts.

The console server is configured in the same call that creates each session, as RopeShift's `Open` does:

```text
start-server ;
set-option -g status off ;
set-option -g history-limit 50000 ;
set-option -g mouse on ;
set-option -g default-terminal screen-256color ;
set-option -g window-size latest ;
set-option -wg remain-on-exit on ;
set-option -gq remain-on-exit-format "" ;
new-session -d -P -F '#{pane_pid}' -s <name> -n <provider> -x 200 -y 50 -c <cwd> -- <command...> ;
set-option -t =<name>: @lab_lane <lane_id> ;
set-option -t =<name>: @lab_launch <launch_id> ;
set-option -t =<name>: @lab_generation <generation>
```

`remain-on-exit on` keeps a dead pane readable, so a CLI that exits at once still leaves its exit status and last screen. tmux 3.8 prints a "Pane is dead" line over a dead pane, which scrolls the process's last output out of view, so `remain-on-exit-format` is set empty to leave the last screen as it was; `-q` makes an older tmux, which has no such option, ignore the line. The exit status is read with `list-panes -F '#{pane_dead_status}'`, and `Console.Tail` reads the last lines of text of a pane, scrollback included, for a launch failure's `screen_tail`.

tmux's command line reads an argument that ends in a semicolon as the end of a command, and the session options follow the command in the same call, so the adapter writes an argument that ends in `;` as `\;`, which tmux reads back as the literal semicolon. The target of a session option is `=<name>:` (with the colon): without it tmux reads `=<name>` as a pane target and answers "no such session". `screen-256color` is chosen because macOS 12 ships no `tmux-256color` terminfo entry.

### Keep the server alive across `atcd` restarts

The tmux server forks from `atcd`, so the service manager must not kill it when `atcd` stops.

- Linux systemd user unit: `KillMode=process`, `Restart=always`, `RestartSec=5`. systemd's default `KillMode=control-group` kills every process in the unit's cgroup, including a tmux server that `atcd` forked, whatever its parent is now. On Linux, lingering must be on for the owner's user (`loginctl enable-linger`), or the user manager stops at logout.
- macOS LaunchAgent: `AbandonProcessGroup` set to `true`, `KeepAlive` set to `true`. Spike S4 showed that the tmux server survives launchd restarts and unloads even without `AbandonProcessGroup`, because it daemonizes into its own process group; the setting stays as a guard for child processes ([deployment.md](./deployment.md#service-units)).

Without these settings, an `atcd` upgrade ends every managed session.

## Session handles

Every session has a handle: a short name, unique among live and ended sessions, that the owner can change. The lane ID stays the primary key; the handle is how a person names a session in the UI, in URLs, in `atc` and in message addresses ([proposal 0002](../proposals/0002-schedules-handles-terminals.md#session-handles)).

| Rule | Value |
|---|---|
| Characters | Lowercase ASCII letters, digits and `-`, starting and ending with a letter or digit, 1 to 64 characters (`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`, checked in Go). 64 is the cap of a session's name (`protocol.MaxSessionName`), because a launch with no name takes its handle as its name |
| Refused | `owner`, and any 26-character string that is a ULID in either case |
| Default | `<prefix>-<role>-<n>`: the project's slug, or the machine's name for a session with no project; the role (`worker`, `coordinator`, `driven`); and the next value of the counter of `<prefix>-<role>` in `handle_counters`, from 1. When the whole would pass 64 characters, the prefix is cut (and a hyphen it ends in trimmed) so that it fits; the counter stays keyed by the whole prefix |
| From a given name | A launch's `name`, or the handle of a managed lane whose process the console adopts after it ended the lane ([worker-protocol.md](./worker-protocol.md#heartbeat)), lowercased, each run of other characters replaced by one `-`, hyphens trimmed from both ends, cut to 64 characters (and trimmed again); an empty result, `owner` or a ULID takes the default |
| Taken | A handle derived at a launch or a discovery that any session holds gets the smallest free suffix `-2`, `-3`, ... (the part before the suffix cut so the whole fits 64 characters). A default whose `n` is taken takes the counter's next value, at most 100 times, then the lane's last 6 characters in lowercase as `n` |
| Assigned | Once, in the transaction that creates the session's row (a launch, or the first lane an observed session gets). A relaunch, an adoption, a release and a change of project keep it |
| Freed | Only when retention deletes the session's row, or the owner renames the session to another handle. The console never moves a handle from one session to another by itself |

A launch that gives no `name` gets its handle as its name ([Session names](#session-names)).

**Renaming.** `POST /v1/sessions/{lane_id}/rename` with `handle` sets it for a live or an ended session ([console-api.md](./console-api.md#launch-stop-and-worktrees)); a handle another session holds is `409 handle_taken`, one that breaks the rules `400 invalid`. The console writes `session.handle_changed` (`from`, `to`) with the owner as actor, in the transaction that changes the row, and raises the machine's revision when the session is a live managed one.

**Resolving.** Every owner route with `{lane_id}` in its path, every machine route that names a lane (`stops`, `commands`, `screen`, `answers`), `atc` and the MCP tools take a handle where they take a lane ID: a value that is a valid ULID is a lane ID, anything else a handle (`handle:<h>` and `lane:<id>` are accepted too, where `atc` accepts `lane:<id>` today). An unknown handle is `404 not_found`. A coordinator's `atc command --when-idle` resolves the handle when it queues the command: the pending command, its desired-state item and its events name the lane (`pending_commands` is keyed by `lane_id`, and a session event's subject is its lane), so a rename while the command waits changes nothing. The answers of `atc_command`, queued or typed at once, add the worker's `handle`.

## Session naming

A managed session's tmux session is named `atc-<handle>`, and carries the session options `@lab_lane` (the lane ID), `@lab_launch` (the launch ID) and `@lab_generation`. The options make a managed session recognizable after any restart, as session discovery requires; the name is only for people. The launch item names the session (`tmux_session`), and `atcd` uses it unless another tmux session of another lane holds it (an ended lane's dead pane, kept 10 minutes), when it uses `atc-<handle>-<the lane's last 6 characters in lowercase>`. The single window is named after the provider (`claude` or `codex`).

`atcd` finds a managed lane's tmux session by its `@lab_lane` option, from `list-panes -a` on the console's socket, whenever it acts on one: the launch's duplicate check, a stop, an attach or pane relay, the upkeep, a rename, typing a pending command ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Commands when idle"), and message delivery by typing into the pane ([messaging.md](./messaging.md#claude-code), route 3, which today takes the target from discovery's row and from A2 takes the pane of the session whose `@lab_lane` is the lane, so a message right after a rename still reaches it). It never computes a name from the lane, and never trusts the session part of a `tmux_target` that may predate a rename.

**Renames.** Desired state carries a `tmux_renames` item ([worker-protocol.md](./worker-protocol.md#desired-state)) for each live managed session on the console's socket whose tmux session (the part of `tmux_target` before `:`) is neither `atc-<handle>` nor the fallback `atc-<handle>-<the lane's last 6 characters in lowercase>`, so a rename that had to take the fallback clears its item too. `atcd` finds the lane's session by `@lab_lane` and runs `rename-session` on it, addressed by its tmux session ID (`$<n>`, which a rename does not change), with the fallback name above when the name is held. The item's `requested_at` is when the session's handle was last set (`sessions.handle_set_at`, which only grows), so each rename the owner makes is a new request: `atcd` applies each item once per lane and `requested_at` (`rename:<lane>:<requested_at>` in its journal), and only the newest snapshot's request for a lane, so a handle renamed back and forth (a, then b, then a, then b) ends with the newest name. A lane it does not find, or one already named so, is done. Clients attached to the session stay attached, and discovery's next `list-panes` reports the new `tmux_target`, which takes the item out of the next snapshot.

**From `atc-<lane>`.** Sessions launched before handles are named `atc-<lane_id in lowercase>`. After the upgrade their names differ from `atc-<handle>`, so the rename item renames each, while it runs, the first time an upgraded `atcd` reads desired state. An `atcd` not yet upgraded ignores the item and keeps working.

Every session row carries `tmux_socket` (the full socket path, on any socket), `tmux_console` (true only for the console's own socket) and `tmux_target` (`<session>:<window_id>.<pane_id>`, such as `atc-codeatc-worker-3:@1.%1`), read from `list-panes -a`. `atcd` matches a provider process to a pane by walking the process's ancestors until one equals a `pane_pid`. An agent that another session started in its pane (the walk passes that session's process first) is reported in no pane, so nothing types into the parent's pane for it ([session-discovery.md](./session-discovery.md#merge-algorithm)).

## Launch flow

A launch arrives as an item in desired state (see the [worker protocol](./worker-protocol.md#desired-state)). `atcd` handles it in these steps, and stops at the first failure with `session.launch_failed`.

1. Skip the item if the journal already records an outcome for its `launch_id`. If `expires_at` has passed, fail with `launch_expired`.
2. If a tmux session with `@lab_lane` equal to the lane already exists on the console server, read its `@lab_launch`. When it equals this `launch_id`, read its pane and report `session.launch_started` with that PID; this covers an `atcd` crash between creating the session and reporting it. When it differs and the pane is dead (a previous generation), kill that session and continue. When it differs and the pane is alive, fail with `lane_busy`.
3. Preflight: tmux on `PATH` (else `tmux_missing`), the provider CLI on `PATH` (else `cli_missing`), the sign-in check below (else `not_logged_in`), each of the launch's `add_dirs` resolved and checked ([Launch options](#launch-options); else `add_dir_missing` or `add_dir_refused`), each of its folders' paths and its working folder's resolved and checked by the folder path rules ([folders.md](./folders.md#paths); the same two codes), and for a resume launch, no live session in discovery's current snapshot with the launch's provider and `resume_provider_session_id` (else `conversation_in_use`, naming that session's lane; [Resuming a conversation](#resuming-a-conversation)).
4. Prepare the directory: the checkout of the launch's repository for `mode: "checkout"`, or a worktree of it for `mode: "worktree"` (see [Worktrees](#worktrees)). A project spans several repositories ([data-model.md](./data-model.md#projects)); the launch item's `project` names the one the launch runs in, with its URL, checkout path and default branch ([worker-protocol.md](./worker-protocol.md#desired-state)), and a launch that names none takes the project's home repository.
5. Build the environment and command (below), and create the tmux session.
6. Tell session discovery the launch (`Engine.NoteLaunch`: the lane and generation, the process, and for Claude the session ID). For a Codex launch with the message notice hook, watch the start for "Hooks need review" (see [Launch command](#launch-command), "Hook review at the start"). Then record `session.launch_started` with `pid`, `process_started_at`, `tmux_socket`, `tmux_console`, `tmux_target`, `cwd`, `worktree_path`, `branch` and `cli_version`. Discovery can see the process before the console has applied that event, and before it has read the pane (it lists panes every 5 seconds); the noted launch gives the process its managed lane, so the session is never reported under an observed lane, and the console ends the observed duplicate it may have recorded meanwhile ([worker-protocol.md](./worker-protocol.md#event-upload)).
7. Bind the provider session ID (see [Capture the provider session ID](#capture-the-provider-session-id)).
8. Read the pane at 2, 5, 15 and 30 seconds. If it is dead, fail with `exited_at_start` (see [Failure cases](#failure-cases)). A CLI that dies before step 6 can read the pane (the process is gone by the time `atcd` asks) is reported as `session.launch_failed` with `exited_at_start` alone, with no `launch_started` before it.

`atcd` handles at most 2 launches at a time per machine, and one Codex launch at a time per working directory until its session ID is bound or 120 seconds pass. It applies a launch only while the desired state says `accept_launches`, or when the item carries `owner_override` (see [Owner override](#owner-override)); the item stays pending otherwise, until it is accepted or expires.

Every outcome of an item is recorded in the journal (`launch:<launch_id>`), so a repeat of the same snapshot starts nothing twice. `atcd` also keeps `launches.json` in its state directory (mode `0600`, no secret in it): for each managed session it launched, the lane, launch and process, the directory, and the worktree it made. The upkeep uses it: after an `atcd` restart it finds the panes of its sessions, and when the console's tmux server is gone (the machine rebooted) every live lane in it ends with `process_gone`, reported as a `session.ended` row. An entry leaves when its session is closed and its worktree is removed or none.

Sign-in check: Claude runs `claude auth status`, and Codex runs `codex login status`, each with a 10-second limit. Exit status 0 is `signed_in`, any other status is `signed_out`, and a missing subcommand or a timeout is `unknown`. Only `signed_out` blocks the launch. Unverified: both subcommands exist and use these exit statuses on the pinned CLI versions; spike S2 confirms them.

A tmux session is created only after the checks, so a launch that fails them leaves nothing behind.

### Environment

`atcd` builds each launch's environment explicitly, because it runs from a service manager without your login shell.

1. Base variables copied from `atcd`'s own environment when set: `HOME`, `USER`, `LOGNAME`, `SHELL`, `TMPDIR`, `XDG_RUNTIME_DIR`, `LC_ALL`. `LANG` defaults to `en_US.UTF-8`.
2. `SSH_AUTH_SOCK`: on macOS, the value of `launchctl getenv SSH_AUTH_SOCK` read at each launch, because it changes after a graphical session restarts; on Linux, `atcd`'s own value when set.
3. `PATH`: `$HOME/.local/share/mise/shims:$HOME/.local/bin:/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin` on macOS, and the same without the two `/opt/homebrew` entries on Linux.
4. `~/.config/atcd/env`, if present: one `KEY=VALUE` per line, `#` comments allowed. `atcd` refuses the file, and fails launches with `spawn_failed`, when its mode lets the group or others read it. A value is everything after the first `=`, kept as it is (no quotes are removed), and a line that is no `KEY=VALUE` fails the launch without being echoed, because it may be a secret that lost its name. This is how secrets that your interactive shell loads reach managed sessions.
5. The launch's own variables: `ATC_LANE_ID`, `ATC_HANDLE`, `ATC_GENERATION`, `ATC_LAUNCH_ID`, `ATC_ROLE`, `ATC_PROJECT` (slug), `ATC_MACHINE`, and, when set, `ATC_ISSUE` (the launch's `issue_ref`) and `ATC_COORDINATOR_LANE_ID`. A launch without an issue adds neither issue variable. Until v1.0.0 each of these is also set under its old `LAB_*` name ([deployment.md](./deployment.md#old-environment-names)), for scripts written before the rename. Until v0.3.0 a launch with an issue also gets `LAB_BEADS_ISSUE` with the same value, whatever the project's tracker, so that scripts written for earlier releases keep working ([worker-protocol.md](./worker-protocol.md#issue-references-across-versions)).

6. `BEADS_ACTOR=<handle>`, from release A5, when the launch item's `tracker_kind` is `beads`, so that a Beads claim names the session that made it ([work.md](./work.md#beads)). The console sets `tracker_kind` on a launch item from the project's tracker.

Later steps override earlier ones. `atcd` sets no other tracker or memory variable (no Beads database, no Engram project); both come from the checkout's own configuration and the owner's environment.

A launch sets no telemetry variables. The CLIs send telemetry to `atcd`'s loopback receiver through their own settings ([metrics](./metrics.md#native-telemetry-settings)), and `atcd` labels it by joining the provider session ID against the session's lane ([metrics](./metrics.md#joining-sessions)).

### Launch command

The tmux pane runs the command directly, with no shell, as RopeShift's `PaneSpec` requires. The command is `/usr/bin/env` followed by every variable as `KEY=VALUE`, then the CLI's absolute path, then its arguments. `env` replaces itself with the CLI, so the pane's PID is the CLI's process.

Claude Code:

```text
/usr/bin/env K=V ... /home/user/.local/share/mise/shims/claude \
  [--add-dir <path> <path>...] --session-id <uuid> --name <name> --remote-control <name> \
  [--model <model>] [--permission-mode <mode>] [--resume <id>] [<prompt>]
```

`<name>` is the name the launch gives, else the session's handle ([Session handles](#session-handles)), such as `codeatc-worker-12`. (Before handles, the default was `<project-slug>-<role>-<issue_ref>`, or the lane's last 6 characters without an issue; a relaunch of such a lane keeps its name.) A given name is the launch's `name` (the owner's launch form and `POST /v1/launches`, a coordinator's `atc_launch`): 1 to 64 characters, no control character, and not starting with `-`; the console trims it and refuses a bad one with `400 invalid`. Every Claude Code launch, new or resumed, passes the same name to `--name` (the name Claude Code shows) and to `--remote-control` (Remote Control is on, under that name), so a session appears in Remote Control under the name the owner sees. A relaunch repeats the name of the launch it repeats. Codex has no name flag, so its command line has no name, but the name is the session's title all the same: the console stores it when it accepts the launch and a managed Codex session keeps it, whatever title discovery reports for the thread (see Session names). `--session-id`, `--name` and `--remote-control` are documented Claude Code flags (`claude --help`, 2.1.332).

### Session names

Every launch has a name: the one the launch gives (the owner's form, `atc_launch`'s `name`, the coordinator start's `name`, a schedule's `name`), else the handle, which the console computes and sends in the launch item, so `atcd` and the console agree on it. The console stores it as the session's title when it accepts the launch, so the session lists show it before the CLI starts; discovery then reports the name Claude Code shows. A managed Codex session never takes discovery's title, which is the thread name Codex makes up: its title stays the launch's name, or the one the owner renamed it to, so a `name:` address and the sender name of its messages are the launch's name. A relaunch keeps the name, or the one the session was renamed to.

`POST /v1/sessions/{lane_id}/rename` with `{"name"}` (the owner) and `atc_command` `/rename <name>` (a coordinator, for its workers) rename a live session. The name and the handle are separate: renaming one leaves the other, and the owner's route takes `name`, `handle` or both ([Session handles](#session-handles)). In a Claude Code session in a tmux pane the console types `/rename <name>`, which Claude Code runs at once, even during a turn, and which renames the session in Claude Code and Remote Control; a session that shows a dialog (starting, or at a permission prompt) is refused with `busy`. A Codex session has no `/rename` the console types: the owner's rename changes its console title only, and `atc_command` refuses it. The title changes at once in both cases.

A resume launch passes `--resume <id>` and no `--session-id`: `claude --help` says a resumed session keeps its ID unless `--fork-session` is given, and Claude Code takes `--session-id` together with `--resume` only with `--fork-session`, which would give the lane a new ID. The resumed ID is bound with method `flag`. A prompt that starts with `-` follows `--`.

Codex:

```text
/usr/bin/env K=V ... /home/user/.local/share/mise/shims/codex --no-daemon \
  [--add-dir <path>]... [-c <key>=<value>]... \
  [-m <model>] [--full-auto | --dangerously-bypass-approvals-and-sandbox] \
  -c 'projects={"<dir>"={trust_level="trusted"}}' \
  [-c 'hooks={PostToolUse=[{hooks=[{type="command",command="'\''<atc>'\'' inbox --codex-hook",timeout=5}]}],state={"/<session-flags>/config.toml:post_tool_use:0:0"={trusted_hash="sha256:<hash>"}}}'] \
  [<prompt>]
codex --no-daemon [--add-dir <path>]... [-c <key>=<value>]... \
  [-m <model>] [<permission flags>] -c 'projects={"<dir>"={trust_level="trusted"}}' \
  [<the notice hook's -c>] resume <id> [<prompt>]     (for a resume launch)
```

The `-c` argument trusts the pane's working directory (`<dir>` with symbolic links resolved) for this one process, so Codex does not stop at "Trust this folder?"; nothing is written to `config.toml`. Verified with Codex 0.179.0 in a scratch repository and in a worktree of one: no prompt, where the same launch without the argument stops at it. The inline table is the form that works: the dotted key `-c 'projects."<dir>".trust_level="trusted"'` did not suppress the prompt, and neither `--dangerously-bypass-approvals-and-sandbox` nor `--sandbox`/`--ask-for-approval` skips the prompt. `atcd` leaves the argument out when `<dir>` holds a control character, and the prompt shows as before.

Only the working directory is trusted. The directories of a launch's `add_dirs` ([Launch options](#launch-options)) get no trust argument: Codex asks about the working directory only, and the argument exists to skip that one question. Trust is more than the question (Codex reads a trusted project's own `.codex/config.toml`), so a launch gets no wider trust than its working directory needs. `projects` stays a refused key of `codex_config`, so no launch can trust another directory; `atcd`'s own argument is not a `codex_config` key and passes no allowlist. Unverified: that Codex 0.179.0 asks nothing about an `--add-dir` directory; the release check of launch options confirms it.

The last `-c` argument, after the folder trust, is the message notice hook ([messaging.md](./messaging.md#waiting-messages)): Codex runs `<atc> inbox --codex-hook` after every tool call, and the hook prints a notice into the turn when an atc message waits for the session. Codex runs a hook from a user or `-c` layer only once it is trusted, and keeps the trust in `hooks.state."<key>".trusted_hash`; it reads that table from the `-c` layer too, so the argument installs the hook and trusts exactly that hook, for this one process, with nothing written to `~/.codex`. `--dangerously-bypass-hook-trust` would also do it, but it trusts every hook of the user and of the repository as well, so `atcd` does not pass it.

- `<atc>` is the `atc` that `atcd` finds as it finds the provider CLIs ([worker-protocol.md](./worker-protocol.md#heartbeat)), normally the mise shim, which stays the same path across upgrades. It is single-quoted for the shell Codex runs the hook with. `atcd` leaves the argument out when it finds no `atc`, or when the path holds a `'`, a control character, U+2028 or U+2029.
- `<key>` is `/<session-flags>/config.toml:post_tool_use:0:0`: the synthetic path Codex gives the `-c` layer, the event, and the indexes of the group and the handler. `atcd`'s argument holds the layer's only `PostToolUse` hook: hooks are a refused group of `codex_config` ([Launch options](#launch-options)), so no launch adds another.
- `<hash>` is SHA-256 of the hook's normalized identity as JSON with sorted keys, no spaces and no HTML escaping: `{"event_name":"post_tool_use","hooks":[{"async":false,"command":"<command>","timeout":5,"type":"command"}]}`. Codex computes it in `hooks/src/engine/discovery.rs` (`hook_hash`) and `config/src/fingerprint.rs` (`version_for_toml`); the identity, the key and the `-c` layer's trust are the same in the sources of 0.172.0, 0.177.0, 0.179.0 and 0.180.0-alpha.22, where the fields added since are left out when unset.
- A hook Codex does not take as trusted stops the start at "Hooks need review", as the folder prompt would. `atcd` therefore passes the argument only to a Codex whose version (`codex --version`) is 0.172.0 or later, and to none whose version it cannot read. A later release that hashes hooks differently would still raise the dialog, so `atcd` watches the start for it (below).

**Hook review at the start.** A Codex launch that carries the hook argument is watched before it is reported: `atcd` reads the pane's screen every 250 ms. Codex 0.172.0 draws its composer, whose footer says `? for shortcuts`, idle or working, about a second before it raises the dialog over it. So the watch ends when the composer has shown for 5 seconds with no dialog, or 20 seconds after the launch. When the screen shows `Hooks need review`, `atcd` presses Escape (up to 3 times), and Codex skips the review. The same process goes on, its prompt included, and the untrusted hook does not run. `atcd` logs "codex hook trust did not match; launched without the mid-turn notice", and `session.launch_started` carries the warning `notice_hook_untrusted`. The launch's own process is reported, never a second one, and the session simply has no notice. After the launch is reported, the watch goes on in the background until those 20 seconds are up, and skips a later dialog the same way; that case is only logged. The watch delays the report of a Codex launch with the hook by about 6 seconds; discovery already has the launch noted (`NoteLaunch`) by then.

`atcd` skips the review instead of ending the process and launching again without the hook. Discovery may already report the first process under the lane, from the pane's `@lab_lane`. Its end would then report `session.ended` for the lane and generation the second process needs, and the console would end the lane.

Verified with Codex 0.172.0 through the handler, against real tmux, with the hash deliberately wrong (a test-only edit): the dialog showed after the composer, `atcd` pressed Escape, the launch reported `notice_hook_untrusted` 1.7 seconds after it began, and the screen showed the composer with no dialog. With the right hash, no dialog showed, and the launch was reported after 5.9 seconds with no warning. The tests use a fake Codex that draws the composer, then the dialog until Escape.

Verified with Codex 0.172.0 in a scratch repository, in tmux, with `--sandbox workspace-write --ask-for-approval never`: with the argument `atcd` builds (for an `atc` path that holds a space), the session started with no dialog, the hook ran after each tool call, and the model quoted the hook's notice in the same turn; with a wrong hash, the start stopped at "Hooks need review". The timeout of 5 seconds bounds a hook that hangs; `atc inbox --codex-hook` gives up on `atcd` after 2. A `resume` launch with both arguments resumed its thread with no dialog either.

Claude Code has no flag, setting or variable that trusts a folder for one process: its "Trust this folder?" dialog (2.1.353, with or without `--permission-mode bypassPermissions`) is skipped only in non-interactive mode, and an answer is stored per project in `~/.claude.json`, which `atcd` does not edit. A fresh Claude Code worker in a folder it has not opened stops at the dialog, which starts on "No, exit"; the answer is the key sequence `Down Enter`.

`--no-daemon` makes the pane's process the thread's owner, so the launch environment reaches the process that writes the rollout. A thread in the shared app-server daemon would never see it.

Permission modes, from the launch item's `permission_mode` or the project's default:

| Provider | Allowed values | Flag |
|---|---|---|
| Claude | `default`, `acceptEdits`, `plan`, `bypassPermissions` | `--permission-mode <value>`, omitted for `default` |
| Codex | `default`, `full_auto`, `bypass` | none, `--sandbox workspace-write --ask-for-approval never`, `--dangerously-bypass-approvals-and-sandbox` |

Any other value fails the launch with `spawn_failed`. A Codex launch in a folder it may not write (its item's `folder` with `write` false, release A6) takes `--sandbox read-only` in place of `--sandbox workspace-write`, and `default` gains `--sandbox read-only`; `bypass` is unchanged. Any other Codex launch with folders it may not write gets, after the trust argument, the `-c sandbox_workspace_write.*` arguments that keep its config's writable roots, `/tmp` and `$TMPDIR` off those folders ([folders.md](./folders.md#who-writes)); like the trust argument they are `atcd`'s own, not `codex_config` keys, and they only narrow. `codex --help` of 0.177.3 (on macOS) has no `--full-auto`: `full_auto` passes `--sandbox workspace-write --ask-for-approval never`: commands run inside the workspace-write sandbox, and a command that fails there goes back to the model instead of to a person. `on-request` was rejected because Codex writes no rollout record while it waits for an approval (spike S2), so an unattended worker could block with nothing in the console showing why. `--no-daemon`, `-m`, `--dangerously-bypass-approvals-and-sandbox` and the `resume` subcommand (`codex resume [SESSION_ID] [PROMPT]`) are in that help. Unverified: that a launch with these flags starts a thread; spike S2 confirms it.

### Launch options

Launch option path refusals and project scope checks precede effort and options feature gates, so an old daemon cannot hide a forbidden path behind an unsupported-feature response.

A launch may carry two typed options, and nothing else reaches the CLI's command line ([proposal 0002](../proposals/0002-schedules-handles-terminals.md#typed-launch-options)). There are no free-form arguments, at any entry point: one would let a coordinator pass `--dangerously-skip-permissions`, `--dangerously-bypass-approvals-and-sandbox` or a sandbox override and get around the project's permission mode, which the launch item sets and nothing else may change.

| Option | Shape | Providers | Command line |
|---|---|---|---|
| `add_dirs` | A list of 1 to 8 directories, each an absolute, clean path on the machine with the rules of a directory launch's `directory` ([Worktrees](#worktrees): at most 1024 bytes, no control character, no `.` or `..` element, no trailing slash), no two alike | Claude Code and Codex | Claude Code: one `--add-dir` followed by every path, placed first, right after the CLI's path. Codex: `--add-dir <path>` once per path, before `resume` for a resume launch |
| `codex_config` | An object of allowlisted keys, each with the typed value below | Codex only; a launch of Claude Code that names it is refused (`400 invalid`) | `-c <key>=<value>` once per key, in key order, before `resume` for a resume launch, with the value written as TOML by `atcd` |

Checked on Linux on December 20, 2026: `claude --help` of Claude Code 2.1.353 lists `--add-dir <directories...>` ("More directories Claude can access"), which takes several values; `codex --help` of Codex 0.172.0 (the CLI `atcd` launched there, through mise) and of 0.179.0 (the newest app-server release there, `~/.codex/packages/app-server-daemon/releases/`) list `--add-dir <DIR>` ("Additional directories that should be writable alongside the primary workspace") and `-c, --config <key=value>` ("Override a configuration value that would otherwise be loaded from `~/.codex/config.toml` ... The `value` portion is parsed as TOML"), and `codex resume --help` lists both too. Because Claude Code's `--add-dir` takes every value up to the next option, `atcd` writes it before `--session-id`, so the list ends at an option and never swallows the prompt. Unverified: that Claude Code 2.1.353 reads the list that way in a real launch; the launch test with the real CLI on the release machines confirms it.

**The `codex_config` allowlist.** A key not in this table is refused (`400 invalid`, naming the key and the allowlist):

| Key | Value | Recorded in events | Why it is safe |
|---|---|---|---|
| `project_root_markers` | A list of 1 to 16 file or directory names, each 1 to 64 bytes of `A-Z a-z 0-9 . _ + -`, with no `/` and not `.` or `..`; written as a TOML array of basic strings, such as `-c project_root_markers=[".git","go.mod"]` | Yes | It only tells Codex which marker files end the walk up from the working directory to the project root, where it looks for `AGENTS.md`. Codex 0.179.0's own default is `project_root_markers = [".git"]` (read from its binary, which lists the key among the top-level settings it knows; 0.172.0 knows it too) |

Every other key is refused, and these groups will not be added, whatever a later version offers, because each would undo a guard the console relies on:

| Refused | Keys in Codex 0.179.0 | Why |
|---|---|---|
| Sandboxing, approvals and permissions | `sandbox_mode`, `sandbox_workspace_write`, `approval_policy`, `default_permissions`, `permissions`, `projects` (trust levels) | The project's permission mode decides these ([Launch command](#launch-command)), and `atcd` alone trusts the working directory; a key would get around them |
| The model provider and endpoints | `model_provider`, `model_providers`, `oss_provider`, `openai_base_url`, `forced_login_method`, `forced_chatgpt_workspace_id` | They change where prompts and credentials go |
| MCP servers, tools, hooks and plugins | `mcp_servers`, every `mcp_*` key, `tools`, `hooks`, `notify`, `plugins`, `skills`, `marketplaces`, `features` | They run programs or open connections the owner did not set up |
| Shell and environment | `shell_environment_policy`, `js_repl_node_path`, `js_repl_node_module_dirs`, `file_opener` | They change which programs run and what environment, secrets included, they see |
| Instructions | `instructions`, `developer_instructions`, `model_instructions_file`, `compact_prompt`, `experimental_compact_prompt_file` | They replace the guidance the brief and `AGENTS.md` give, and a file path reads any file |
| Profiles and storage | `profile`, `profiles`, `log_dir`, `sqlite_home`, `history`, `otel` | A profile bundles any of the above; the rest move files or telemetry where the console does not look |

A dotted key (`a.b`) is refused unless the allowlist names it whole. The model stays the launch's `model` field, and reasoning effort the launch's `effort` field.

**Folders** (release A6) are not launch options: a launch names a project's folders by slug (`folder`, `folders`), and the console puts their paths in the item ([folders.md](./folders.md#launches)). `atcd` adds them to the command line after `add_dirs`: every one for Claude Code, and for Codex only those the session may write.

**Where the paths may point.** `add_dirs` makes a directory readable to Claude Code and, for Codex, writable inside its sandbox, so a path is refused (`403 forbidden`, naming the path) when it is `/`, the machine's home directory itself, or is or lies inside `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube`, `~/.docker`, `~/.claude`, `~/.codex`, `~/.config`, `~/.local/state/atcd`, `~/.local/share/atc-tower`, their names before the rename (`~/.local/state/labd`, `~/.local/share/lab-console`), `~/.local/share/keyrings` or `~/Library/Keychains` (the home is the one of the machine's last report). On macOS, whose file systems ignore case by default, the comparison ignores case (`~/.SSH` is `~/.ssh`); on Linux it is exact. A coordinator's launch is held tighter: each path must be held by a checkout of one of the project's repositories on that machine (the stored path, or the default below the machine's home; a path holds a directory that is the path or lies below it, as for a directory launch's repository, [console-api.md](./console-api.md#sessions)), or inside the project's directory below the worktree root the console computes for that machine ([console-api.md](./console-api.md#launch-stop-and-worktrees); today `<home>/development/.worktrees/<project slug>/`), never a root written into this rule, or, from release A6, held by a path of one of the project's folders on that machine, so a coordinator can give a worker a sibling repository, worktree or folder of its own project and nothing else. The owner's launches (the launch route, the form, a schedule, a coordinator the owner starts) may name any path the first rule allows.

**Entry points.** `POST /v1/launches` and the owner's launch form, `atc_launch` and `atc launch`, a schedule's `launch` action ([schedules.md](./schedules.md#actions)), `POST /v1/projects/{project}/coordinator` and `POST /v1/sessions/{lane_id}/relaunch` take `add_dirs` (an array of paths) and `codex_config` (an object of key to typed value). `atc launch` spells them `--add-dir <path>` (repeatable) and `--codex-config <key>=<value>` (repeatable; a list value is comma-separated, as `--codex-config project_root_markers=.git,go.mod`), and `atc` builds the typed object from them; it never passes text through to the CLI. From release A6 the same entry points but the coordinator's start and the relaunch take `folder` and `folders` ([folders.md](./folders.md#launches)), which `atc launch` spells `--folder <slug>` and `--folders <slug>` (repeatable). From release A7 a role session's launch takes its role's folders beside them, and `atc_launch` takes `role` and `for_lane`, which `atc launch` spells `--role <slug>` and `--for-lane <session>` ([roles.md](./roles.md#atc_launch-role)).

**Validation.** The same rules run in three places, from one function in `internal/protocol` (`ValidateLaunchOptions`) for what needs no machine: `atc` and `atc mcp` before they send, so a bad option never leaves the shell; `atcd`'s local socket before it forwards; and the console, which adds the provider check, the home-based refusals and a coordinator's scope. `atcd` checks again at launch, after resolving each path's symbolic links: a path that does not exist or is not a directory fails the launch with `add_dir_missing`, and one whose real path falls under a refused place with `add_dir_refused`, both before the tmux session is created. `atcd` then passes the real path it checked, not the path the launch named, to the CLI, so a symbolic link changed between the check and the CLI's start points nowhere new.

**Mixed versions.** An `atcd` applies launch options only when its session-open `features` name `launch_options` ([worker-protocol.md](./worker-protocol.md#open-a-session-and-negotiate)). The console refuses a launch with options to a machine whose current `atcd` does not (`409 launch_options_unsupported`, naming the machine), at every entry point, so an older `atcd` never starts a CLI without the directories the launch asked for. A launch with no options is sent to any `atcd`. A restart cannot fix either, so the coordinators feature does not restart a coordinator that failed with them ([coordinators.md](./coordinators.md#how-the-console-applies-this)).

**Storage.** The options are fields of the launch item (`add_dirs`, `codex_config`), which the console stores with the session (`sessions.launch_spec`) and which `atcd` reads from desired state. A relaunch repeats them with the rest of the last launch, and so does a coordinator's restart; `POST /v1/projects/{project}/coordinator` and `POST /v1/sessions/{lane_id}/relaunch` replace them when the request names them (an empty list or object clears them). The session's JSON shows them as `launch_options`.

The prompt goes as the last argument when it is at most 8 KiB, because a tmux client command must fit one message to the server (about 16 KiB, as RopeShift's `pasteThreshold` comment explains). A longer prompt is written to `~/.local/state/atcd/launch/<launch_id>/prompt.md` (mode `0600`), and the argument becomes `Read your assignment in <that path> and follow it.`

## Resuming a conversation

A resume launch (the launch item's `resume_provider_session_id` is set) passes `--resume <id>` to Claude or uses `codex --no-daemon [flags] resume <id>`, with the model and permission flags before `resume` ([Launch command](#launch-command)). It continues the provider's conversation: Claude Code keeps the session ID, which is bound with method `flag`, and Codex continues the thread's rollout. These make one ([proposal 0002](../proposals/0002-schedules-handles-terminals.md#session-resume)):

| What | Who | Lane |
|---|---|---|
| A relaunch with `resume` | The owner (`POST /v1/sessions/{lane_id}/relaunch`, [console-api.md](./console-api.md#projects-approvals-and-switches)), a coordinator for a worker it launched (`atc_relaunch`, [coordinators.md](./coordinators.md#how-the-console-applies-this)), and a schedule's `resume` action ([schedules.md](./schedules.md#actions)) | The ended managed lane's next generation |
| A coordinator restart that resumes | The console, when the project's `coordinator_restart_resume` is on, and the owner's restart with `resume: true` ([coordinators.md](./coordinators.md#how-the-console-applies-this)) | The coordinator lane's next generation |
| [Resume here](#resume-here) | The owner, in the browser | A new managed lane linked to an ended observed one |

A relaunch of an ended lane (generation `n + 1`, start reason `resume` with the provider's resume flag, `relaunch` without it) is the console's to request, through `Module.Relaunch` (and `RelaunchTx`, which takes a transaction, for a schedule). The new generation repeats the lane's last launch (machine, project, repository, provider, role, mode, branch, model, permission mode, launch options) with the registry read again, and the same worktree path; a last launch made before projects had repositories names none and runs in the home repository again. A restarted coordinator runs in the home repository as it is then. The owner's launch route starts new lanes only.

**The prompt.** A resumed conversation already holds its task, so a resume sends the prompt its request gives, and nothing when it gives none; a relaunch without `resume` repeats the last opening prompt when it gives none. The console's own resumed restart of a coordinator sends a fixed notice instead ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Opening prompts").

**The opening prompt** is the lane's task, kept across generations: the last non-empty prompt a launch or a relaunch of the lane brought. The console stores it beside the launch item in `sessions.launch_spec` as `opening_prompt` (no migration: the column is JSON), and desired state never carries it: `atcd` reads the launch item only. Every launch and every relaunch that brings a prompt sets it; a resume that sends no prompt, and the console's resume notice to a coordinator, keep it. A relaunch without `resume` and without a prompt sends it, so a worker resumed with no prompt and later relaunched fresh gets its task again. A spec stored before it was kept is read as the last launch item's prompt.

**One writer per conversation.** Two processes must never write one transcript or rollout. Every resume is refused while a live session of the same provider holds the same provider session ID: by the console when the request arrives (`409 conversation_in_use`, naming that session's handle, one lookup on `sessions_provider_id`), and by `atcd` in the launch's preflight, from its own discovery snapshot, which fails the launch with `conversation_in_use` before any tmux session exists. `atcd`'s check covers what the console cannot see, such as a process the owner resumed by hand on a machine that was offline. An `atcd` older than release A2 makes no such check; the console's still runs.

**Usage.** A resumed generation reads the same transcript or rollout, so its `usage.session` counters are the conversation's; the rollups, keyed by provider session ID, count each token once ([metrics.md](./metrics.md)).

### Resume here

The owner continues an ended observed session, such as a Claude Code conversation started by hand in a terminal, as a managed session: `POST /v1/sessions/{lane_id}/resume-here` ([console-api.md](./console-api.md#launch-stop-and-worktrees)), an owner route, from the browser only. No `atc` command, MCP tool or daemon route offers it, because `atcd` takes a caller an agent can fake for the owner (decision A13), and this would hand such an agent any conversation the owner had on an enrolled machine.

It makes a **new lane**, with `resumed_from_lane_id` naming the observed one, never a generation of the observed lane: an observed lane records a process the console did not start, and `ended` is final. The new lane is:

- a directory launch (`mode` `directory`) on the observed session's machine, in its `cwd`, with its provider and `resume_provider_session_id` set to its `provider_session_id`; generation 1 has the start reason `resume`. It names no repository, so, as every such directory launch, its item takes the project's home repository, and the session shows the project's repository whose checkout holds the `cwd`, or none ([console-api.md](./console-api.md#sessions), `repository`);
- of role `driven`, the owner's own: no coordinator may stop, relaunch, type into or read it, it counts toward no worker limit, and `worker_prompt` is not put before its prompt;
- in the request's `project`, else the observed session's (one of the two is required);
- named by the request's `name`, else the observed session's title when it is a valid name, else its handle (`<project>-driven-<n>`);
- with the request's `model` (else the CLI's default, which keeps the conversation's), `permission_mode` (else the project's default), launch options (with the owner's path rules) and `prompt` (else none).

Its launch item carries the role `driven` (so the session's `ATC_ROLE` is `driven`), which an `atcd` older than release A2 does not take: it would drop the item as invalid and the launch would expire. The console therefore sends a Resume here launch only to an `atcd` whose features name `launch_options`, the feature of release A2, and refuses it otherwise with `409 launch_options_unsupported`, options or none. A relaunch of such a lane keeps the role `driven`.

The checks, in this order: the owner's session and the Origin; the body (`400 invalid`); the lane exists (`404 not_found`); it is observed (a managed lane is `400 invalid`, with a message to relaunch it); it has ended (`409 session_alive`, "the session is still running: end it before resuming it here"), and not as `dormant` (`409 session_alive`: a dormant Codex thread's app-server daemon still runs and could take it up again); it has a provider session ID and a `cwd` (`400 invalid`); no live session holds the conversation (`409 conversation_in_use`); the machine is not revoked and the project exists and is not archived (`404 not_found`); the launch options pass (`403 forbidden`, `409 launch_options_unsupported`). Pause, hands-off, the limits and the autonomy level are not checked: it is the owner's own launch. An unreachable machine is no refusal: the launch waits in desired state until it expires, and `atcd`'s preflight checks the conversation again when it applies it. A directory that is gone fails with `checkout_missing`, as for any directory launch.

The link shows both ways: the new lane's page says "Resumed from `<handle>`" with a link, and the observed lane's page says "Resumed here as `<handle>`" for each lane resumed from it ([console-api.md](./console-api.md#web-ui)). A lane resumed from an observed session that the owner adopts as a coordinator and releases goes back to `driven` ([coordinators.md](./coordinators.md#how-the-console-applies-this)).

Queue-enabled launches use the [launch queue](./coordinators.md#launch-queue) before creating a pending session. `queue` is a boolean, and `ttl` a duration. A queued response is `202` with its queue ID, position, expiry, and blocking reasons. TTL bounds waiting for room; the existing pending-launch expiry starts only when dequeued. Queue requests validate paths and options before checking capacity and never carry an owner override. CLI launches with `--queue` check safeties even though legacy CLI launches without it remain pending as before.

## Owner override

The final safety check runs inside the session creation or relaunch transaction, after its events lock and before writing the pending generation. Counts use that transaction, so concurrent launches cannot both take its last worker slot. Explicit overrides retain the bypass described below.

A machine's safeties keep launches off a machine that cannot carry them: `atcd` reports no capacity (below its 4 GiB memory floor, memory pressure, a full disk, no tmux) and takes no launch while it does, and the console counts each machine's workers against its cap. The owner could start the CLI from a shell anyway, so the console lets the owner launch over them from the browser, after saying which ones block.

**The check.** The owner's browser routes that start a process check the machine before they store anything: `POST /v1/launches`, `POST /v1/sessions/{lane_id}/relaunch`, `POST /v1/sessions/{lane_id}/resume-here` ([Resume here](#resume-here)), and `POST /v1/projects/{project}/coordinator` (a start or a restart of a coordinator) ([console-api.md](./console-api.md#launch-stop-and-worktrees)). In order:

1. **Unreachable** is a hard stop: nothing can launch on a machine whose heartbeat went stale. The answer is `409 machine_unreachable`, with the block `unreachable`, and no override passes it.
2. **The safeties**, each a block with a `code` and a `message` that names the machine's figures: `machine_not_allowed` (the machine is not one of the project's `allowed_machine_ids`), `no_report` (it has not reported its resources yet), `memory_low` (its last report has less memory free than the `memory_floor_bytes` setting, 4 GiB by default, [data-model.md](./data-model.md#settings)), `memory_pressure` (its memory pressure is `warn` or `critical`), `disk_low` and `tmux_missing` (`atcd`'s own reasons for no capacity, [worker-protocol.md](./worker-protocol.md#heartbeat)), `no_capacity` (the machine reports no capacity and none of the above says why), and `worker_cap` (it runs its cap of live managed workers of all projects: its own `worker_cap`, else the `default_worker_cap` setting, as the owner set them in Settings). The cap counts workers, and the launch, relaunch, start or restart of a coordinator, or a Resume here lane (role `driven`), adds none, so `worker_cap` blocks only a worker; every other block blocks every role. The figures are the console's in-memory view of the last heartbeat and of the settings, the same that `atc_hosts` reads. `allow_workers` is not a safety: it is the owner's policy for coordinators, and the owner launches on a machine they have not marked.
3. Nothing blocks: the launch is stored as before. A request with `override` on a machine nothing blocks is an ordinary launch: its item carries no `owner_override` and its event no `override`.
4. Something blocks and the request has no `override`: `409 launch_blocked` with `blocks` (each block) and `overridable: true`. Nothing is stored. The UI shows a dialog that names each block with a "Launch anyway" button (Relaunch anyway, Resume anyway, Start anyway, Restart anyway), which sends the same request again with `override: true`.
5. Something blocks and the request has `override: true`: the launch is stored with `owner_override: true` in its launch item, and its `session.launch_requested` records `override: true` and `overridden`, the blocks it went over ([data-model.md](./data-model.md#event-catalog)). The session page shows "Launched over: memory low, worker cap" from that event, and its history says it too.

**What `atcd` does with it.** `atcd` takes an item with `owner_override` while the desired state says `accept_launches: false`, that is while it reports no capacity, and the console has already let it past the worker cap. Every other step of the launch flow is the same, so it still refuses what cannot work: a missing checkout or directory (`checkout_missing`), a missing CLI (`cli_missing`) or tmux (`tmux_missing`), a signed-out CLI, a worktree that fails, a lane that is busy. The limit of 2 launches at a time per machine still holds; it queues, it does not refuse.

**Mixed versions.** An `atcd` older than this feature ignores `owner_override` and would leave the launch pending until it expired. An `atcd` that knows it names the feature `owner_override` in the `features` of its session open ([worker-protocol.md](./worker-protocol.md#open-a-session-and-negotiate)). On a machine whose current session does not name it, a launch that a safety blocks is refused `409 launch_blocked` with `overridable: false`, the blocks, and the block `labd_outdated`, whose message says "upgrade atcd on <machine>", with or without `override`.

**Who may.** Only the owner's browser routes above set the override, each from its own `override` field. Nothing else ever can:

- A coordinator's `atc_launch` and the owner's `atc launch` at a shell (and the MCP tool) are refused `403 forbidden` when they ask for `override`: an agent at a shell can fake the owner's request there, as the [local socket](./security.md#local-socket) explains, so a path an agent can reach never overrides.
- An approval is a coordinator's launch: `POST /v1/approvals/{id}/approve` with `override` is refused `403 forbidden`, and the approval stays pending.
- The console's own restarts of a coordinator check no safety and never override: on a machine with no capacity they stay pending as before.
- A schedule is not the owner at the console: its `launch`, `coordinator` and `resume` actions check no safety and never override ([schedules.md](./schedules.md#gates)), and an action with an `override` field is refused `403 forbidden` when the owner saves it.

Those paths keep what they did: a coordinator's launch is checked against its project's limits ([coordinators.md](./coordinators.md#how-the-console-applies-this)), and the owner's launch through `atc` is stored and waits for a machine that takes launches. The project's limits (`max_workers`, `launches_per_hour`, the subscription ceiling) are its policy for coordinators, not a safety of the machine: the owner's own launches are bound by none of them, from the browser or from `atc`.

The code is `internal/console/terminal/safety.go` (`MachineSafeties`, the guard, and the `Safety` a launch request carries, which only the browser routes set).

## Worktrees

Workers default to a worktree of the launch's repository; you can launch in the repository's checkout itself instead (`mode: checkout`), or in a directory you name (`mode: directory`). The console computes the path, branch and base of a worktree, and sends them in the launch item.

**A directory launch** names its working directory: an absolute, clean path on the machine (at most 1024 bytes, no control character, no `.` or `..`, no trailing slash), such as a worktree the owner or a coordinator already set up. `atcd` runs the session there as it is: it clones nothing, adds no worktree and removes nothing when the session ends, and a directory that does not exist or is not a directory fails the launch with `checkout_missing`. The session runs on the directory's own branch, so a directory launch names no branch. Naming `directory` implies the mode; any other mode with a directory is refused. A relaunch keeps the directory; a coordinator's restart takes the one the owner names (`POST /v1/projects/{project}/coordinator` with `directory`). The launch item carries it as `directory`.

- Path: `~/development/.worktrees/<project-slug>/<repository-slug>/<lane_id>`, so the worktrees of two repositories of one project never collide. A worktree made by v0.1.0 is `~/development/.worktrees/<project-slug>/<lane_id>`; its lane's relaunch keeps that path.
- Branch: the branch the launch request names (a coordinator names `<issue-id>-<slug>`, as the [coordinators spec](./coordinators.md#work-cycle) says); otherwise the tracker's branch for the launch's issue, when it names one, otherwise `lab/<lane_id in lowercase>`. The console computes the branch and sends it in the launch item, so `atcd` needs no tracker.
- Issue: a launch's `issue_ref` has the shape of the project's tracker, which the console checks (`400 invalid` otherwise), and gives the branch:

  | Tracker | `issue_ref` | Branch for it |
  |---|---|---|
  | `none` | `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`, a label the owner or the coordinator chose | `lab/<issue_ref>` |
  | `beads` | `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`, a Beads issue ID (`bd-42`) | `lab/<issue_ref>` |
  | `gitlab` | `#123` or `example/repo#123` (subgroup paths allowed), as [work.md](./work.md#trackers) validates | `lab/issue-123` |
  | `github` | `#123` or `owner/repo#123`, as [work.md](./work.md#trackers) validates | `lab/issue-123` |
  | `files` | `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`, a task record's ID (`T9-coordinators`, `B4`) | `lab/<issue_ref>` |

  Both are what earlier releases accepted for a Beads issue. The trackers are a table in `internal/console/terminal` (kind, pattern, branch), which phase E extends with `github` (`#123`) and `linear` (`ENG-123`). `atcd` validates it with `git check-ref-format --branch`.
- Base: `origin/<default_branch>`, the repository's default branch.

Every Git command below runs with `GIT_TERMINAL_PROMPT=0`, and failures report the first 2 KiB of standard error.

Creation:

1. If the repository's checkout path does not exist, run `git clone <repo_url> <checkout_path>` with a 10-minute limit; failure is `checkout_missing`. A launch in the checkout (`mode: "checkout"`) clones a missing checkout the same way.
2. Run `git -C <checkout> fetch origin <default_branch>` with a 60-second limit. On failure, use the local `<default_branch>` as the base and add a warning to the launch event.
3. If the worktree path already exists and is a worktree on the same branch, reuse it (a retried launch).
4. If the branch exists, run `git -C <checkout> worktree add <path> <branch>`; otherwise run `git -C <checkout> worktree add -b <branch> <path> <base>`. Failure is `worktree_failed`.

The Git commands run with `atcd`'s base environment (so Git finds the owner's configuration and agent), and the first 2 KiB of a failure's standard error have the user and password of any URL in them removed before they leave the machine.

Cleanup runs when a managed session with a worktree ends (a stop, a process that died, a dead pane that was closed, a machine that rebooted), on every `atcd` start, and daily at 04:00 local time for worktrees kept earlier. `atcd` removes the worktree only when all three checks pass:

1. No process has its working directory inside the path (Linux: `/proc/*/cwd`; macOS: `lsof -d cwd -Fn`). Otherwise the reason is `in_use`.
2. `git -C <path> status --porcelain` prints nothing. Otherwise the reason is `uncommitted`.
3. `git -C <path> rev-list --count <branch> --not --remotes` prints `0`. Otherwise the reason is `unpushed`.

When they pass, `atcd` runs `git worktree remove <path>` and then `git branch -d <branch>`, which keeps a branch that is not merged, and reports `session.worktree_removed`. When a check fails, it reports `session.worktree_kept` with the reason. A `worktree_removals` item with `force: true`, which the console sends only after you confirm, runs `git worktree remove --force <path>` and keeps the branch. The item carries the lane's `generation` and a `requested_at`, and `atcd` applies one removal per lane and `requested_at`, so you can ask again (with force, or after you committed) once `atcd` kept the worktree. A worktree whose directory is gone is pruned and reported as removed. The checkout a worktree belongs to is found from the worktree itself (`git rev-parse --git-common-dir`). `atcd` never touches the directory of an observed session.

The owner asks for a removal with `POST /v1/sessions/{lane_id}/worktree/remove` ([console-api.md](./console-api.md#launch-stop-and-worktrees)). The request lives in the console's memory, like a relay: it stays in desired state until `session.worktree_removed` or `session.worktree_kept` for that lane arrives after it, and a console restart forgets it.

## Capture the provider session ID

The provider's session ID links a launch to its transcripts and usage. `atcd` binds it differently per provider.

Claude Code: `atcd` generates a random UUID, passes it with the documented `--session-id` flag, and binds it at launch with `method: "flag"`.

Codex: a `--no-daemon` process owns its thread and holds `~/.codex/thread-writer-locks/<thread-id>.lock`, the owner signal the [session discovery spec](./session-discovery.md#terms) uses. The rollout file `~/.codex/sessions/YYYY/MM/DD/rollout-<timestamp>-<thread-id>.jsonl` starts with a `session_meta` line whose payload holds `id`, `cwd` and `timestamp`. `atcd` binds the thread this way, polling every second for up to 120 seconds after the launch:

1. If the pane's process, or one of its descendants, holds exactly one writer lock open (Linux: `/proc/<pid>/fd`; macOS: `lsof -Fn -p <pid>`), bind that thread ID with `method: "writer_lock"`.
2. Otherwise, read the first line of every rollout file created from 2 seconds before the launch onward, and keep those whose `cwd` equals the launch's working directory. Exactly one candidate: bind its `id` with `method: "rollout_match"`.
3. None after 120 seconds, or more than one candidate: report `session.unbound` with the reason. The lane keeps running without a provider ID, and discovery binds it later if a match appears.

Serializing Codex launches per working directory makes step 2 unambiguous for managed launches; it can fail only when you start Codex by hand in the same directory at the same moment. Unverified: Codex takes the writer lock and writes the rollout at session start rather than at the first prompt; spike S2 confirms both.

`atcd` polls every second for up to 120 seconds, and a hit in step 2 checks the writer lock once more before it binds, because Codex takes the lock as it writes the rollout. The writer lock is looked for under its real path (`lsof` and `/proc` name files by real path). A rollout counts for this launch when its `session_meta` carries the launch's working directory (compared by real path) and a timestamp from 2 seconds before the launch on. The lane of a launch that ends while `atcd` still looks stops the polling.

The initial pane PID can be a launcher or wrapper. Exec preserves that PID and its start time. A forking wrapper, or a provider that forks a replacement while keeping the managed pane, uses the verified process handoff in [session-discovery.md](./session-discovery.md#merge-algorithm); discovery must not end the lane for the replaced process. On daemon startup, the terminal handler replays the live launch ledger into `NoteLaunch`, including launch ID and original pane process key, so discovery can prove an existing wrapper handoff even when its older lane cache lacks pane metadata. A forking launcher with a direct native child can attest a handoff before the child binds a provider session. During rolling upgrades, a daemon predating handoff attestations cannot move ownership from a non-Codex launcher to its native child; upgrade atcd with the console for these launches. An already persisted handoff wins over this original launch note. Relaunch, resume, and standing-session restarts go through `RelaunchSession`, which clears the previous PID and process start time before the new launch reports.

Discovery can observe the provider working before `session.launch_started` is journaled. The console accepts the provider-derived state after the launch fact even when its task timestamp is older than that fact, as [worker-protocol.md](./worker-protocol.md) specifies.

Process start times, which guard every PID, come from the process table that session discovery reads: `ps` on macOS and `/proc/<pid>/stat` (field 22, plus boot time) on Linux, through `internal/discovery/proc`. A launch and the row discovery reports for the same process then agree on its key (`pid`, `process_started_at`), which the console's unique process index and `NoteLaunch` depend on; a start time from another source, such as `kern.proc.pid`, differs by the second that `ps` rounds to. After a launch, `atcd` calls `Engine.NoteLaunch` through the small `terminal.Discovery` interface (`atcd run` builds the discovery source first and gives the handler an adapter over `discover.Source.NoteLaunch`; a daemon given another source, as tests do, has a handler with no `Discovery`), so a managed Claude session binds with method `flag` before its registry file appears. A launch that `atcd` finds in tmux after a crash (step 2) is reported again with its process, and its provider session ID is left to discovery, because the UUID was only in `atcd`'s memory.

## Attach relay

Attaching gives your browser a real tmux client of the session. The path is xterm.js in the browser, a WebSocket to the console, a relay WebSocket from `atcd` to the console, and a local PTY on the machine running `tmux attach-session`.

Browser route: `GET /v1/sessions/{lane_id}/attach?cols=<n>&rows=<n>&read_only=<0|1>[&confirm=observed]`, upgraded to a WebSocket with subprotocol `lab.attach.v1`. The console checks, before it upgrades:

| Check | Refusal |
|---|---|
| Owner session cookie `lab_session` valid, `Tailscale-User-Login` equals the owner login, and `Origin` equals the console's URL | `401 session_required`, `403 forbidden` |
| The session is not `ended` | `409 lane_ended` |
| The session has a `tmux_target` (a plain-terminal session has none) | `409 no_pane` |
| The machine is reachable | `409 machine_unreachable` |
| An observed session with `read_only=0` also has `confirm=observed` | `403 observed_confirmation_required` |
| Fewer than 4 attach relays exist for the session | `409 too_many_relays` |

Sequence:

1. The console creates an `attach` relay with `cols`, `rows` and `read_only`, raises the machine's revision, and sends a watch hint.
2. `atcd` reads desired state and opens the relay socket within 10 seconds; otherwise the console closes the browser socket with code `4504`.
3. `atcd` starts `tmux attach-session -t <target>` in a PTY sized `cols` by `rows`, using `github.com/creack/pty`. A row with `tmux_console` true adds `-u -f /dev/null -L codeatc` and the target `=<session>:`; any other row adds `-u -S <tmux_socket>`. The session is the session part of `tmux_target` on any other server; on the console's server it is the session whose `@lab_lane` is the relay's lane (a managed session, [Session naming](#session-naming)), or whose `@lab_terminal` is the relay's terminal ([Machine terminals](#machine-terminals)), or, for an observed session there, the session part of `tmux_target`. A read-only attach adds `-r`, which tmux reads as `-f read-only,ignore-size`: the client never sizes the window. The PTY's `TERM` is `xterm-256color`.
4. Bytes flow as binary frames both ways. `atcd` sends PTY output in frames of at most 32 KiB, gathering for at most 10 milliseconds. The console drops input frames from a read-only browser, and tmux's `-r` ignores them too, so a read-only viewer has no detach key: it leaves by closing its tab. A text frame from the browser other than a valid `resize` is dropped.

Resize: the browser sends the text frame `{"type":"resize","cols":<n>,"rows":<n>}` on every xterm.js resize while it is in control, with each value from 2 to 1000. The console forwards it, and `atcd` calls `pty.Setsize`. On the console server `window-size latest` makes the session follow the client that attached or typed last, so a browser that takes control sizes the window to the phone (verified with tmux 3.8: a new interactive client of another size takes the window at once, and later resizes of its PTY follow); no `aggressive-resize` is needed, and on every other server your own `window-size` setting applies and `atcd` changes no option.

Window size for a read-only viewer: a read-only client does not size the window, so a PTY of the browser's size would show the window in its top left corner with tmux's dotted fill (`· · ·`) over the rest. Instead `atcd` starts a read-only client's PTY at the size of the session's current window (`display-message -p '#{window_width} #{window_height}'`, allowed on every server), ignores `resize` frames from a read-only browser, and sends the browser the text frame `{"type":"size","cols":<n>,"rows":<n>}` (each 2 to 1000) before the first output and again whenever the window's size changes, read once a second (`Timing.WindowPoll`). The console forwards `size` frames to the browser.

The page: in control, the terminal fills the visible viewport, its rows inside the screen's padding (the screen is sized `content-box`, because xterm.js's fit reads its CSS height: with the padding counted, the last row could hide under the key bar). The page follows `visualViewport` (its `resize` and `scroll` events) so that the header stays on top and the key bar stays above a phone's keyboard, refits xterm.js, sends the resize frame and scrolls to the cursor row; the viewport meta has `interactive-widget=resizes-content` for browsers that resize the layout viewport themselves. Read-only, the page sizes xterm.js to the last `size` frame (until one arrives it fits the viewport) and chooses the largest font, at most the normal size and at least 9 px, at which the window's columns fit the screen's width; a window wider than that pans sideways, and a taller one scrolls and opens at the bottom. A read-only terminal does not raise the keyboard when tapped. The sizing math is in `web/app/termsize.js`, tested with `node --test web/app`.

Copy and paste. tmux runs with its mouse mode on, so a mouse drag selects in tmux, not in xterm.js, and tmux hands what it copies to its client as OSC 52 (`set-clipboard` `external` or `on`, for the attach client's `TERM` `xterm-256color`). The page takes OSC 52 and writes the text to the browser's clipboard; it never answers a query (`?`), so a session cannot read the clipboard. A browser that refuses a write outside a tap or a key keeps the text for the Copy button.
- **Copy**, in the key bar at the foot of the page after Enter and before Paste, on a desk and a phone: copies xterm.js's own selection (Shift-drag, or Option-drag on a Mac), or else the text tmux copied last. Ctrl+Shift+C copies the selection too; Cmd+C does on a Mac. A read-only terminal keeps the key bar with Copy alone in it.
- **History**, in the bar at the top: shows the pane's scrollback (`GET /v1/panes/{lane}/scrollback`, the last 2000 lines; the terminal's own buffer until it comes, or if it fails) as plain text in a sheet over the screen, where a phone scrolls and its long press selects, with Copy all. A read-only attach cannot scroll tmux, so this is how a phone reads back.

Scrolling. tmux draws on the alternate screen, so the history to scroll is tmux's, not xterm.js's. In control, a finger dragged up or down the screen becomes mouse-wheel input: one step for each 3 rows it moves (tmux scrolls 5 lines a step), a finger moving down being the wheel going up, as on any phone. Steps are batched, because tmux redraws the whole screen for each one it reads: they add up and go at most every 16 ms, as one write of at most 6 steps, and a batch waits until output from the previous one arrives (at most 250 ms), so the screen follows the finger instead of a queue of redraws trailing it. The page sends it as the program's mouse report, SGR (`ESC [ < 64;col;row M`, 65 down) when the program set mode 1006, as tmux does, or the X10 form; as arrow keys on the alternate screen of a program that tracks no mouse; and else it scrolls xterm.js's scrollback. A touch is a tap until it moves 8 px, and the screen has `touch-action: none` in control so the browser neither pans nor zooms under the drag. Typing on a phone. On a touch screen the page types through a **compose line** above the key bar, not through xterm.js's hidden input. A phone keyboard's autocomplete, predictive text and composition edit a word in place, which that input turned into repeated text; in a plain text box they work as anywhere else. Enter (or the Send button, or a keyboard's send key) sends the line as xterm.js pastes (bracketed when the program set mode 2004, so a long or multi-line text stays one paste) and then Enter 700 ms later, as `atcd` types (`protocol.PaneEnterDelay`): Claude Code takes an Enter right behind a paste as part of it, a new line and not a submit. Lines go out in order, and a keyboard that reports one press of its send key twice (a keydown and a line break) sends one Enter. An empty line sends Enter alone, and Backspace on an empty line sends DEL. Paste puts the clipboard into the line, to be read before it is sent. The line grows to four rows and is hidden read-only. xterm.js's input there is read-only with `inputmode="none"`, so nothing raises the keyboard but the compose line: a tap on the screen (a touch released within 500 ms without moving 8 px) gives it the focus, again if it had it (a keyboard closed with Back returns only on a new focus), and a drag or a long press does not. The keyboard counts as up only when the compose line has the focus and the visible viewport is at least 120 px shorter than its tallest at this width (`keyboardShown` and `FullHeight` in `termsize.js`), because the line keeps the focus when Back closes the keyboard. A drag that begins with the keyboard down blurs the line at its first move and again when it ends, and for 600 ms after it neither the line nor xterm.js's input can take the focus, except by a tap. The page focuses nothing when it opens, and the key bar's buttons do not take the focus, so they leave the keyboard as it is. A long press does not open the browser's menu (the page cancels `contextmenu` on a touch screen, which xterm.js would answer by focusing its input under the finger).

Links. Plain `http://`, `https://`, and `www.` URLs in terminal output, including wrapped URLs and pull request links, are clickable through xterm.js's registered link provider. OSC 8 hyperlinks use xterm.js's built-in provider, including links whose label differs from their destination. Only HTTP and HTTPS destinations with a host and no credentials open. A desktop click, phone tap, or phone long press released without dragging opens a new tab with `noopener,noreferrer`; no referrer is sent. Link touches do not raise the keyboard or send terminal input. A drag remains scrolling. Read-only terminals support the same links. The provider uses the public buffer and link APIs and adds no dependency.

Rendering. The page loads xterm.js's WebGL renderer (`addon-webgl.js`, vendored from the same release as xterm.js), which draws a full-screen redraw far faster than the DOM renderer, most of all on a phone; without WebGL, or when the GPU drops the context, the DOM renderer carries on. A read-only screen keeps the page's own panning.

The key bar's order is the keys (Esc to Enter), **Copy**, **Paste**, which reads the clipboard (the browser may ask once) and pastes through xterm.js, bracketed when the program asked for it, then **Add photo** and **Add file** ([Files from the browser](#files-from-the-browser)). On a phone the top bar takes two rows, the title on the first.

Multiple viewers: each browser gets its own relay and its own tmux client, and tmux shows all of them the same session. Read-only and interactive viewers can mix.

Detach:

- Closing the tab closes the browser socket. The console closes the relay with code `1000`, and `atcd` sends `SIGTERM` to its tmux client and `SIGKILL` 2 seconds later, as RopeShift's `detachGrace` does. The session keeps running.
- The tmux detach key (`Ctrl-b d`) ends the client. `atcd` sends `{"type":"exit","reason":"detached"}`, and the console closes the browser socket with `1000`.
- When the session ends, `atcd` sends `exit` with `session_ended`, and the console closes with code `4409`. A session whose process died keeps its dead pane, and an attached client keeps showing it; the client ends when the session is closed.
- An attach to a session that is not there ends at once with `not_found`, which the console closes with `4409` too. An attach that `atcd` cannot start ends with `error` and `4000`.
- Both ends ping every 15 seconds, the browser's socket as well as `atcd`'s. An `atcd` that stops answering ends the attach with `4504`, one whose socket drops with no exit frame with `4000`, and a console that shuts down closes the socket with `1001`.

Restarts: a console restart drops every socket. The browser page reconnects after 1 second, doubling to at most 10 seconds, for as long as it stays open, and attaches again to the same process. An `atcd` restart ends its PTYs and tmux clients but not the sessions; the console closes the browser socket with code `4000`, and the page reconnects the same way.

Close codes: `1000` normal, `4000` relay failed, `4409` session ended, `4504` machine unreachable, and `1001` (going away) when the console shuts down.

The console keeps relays in memory. A machine holds at most 16 and a session at most 4 `attach` relays; past either, the attach is refused with `409 too_many_relays` before the upgrade. `atcd` opens a relay item once: the journal records `relay:<relay_id>`, an item whose time passed is not dialed, and one the console answers `404 not_found` is dropped. A relay socket that dies leaves its viewers to reconnect, and `atcd` ends its PTY client with `SIGTERM` and `SIGKILL` 2 seconds later.

Attach tests wait for tmux to report that the client accepted its prefix key before sending the detach binding; a server client count or initial drawing alone does not prove input readiness.

## Pane view

The pane view shows a session's screen without a terminal client, for a phone or a dashboard tile. Its routes, shapes and limits are RopeShift's `internal/api/pane.go`, with the lane ID as the path parameter.

| Route | Answer |
|---|---|
| `GET /v1/panes/{lane_id}` | `200 text/event-stream`: `screen` events carrying `{"lane_id", "generation", "screen"}`, and `lane` events carrying `{"lane_id", "generation", "state"}` while there is no screen; a `: still here` comment after 15 seconds of silence |
| `POST /v1/panes/{lane_id}/input` | `204`. Body `{"text", "enter", "key"}` |
| `GET /v1/panes/{lane_id}/scrollback?lines=<n>` | `200 {"lane_id", "generation", "lines", "size", "limit"}` |

Rules copied from RopeShift:

- The screen is `capture-pane -p -e`, read every `pane_interval_ms` (200 milliseconds) while a `pane` relay is open, and sent only when its SHA-256 digest changes.
- Input is text or a key sequence, never both. Text is at most 4,096 bytes with no control characters; `enter: true` presses Enter 700 milliseconds after the text, so the CLI reads it as typing and not a paste. A key sequence is 1 to 8 chords separated by single spaces, at most 256 bytes; a chord is zero or more of `Ctrl-`, `Alt-`, `Shift-` followed by one of RopeShift's `PaneKeyNames` or one printable character, and `Shift` goes only with a named key.
- Scrollback defaults to 200 lines and allows at most 10,000; it reads `display-message -p '#{history_size} #{history_limit}'` and `capture-pane -p -e -S -<n> -E -1` in one call.

Lab-console additions: input to an observed session needs `?confirm=observed`, else `403 observed_confirmation_required`; an unreachable machine answers `409 machine_unreachable`. RopeShift's `409 no_pane` and `409 lane_ended` keep their meaning, and `parked` is not a state here. The input route's work is the module's exported `Type`, which the coordinators module also calls for a coordinator's `atc_command` and `atc_answer` after their own checks ([coordinators.md](./coordinators.md#how-the-console-applies-this)): the same checks and relay. A slash command marks its `input` frame with `command: true` and uses the guarded literal sender below; a coordinator's answer uses the owner's ordinary text and Enter or keys. The module's exported `Screen` reads the last screen the pane's relay holds (waiting up to 5 seconds for the first one of a relay it just opened), without escape sequences, for a coordinator's `atc_screen`.

All viewers of one session and generation share one `pane` relay; the console closes it 30 seconds after the last viewer leaves, and a viewer that comes later is given the last screen at once (`atcd` sends a screen only when it changes). A request for input or scrollback counts as a viewer for as long as it runs, and waits up to 10 seconds for `atcd`'s `ack`, `scrollback_result` or `error`. An `error` frame has the code `not_found` (the pane is gone, answered `409 no_pane`), `invalid` (`400`), `command_input` (`409 busy`, a command-input refusal), or `busy` or `failed` (`503 unavailable` with `Retry-After: 1`; `busy` means the pane queue is full). When the pane cannot be read because its session is gone, `atcd` sends `{"type":"lane","state":"ended"}` and `exit` with `not_found`, and the relay ends. The console's stream writes `: still here` after 15 seconds of silence. A scrollback is cut at the oldest lines that do not fit one 1 MiB message.

## Stop

Stopping ends the provider process. What else it removes depends on whether the console launched the session.

Managed session, `mode: "graceful"`:

1. Read the pane. If it is already dead, skip to step 4.
2. Send `SIGTERM` to the tracked provider process, only after checking its PID and start time against a fresh process table. It must be the pane's root process or descend through proven wrappers. Resolve every process on that path through `Source.Exe` (lsof/readlink), cached by PID and start time, before applying discovery's wrapper rule. Comm `node`/`nodejs` proves a wrapper; otherwise require a known executable different from the native owner. A native parent named `codex` remains a worker across versioned paths, even when a tool shell execs away and leaves a direct child. A non-exec’d shell between the root launcher and owner refuses the stop. Unknown executable identity otherwise refuses a descendant stop; a proven forking launch wrapper can retain the root PID after a handoff. An unrelated process is never signaled.
3. Wait 10 seconds; if it is still alive, send `SIGKILL` and wait 2 more seconds.
4. Report `session.stopped` with `mode`, `end_reason` (`exited` if it was already dead, `stopped` after `SIGTERM`, `killed` after `SIGKILL`), the exit code and the signal. The console ends the lane on this event.
5. Run `kill-session` on the session whose `@lab_lane` is the lane, addressed by the tmux session ID found when the stop began, so a rename during the stop changes nothing; a missing session is not an error.
6. Run the worktree cleanup checks.

`mode: "kill"` skips step 2 and sends `SIGKILL` at once.

Observed session: the console accepts the stop only with `observed_confirmed: true`, which the UI sets after you type the machine name (`403 observed_confirmation_required` otherwise). `atcd` applies steps 2 to 4 to the provider process alone, after it checks the process's PID and start time against the process table. It never kills a tmux session, a pane, or the shell around the process, and never touches the working directory.

A stop item whose PID and start time are not the pane's current process (the process the console tracks is gone, and the PID may be another process's now) signals nothing and is reported as `exited`. When the pane is still alive, running that other process, `atcd` skips steps 5 and 6 as well: closing the session would signal the process (`SIGHUP`) and its worktree may be in use. Upkeep closes the session once its pane dies. A `kill` request after a `graceful` one escalates at the console, and `atcd` applies the item it reads. `atcd` applies a stop once per lane and generation (`stop:<lane>:<generation>` in the journal), and still applies stops while the machine takes no launches.

A stop of a session that already ended changes nothing. Stopping all workers of a project issues a graceful stop for every managed `worker` session of that project.

## Failure cases

Each failure below ends in a recorded event, so the console always shows why a launch or attach did not happen.

| Case | Detection | Result |
|---|---|---|
| Machine asleep or offline at launch | No heartbeat for 30 seconds | The owner's browser routes refuse the launch with `409 machine_unreachable` ([Owner override](#owner-override)). A launch from any other path, or one accepted before the machine went away, stays in desired state, and the session shows `pending` until `launch_expires_at` (10 minutes by default; a launch request may ask for up to 24 hours). Then the console writes `session.launch_failed` with `launch_expired` as actor `system` and ends the session. |
| Machine asleep during a session | Same | The session keeps its last state with freshness `last_reported`. Attach and pane routes answer `machine_unreachable`. On wake, discovery reports the real state. |
| CLI signed out | Preflight check answers `signed_out` | `not_logged_in`; no tmux session is created, and the machine's manifest shows the provider as signed out. |
| CLI exits at start | The pane is dead within 30 seconds | `exited_at_start` with the exit code (or the signal in the detail) and the last 40 lines of the pane (at most 4 KiB) as `screen_tail`. The console ends the lane as `launch_failed`, also when `launch_started` came first, which it does when the process was still there at step 6. The dead pane stays for 10 minutes so you can read it in the pane view, then `atcd` kills the session. |
| Process of a managed session ends later | The upkeep, every 15 seconds, finds a dead pane | `atcd` reads the pane's exit status or signal and its last 40 lines, cleans the worktree, logs the end at info level, and reports `session.process_exited` (see [Exit reports](#exit-reports)), once the launch's start watch is over. The pane stays for 10 minutes for reading, then `atcd` closes the session. Discovery reports the end of the process as well. |
| Duplicate launch on retry | Same `launch_id` | The console's launch route answers `200` with the existing session for an identical request, and `409 launch_id_conflict` for a different one. `atcd` finds the journal record or the existing session of the lane (by `@lab_lane`) with the same `@lab_launch` and reports `launch_started` again with the same PID. |
| `atcd` crashes mid-launch | Restart finds the lane's session with this `@lab_launch` and no journal outcome | Reported as `launch_started` (step 2 of the launch flow). |
| Lane still running | The lane's session is alive with another `@lab_launch` | `lane_busy`; the running process is untouched. |
| Machine reboot | The console server is gone at `atcd` start, or later | Every live managed lane in `launches.json` ends with `process_gone`, reported as a `session.ended` row, and its worktree is cleaned; each also gets a `session.process_exited` with `cause` `tmux_gone`. A tmux that cannot be found on `PATH` is not a server that is gone: it ends nothing. |
| tmux or CLI missing | Preflight | `tmux_missing` or `cli_missing`. |
| Worktree fails | `git worktree add` exits non-zero | `worktree_failed` with the Git error. |
| An extra directory is missing or refused | Preflight resolves each of `add_dirs` | `add_dir_missing` or `add_dir_refused`, naming the path; no tmux session is created. |
| A resumed conversation is in use | Preflight finds a live session with the same provider and provider session ID | `conversation_in_use`, naming its lane; no tmux session is created. A coordinator's next automatic restart starts fresh ([coordinators.md](./coordinators.md#how-the-console-applies-this)). |
| Codex session ID not found | 120 seconds without a unique match | `session.unbound`; the session runs on. |

### Exit reports

A managed lane can end without anyone asking: its process exits, crashes or is killed from outside, or its tmux session or server goes away. The console then has to tell the coordinator that launched it and the owner ([coordinators.md](./coordinators.md#unrequested-ends)), with what `atcd` saw, so the upkeep reports it as a fact.

When the upkeep finds the pane of a live entry of `launches.json` dead, no stop of the lane is running (whatever generation the stop names: a stop carries the lane's current generation, which a `/clear` raises above the launch's), and the launch's start watch is over, it reads the pane's exit status or signal (`#{pane_dead_status}`, `#{pane_dead_signal}`) and its last 40 lines (at most 4 KiB, as for `exited_at_start`), and reports `session.process_exited`:

| Field | Value |
|---|---|
| `launch_id` | The launch whose process ended, from the entry |
| `generation` | The launch's generation, from the entry. A `/clear` raises the lane's conversation generation and keeps the launch, so the console matches the report to the lane by `launch_id`, never by this number |
| `cause` | `pane_dead` (tmux says the pane's process ended) or `tmux_gone` (the server answered and holds no session of the lane, or no server is left) |
| `exit_code`, `signal` | One of them for `pane_dead` when tmux names it; neither for `tmux_gone` |
| `screen_tail` | The pane's last lines, for `pane_dead` |
| `worktree` | For a launch with a worktree: `path`, `outcome` (`removed` or `kept`) and, when kept, `reason` (`uncommitted`, `unpushed`, `in_use`, `retained` or `remove_failed`) |

The lane whose tmux session is gone (`tmux_gone`) is reported the same way, after the `session.ended` row that ends it. A lane being stopped gets no report: its `session.stopped` says how it ended. Nor does a launch whose CLI dies in its start watch (step 8 of the launch flow): the watch reports it as `session.launch_failed` with `exited_at_start`, and the console sends no unrequested-end notice for a failed launch. atcd records the watch before the launch's entry goes live in `launches.json`, so no upkeep finds the entry live outside its watch. A new entry of a lane (a relaunch) keeps a report of the earlier launch that is not journaled yet.

**A report is never lost.** In one write of `launches.json`, the upkeep marks the entry dead (or closed, for `tmux_gone`) and stores the report with an event ID chosen then. Then it runs the worktree cleanup once, records its outcome in the stored report, and journals the report under that ID. The report leaves `launches.json` only once the journal holds it, and an entry that still holds one is never forgotten. A report that cannot be journaled stays, and every upkeep tries it again, also after a restart of `atcd`. The journal takes an event whose ID it already holds as the same event, and the console stores an event once by its ID, so a report journaled just before `atcd` stopped is not reported twice.

**The pane's lines are redacted** (best effort) by the credential patterns of message bodies ([security.md](./security.md#secrets-in-data)) before they are written to `launches.json` or journaled, and the console redacts them again before it stores the event or quotes them in a notice. `atcd` logs each report at info level, once it is journaled, with the lane, the launch, the generation, the process, the cause, the exit status or signal, and the worktree's outcome. The pane's lines go to the console only, never to the log. `exited_at_start`'s `screen_tail` is redacted the same way. Both read the lines with `capture-pane -J`, which joins the lines tmux wrapped at the pane's width, so a token wider than the pane is one string; a token the program broke across lines itself (Claude Code's interface wraps its own text) stays split and can escape the patterns. If atcd stops while it cleans the worktree of a report, it records no outcome, and the next atcd runs the cleanup again.

## Machine terminals

The owner can open a shell on any machine from its machine page ([proposal 0002](../proposals/0002-schedules-handles-terminals.md#machine-terminals)). `atcd` starts the owner's login shell in a tmux session on the console's socket, and the browser reaches it through the attach relay and the pane view above. A terminal is not a session: it is a row of `terminals` ([data-model.md](./data-model.md#terminals)), never counted as an agent, a worker or a coordinator, never discovered as one, never given messages, and never named by any route that `atcd` forwards, any `atc` command or any MCP tool. It ends when the owner closes it, when its shell exits, or when it stays detached too long. Local mode works the same way, on its one machine.

**States.** `pending` (asked for, not open yet), `open`, and `closed`, which is final, with `close_reason`: `closed` (the owner), `exited` (the shell exited), `idle`, `open_failed`, `open_expired`, `process_gone` (its tmux session or server vanished) or `machine_revoked`.

**Opening.** `POST /v1/machines/{id}/terminals` ([console-api.md](./console-api.md#terminals)) stores a `pending` row with `expires_at` 2 minutes ahead, writes `terminal.open_requested`, raises the machine's revision and pokes the hub. The console refuses:

| Case | Refusal |
|---|---|
| The machine is revoked or unknown | `404 not_found` |
| The machine's current `atcd` session did not name the feature `terminals` ([worker-protocol.md](./worker-protocol.md#open-a-session-and-negotiate)) | `409 terminals_unsupported` |
| The machine has 4 terminals that are not closed | `409 too_many_terminals` |
| `cwd` is given and is not an absolute, clean path (the rules of a directory launch, [Worktrees](#worktrees)) | `400 invalid` |

An unreachable machine is not refused: the terminal waits until `expires_at`. The console, the only writer of pending terminals, sets a timer in memory for each one when it stores it (and, at start, for each pending terminal it reads once), in one loop of the terminal module started with `Routes.Go` ([architecture.md](./architecture.md#how-features-join-the-console)), so none fires after the console closed; when the timer fires and the terminal is still pending, the console writes `terminal.open_failed` with the code `open_expired` (actor `system`) and closes it with `close_reason` `open_expired`. No query runs on a schedule for it.

A `terminal.opened` that arrives for a terminal the console already closed (its open expired, or the owner closed it while `atcd` was opening it) marks it `stray` ([data-model.md](./data-model.md#terminals)), and desired state lists it in `terminal_closes` until `atcd` reports `terminal.closed`, so no shell runs on uncounted.

`atcd` reads `terminals` from desired state and applies each item once (`terminal:<id>` in its journal):

1. If `expires_at` has passed, report `terminal.open_failed` with `open_expired`.
2. If a tmux session on the console's socket has `@lab_terminal` equal to the ID (an `atcd` that stopped after creating it), report `terminal.opened` with its pane.
3. Preflight: tmux on `PATH` (else `tmux_missing`), the directory exists and is a directory (else `cwd_missing`; no `cwd` is the home directory), and the shell is an executable file (else `shell_missing`).
4. Create the session in the call that configures the server, as a launch does ([tmux sockets](#tmux-sockets)), with `new-session -d -P -F '#{pane_pid}' -s term-<id in lowercase> -n shell -x 200 -y 50 -c <cwd> -- /usr/bin/env K=V ... <shell> -l`, then `set-option -t =term-<id>: @lab_terminal <id>` and `set-option -w -t =term-<id>: remain-on-exit off`, so the session ends the moment its shell exits. A tmux failure is `spawn_failed`.
5. Record the terminal in `terminals.json` in the state directory (mode 0600: the ID, the PID and its start time), and report `terminal.opened` with `pid`, `process_started_at`, `tmux_target` (`term-<id>:<window_id>.<pane_id>`), `shell` and `cwd`.

The shell is the owner's login shell from the password database: `getent passwd <uid>`, field 7, on Linux, and `dscl . -read /Users/<user> UserShell` on macOS; else `atcd`'s `SHELL`; else `/bin/sh`. It runs as a login shell (`-l`), so it reads the owner's profile. Its environment is steps 1 to 4 of [Environment](#environment), plus `ATC_MACHINE` and `ATC_TERMINAL_ID`; it has no `ATC_LANE_ID`, `ATC_HANDLE`, `ATC_ROLE` or `ATC_PROJECT`. An `atc` command run in it has a controlling terminal and no session among its ancestors, so the local socket takes it as the owner at a shell ([security.md](./security.md#local-socket)).

**Closing.** `POST /v1/terminals/{id}/close` closes a pending terminal at once (`terminal.closed` with `closed`, the owner as actor), and for an open one sets `close_requested_at`, writes `terminal.close_requested` and raises the revision. Desired state lists it in `terminal_closes` until `terminal.closed` arrives. `atcd` applies it once (`terminal_close:<id>`): `kill-session -t =term-<id>`, which sends the shell and its foreground jobs `SIGHUP`, then `terminal.closed` with `closed`. A session already gone is not an error. Revoking a machine closes its terminals that are not closed with `machine_revoked`, in the revocation's transaction.

**Upkeep.** Every 15 seconds, with the pass over the managed sessions, `atcd` reads `list-sessions -F '#{session_name}\t#{@lab_terminal}\t#{session_attached}\t#{session_last_attached}\t#{session_created}'` on the console's socket once, and for each terminal in `terminals.json`:

- **Gone.** No session with its `@lab_terminal`: `terminal.closed` with `exited`, or `process_gone` when the server itself is gone or the terminal was not seen alive since `atcd` started. Its entry leaves the file.
- **Idle.** No client attached (`session_attached` is 0) and the last attach (`session_last_attached`, or `session_created` for one never attached) is 24 hours old: `kill-session`, then `terminal.closed` with `idle`. Whether a browser holds the terminal decides, not the shell's activity, so a long job in a terminal the owner keeps open is never cut.

An attach relay whose tmux client ends because its terminal's session is gone (`has-session` answers not found) sends `exit` with `session_ended`, which the console closes with `4409`, and `atcd` reports `terminal.closed` with `exited` at once. `atcd` reports each terminal's close once (`terminal_closed:<id>` in its journal).

**Attaching.** A terminal is attached and viewed with the attach relay and the pane view of this spec, with a terminal in place of a lane: the relay item carries `terminal_id` and no `lane_id`, and `atcd` attaches to `=term-<id>:` with `-u -f /dev/null -L codeatc`. The browser routes are `GET /v1/terminals/{id}/attach` and the pane routes under `/v1/terminals/{id}/pane` ([console-api.md](./console-api.md#terminals)). Their checks are those of a session's, with these differences: a terminal that is `pending` is `409 terminal_pending` (the terminal page retries it as it reconnects), one that is `closed` is `409 terminal_closed`, and there is no observed-session confirmation. The relay names the console socket by its label `atc-tower` when the console has no machine-local socket path. Before attaching or typing, `atcd` finds the session by its `@lab_terminal` option on its own socket. A terminal holds at most 4 attach relays, and its relays count toward the machine's 16. A `screen` frame and event carry `terminal_id` instead of `lane_id` and `generation`.

**Discovery.** A shell is not a Claude Code or Codex process, so discovery never reports one. An agent CLI the owner starts in a terminal is an observed session, as one started by hand in any tmux is ([session-discovery.md](./session-discovery.md#tmux-sockets)); its `tmux_target` names the terminal's pane, and stopping it never touches the terminal.

## Files from the browser

The terminal page (release F4) puts a file of the owner's browser on the terminal's machine and types its path at the prompt, the way dragging a file into Claude Code or Codex inserts its path: a photo from a phone's camera, a screenshot pasted into the page, or a file dropped on the screen, for the agent (or the shell) to read. It works for a session's terminal (`/terminal?lane=`) and a machine terminal (`/terminal?terminal=`). One upload of the page is a **file delivery**: up to 5 files, typed together.

**Files.** The rules of message attachments ([messaging.md](./messaging.md#attachments)): at most 5 files, each 1 byte to 10 MiB, of the attachment types, sniffed by the console. The browser uploads each to `POST /v1/attachments`, as the Message dialog does, then asks for the delivery with their IDs.

**The route.** `POST /v1/sessions/{lane_id}/files` and `POST /v1/terminals/{terminal_id}/files` take `{"id", "attachments": [...], "confirm"}` ([console-api.md](./console-api.md#terminals)). `id` is a ULID the browser makes, so a retried request makes one delivery; the same `id` with the same target and files answers `200` with the delivery as it is, and with anything else `409 delivery_id_conflict`. The console refuses, in this order:

| Case | Refusal |
|---|---|
| `id` is not a ULID, or `attachments` holds 0 or more than 5 IDs | `400 invalid` |
| The session or terminal is unknown | `404 not_found` |
| The session ended, has no tmux pane, the terminal is pending or closed, or the machine is unreachable | The attach's refusals: `409 lane_ended`, `409 no_pane`, `409 terminal_pending`, `409 terminal_closed`, `409 machine_unreachable` |
| An observed session without `"confirm": "observed"`: typing into a session the console did not launch needs the confirmation of an interactive attach ([Attach relay](#attach-relay)) | `403 observed_confirmation_required` |
| The machine's current `atcd` did not name the feature `terminal_files` ([worker-protocol.md](./worker-protocol.md#open-a-session-and-negotiate)) | `409 terminal_files_unsupported` |
| An ID is not an upload of the owner that nothing has claimed and that has not expired | `400 invalid` |

Then, in one transaction, it stores the delivery `pending` with `expires_at` 2 minutes ahead ([data-model.md](./data-model.md#file-deliveries)), claims the uploads for it (they are kept 7 days after their upload, as a message's files), writes `terminal.files_requested`, and raises the machine's revision; it answers `202 {"delivery"}` and pokes the hub. Only the owner, through the owner's routes, makes a delivery: no daemon route, `atc` command or MCP tool does.

**`atcd`.** Desired state lists the machine's pending deliveries that have not expired in `file_deliveries`, only for an `atcd` whose features name `terminal_files`, with the pane the attach relay would use (`lane_id` with `generation`, or `terminal_id`; `tmux_socket`, `tmux_console`, `tmux_target`) and each file (`id`, `filename`, `media_type`, `size_bytes`, `sha256`). `atcd` applies each item once (`files:<id>` in its journal):

1. If `expires_at` has passed, report `terminal.files_failed` with `expired`.
2. Fetch each file over its link from `GET /v1/machines/{id}/attachments/{attachment_id}`, which answers a file of a delivery to one of this machine's sessions or terminals, checking its size and SHA-256, into `~/.local/state/atcd/uploads/<delivery id>/<file name>` (mode 0600, the directories 0700; a second file of the delivery with the same name gets `2-` in front, as a message's files do). A file already there that checks is not fetched again. A fetch that fails is tried 5 times, 3 seconds apart and doubling; then `terminal.files_failed` with `fetch_failed`.
3. Find the pane as the pane view does ([Pane view](#pane-view)): on the console's server the session whose `@lab_lane` is the lane, or whose `@lab_terminal` is the terminal, and on another server the row's `tmux_target`. A pane that is gone is `terminal.files_failed` with `no_pane`.
4. Type the paths with `tmux send-keys -l` (literal, so nothing in a name is read as a key), separated by spaces and followed by one, with no Enter: the owner adds words and sends. A path is typed as it is when it holds only letters, digits and `_@%+=:,./-`, and otherwise in single quotes, each `'` written `'\''`, as a shell reads it and as Claude Code and Codex read a dropped path. A failure is `terminal.files_failed` with `type_failed`.
5. Report `terminal.files_delivered` with the number of files and their total size, never their names, paths or contents.

The console settles the delivery on the event (`delivered`, or `failed` with its `code`), which ends its item, and raises the revision. A delivery that is still `pending` at `expires_at` leaves desired state with no write: reading it answers `expired: true`, which the page shows as a failure. Every hour, in the upkeep of message delivery, `atcd` deletes the directories of `uploads/` whose files are 7 days old, as it does for `attachments/`.

**The page.** In control (not read-only), the key bar ends with **Add photo** (`accept="image/*"`, which a phone offers its camera and photo library for) and **Add file** (the attachment types), after Paste, each taking several files. An image pasted into the page (a paste whose clipboard holds files) and files dropped on the screen send at once too; a paste of text stays text. The page checks the count and the sizes first, then shows the progress above the key bar ("Uploading 2 of 3…", "Typing on alpha…"), reads `GET /v1/file-deliveries/{id}` every second until the delivery settles or 2 minutes and 15 seconds have passed, and says "Typed 3 paths. Add a message and press Enter." or the failure, with what to do. The buttons are off, with the reason as their title, while the machine is unreachable or its `atcd` lacks `terminal_files` (its manifest's `features`, as the Terminals panel reads it), and while a delivery is in progress. A read-only terminal hides them with the key bar, and a drop or paste on it does nothing. The pure parts (the checks, the reason, the progress text) are `web/app/termfiles.js`, tested with `node --test web/app`.

## Open questions

These points need a decision or a spike result before implementation.

- Spike S2 must confirm on the pinned CLI versions: `claude auth status`, `codex login status`, that the Codex permission flags and `codex --no-daemon resume` start a thread, and when Codex takes its writer lock and creates its rollout file. Read from `--help` on macOS (Claude Code 2.1.332, Codex 0.177.3): `--session-id`, `--name`, `--permission-mode`, `--resume` and `--fork-session` exist for Claude; `--no-daemon`, `-m`, `--sandbox`, `--ask-for-approval`, `--dangerously-bypass-approvals-and-sandbox` and `resume` exist for Codex, and `--full-auto` does not.
- Interactive attach to an observed session shares your own tmux client's view of that session. Is a read-only default with a confirm step enough, or do you want interactive attach to observed sessions off entirely?

### Slash command input

`atc command` uses a command-marked pane input frame (`command: true`), including commands queued for the coordinator itself. The slash-command name is typed one character at a time, 20 milliseconds apart, so the CLI does not mistake a burst for pasted text; instructions follow in bounded chunks. Unlike ordinary pane text, commands always use literal `tmux send-keys -l` in bounded chunks, never a paste buffer or bracketed paste. Before typing, `atcd` captures the pane and requires an empty recognizable Claude Code (`❯`) or Codex (`›`) prompt; dim provider placeholder text, including one inverse cursor cell immediately followed by dim hint text and an inverse-space cursor cell anywhere in the input, does not count as input. Claude vim NORMAL mode has no mode indicator and cannot reliably be distinguished from default idle before typing. Its history search, either a separate overlay or inline footer state, is unverifiable command input: no Enter is sent, and the attempt is refused as busy. Explicit NORMAL indicators in other layouts are also refused. A nonempty or unrecognized prompt is refused with the frame code `command_input`, telling the caller to clear its input. The console conservatively surfaces that dispatched command refusal as HTTP `409 command_unconfirmed`, since the same frame code can also follow partial typing. A draft consisting only of spaces is still input. It does not erase unsent text. The daemon then types the complete command, waits 700 milliseconds, polls every 50 milliseconds for up to two seconds, and requires exactly the typed text in two consecutive captures before sending a single separate Enter. A recognized partial prefix may continue settling within that bound; other mismatches retain the existing refusal and cleanup rules. If the input cannot be verified, it refuses as `command_input` and sends no Enter. After an idle footer was observed, cleanup sends Escape alone for recognized Claude history search, in its own key call, then polls every 50 milliseconds for a recognizable prompt for up to 500 milliseconds. It never submits during search, even when a matching history entry makes the prompt equal the command. A search-dismissal attempt sends no Ctrl-U; restored nonempty input or a redraw that does not settle is reported for manual clearing. Outside search cleanup, if a recognizable prompt contains input, it sends Ctrl-U in a separate key call, waits at least 50 milliseconds, and captures again to verify emptiness. Escape and Ctrl-U are never bundled in one key call. A running-turn footer (`esc to interrupt` below the lower rule), an unreadable screen, or an unrecognized layout receives no cleanup keys; an input that remains nonempty is reported for manual clearing. This cleanup can also remove concurrent owner input; callers must avoid typing during command delivery. Commands that do not fit the captured input region fail closed. After the single Enter, the daemon only observes the screen, polling every 50 milliseconds for up to three seconds. Submission requires an empty recognized prompt or a recognized running turn (including compaction). No screen can prove Enter was ignored: even an unchanged composer may be processing an accepted command before a permission dialog appears. The daemon never sends another key after Enter, including when search or an unknown layout later returns to the original command. Unconfirmed submission returns the pane frame `command_submit`, surfaced to the caller as HTTP `409 command_unconfirmed`, stating that the command was typed but not confirmed submitted and asking the requester to inspect with `atc screen` and press Enter deliberately with `atc answer -key Enter` if appropriate. No command text is included in the error. A successful acknowledgement, `session.command_sent`, and `session.command_typed` occur only after submission is confirmed. Desired-state commands (`--when-idle`) use the same checks and typing, staying pending until the prompt is empty or the command expires.

A slash-command request is typed and Entered at most once. The pane relay marks command dispatch as ambiguous from the start of its WebSocket write: a failed write, lost acknowledgement, closed relay, or request timeout after that point is not safe to retry. Every post-dispatch failure returns HTTP `409 command_unconfirmed`, with no retry hint, and its serialized message warns that the command may already have been submitted: inspect with `atc screen`, then use `atc answer -key Enter` only if the command text is still there. This warning is in the protocol error detail itself, so HTTP and CLI callers retain it even when nested errors are unwrapped. Own-lane queueing drops such a request and notifies its requester that it may not have been submitted and to check the screen. Failures before dispatch and explicit queue-full refusals can wait and retry; a command-input refusal after dispatch is conservatively dropped because typing may already have occurred.

The recognized input layouts are covered by fixtures derived from styled captures of Claude Code 2.1.353 and Codex CLI 0.172.0. Claude Code's `❯` input lies above a lower horizontal rule; session names in the upper rule and background-task, monitor, vim-mode, permission-mode, custom-status, or queued-message lines outside the input region do not count as unsent input. Codex's unboxed `›` composer may end with a blank line, a metadata line separated by middle dots, and the exact footer `← for agents · ? for shortcuts`; those two footer lines do not count as input. The whole composer before that footer is still checked, including blank-leading multiline drafts. SGR dim placeholders are ignored, but RGB color parameters are colors, never dim attributes. Background-task, monitor, and queued-message variants without real captures are tested as explicitly synthetic structural cases; their positions inside the input region remain refused. Claude history search can replace the screen with Search prompts, or leave the prompt box in place and put a line beginning `search prompts:` or `no matching prompt:` below its lower rule. Both forms are search state regardless of prompt content. The running-turn guard reads the footer and the active spinner/status line (with or without an ellipsis, excluding completed past-tense `for <duration>` statuses) immediately above the Claude input box (skipping its update-notification line); Codex `tab to queue message` also means a running turn. A mention of an interrupt hint in conversation is not a running-turn signal. Additional real Claude captures cover default idle and typed input, vim INSERT, mode-less vim NORMAL and its search overlay, and a busy turn. Cursor variants derived from the quoted review bytes are identified in the fixture README. Recognizing an empty input does not bypass the existing session-state and permission checks.

### Clear input

Clear input is enabled in v0.14.0 after the X6 review fixes. The console release switch defaults to on, and session payloads expose `clear_input: true` so the session page, terminal page, and radar can offer the guarded action. CLI `--clear` and MCP `clear: true` use the same guarded path. Disabling the release switch still returns HTTP `409 feature_disabled` before pane lookup and hides the controls through `clear_input: false`.

The owner's session and session-terminal pages offer **Clear input**, through `POST /v1/panes/{lane_id}/clear`. Observed sessions require `?confirm=observed`, as pane input does. Machine shells have no clear action. Only an idle session qualifies; working, starting, ended, and permission/question states refuse with `409 busy` (or the existing ended/no-pane error).

The pane relay carries `clear: true`, without text, keys, or `command`. The daemon captures the live screen and reuses the slash-command prompt reader. Unknown layouts and running turns refuse without keys. A recognized history-search overlay is dismissed with Escape alone only after an idle footer was observed; an overlay that hides that evidence is refused without keys. Clear accepts a prompt marker only in column zero, within a Claude frame with a rule directly above and a lower rule, or a Codex frame with rules or its known idle footer. An idle footer is required; numbered option rows are refused without keys. Before clearing a draft, End is sent alone and re-captured to move past any cursor tail. If Ctrl+U stalls, Down then End are sent separately and verified before retrying within the cleanup bound, so a cursor on the first line can reach the remaining draft. Removed text is compared by contiguous row prefixes and suffixes and retains newlines between input rows. Ctrl+U is sent alone and re-captured in a loop bounded by twice the captured input rows plus one, capped at 64 attempts. Each attempt must reduce text or input rows; stalled, changed, running, or unrecognized input refuses. The action succeeds only when the recognized input is empty. No Enter is sent. Nonempty input that cannot be verified as cleared refuses for manual intervention. The acknowledgement and HTTP reply include `cleared`, a preview of at most 200 Unicode characters (plus an ellipsis when truncated); an empty preview means the input was already empty or search was dismissed. A partial failure returns the verified removed-text preview alongside its error, through the relay error frame and HTTP error detail; CLI, MCP, and browser error messages display it too. Draft text is never written to events or logs. Avoid concurrent terminal typing during this action. The session page and radar card share the same confirmation dialog and call `LabAPI.clearInput`; the terminal page calls that API after its existing take-control confirmation. All three read the response's `cleared` string and share the same result formatter: `Cleared: <preview>` for nonempty input, otherwise `Input is empty.` Refusals remain in the dialog or terminal status.

### Retention of idle-stopped worktrees

Automatic idle stops set `keep_worktree` in the stop request and desired-state item. The console persists this choice, and the daemon persists it in `launches.json` before signalling. Immediate cleanup, startup cleanup, and daily sweeps keep the worktree and branch, even when clean and pushed, reporting `session.worktree_kept` with reason `retained`. An explicit owner worktree removal still runs the normal checks (or confirmed force removal). Relaunching the lane starts a new retention decision. Ordinary stops keep their existing cleanup policy.

Conditional idle stops are sent only to daemons advertising `idle_worker_stops`, which promises both fresh-state guarding and persistent retention. Older daemons receive no automatic idle-stop item; explicit owner stops are unaffected.
