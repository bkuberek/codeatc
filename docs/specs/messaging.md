# Messaging

Agents send messages to other agents by session, role, or project, on any machine and across providers. The console stores and routes every message, and the recipient machine's `atcd` delivers it, waking the recipient if it is idle. This spec defines addressing, the message lifecycle, delivery for each provider, and the guards against loops and misuse. It covers requirements R9 to R12.

The code lives in four places. `internal/console/messaging` is a `console.Module`: it routes a send, applies the guards, redacts the body, stores one message for each recipient and serves the owner's inbox. `internal/daemon/delivery` is `atcd`'s `daemon.Delivery`: it delivers to the sessions of its machine and watches for their admission. `internal/localapi` and `cmd/atc` carry a send from a shell or an agent to `atcd` (`atc send`, `atc sessions`, `atc inbox`), and `internal/mcpserver` with `cmd/atc` serves the same operations as MCP tools (`atc mcp`).

## Addressing

A message has exactly one address:

| Address | Example | Delivered to |
|---|---|---|
| `lane:<lane-id>` | `lane:01JF3…` | One session |
| `handle:<handle>` | `handle:codeatc-worker-12` | One session, by its handle ([terminal.md](./terminal.md#session-handles)) |
| `name:<session-name>[@<machine>]` | `name:docs-cleanup@beta` | The live session with that provider name; ambiguous names are refused |
| `coordinator:<project>` | `coordinator:ropeshift` | The project's coordinator |
| `<role>:<project>` | `reviewer:ropeshift` | A live session of the project's role (release A7, [roles.md](./roles.md#addresses)) |
| `project:<project>` | `project:ropeshift` | Every live session of the project except the sender |
| `owner` | `owner` | The owner's inbox in the console |

`atc sessions --json` and the MCP tool `atc_sessions` list the addresses an agent can use. The console sends notices but is no address a sender writes (a bare `console` is the handle `handle:console`): a session reaches it by replying to one of its notices ([Replies to notices of the console](#replies-to-notices-of-the-console)).

A question that needs a decision is not a message: a session asks it with `atc_ask`, as an [owner request](./owner-requests.md), which goes to its coordinator or to the owner and comes back as a message whose first line is `[answer <request_id>] <option>`.

The console resolves an address when it stores the message:

- **A bare handle.** An address with no `:` other than `owner` is read as `handle:<address>`, so `atc send --to codeatc-worker-12` works. A handle never holds `:` and is never `owner`, so the reading is never ambiguous.
- **`handle:`** names a session by its handle, live or ended, as `lane:` does by its ID, with the same refusals. An unknown handle is `not_found`.
- **`lane:`** names a lane ID. An ID that is no session is `not_found`. A session that has ended is `lane_ended`. A session cannot message itself (`invalid`).
- **`name:`** matches the session's `title`, which is the provider's name for it (Claude's `name`, Codex's thread name), except for a Codex session the console launched, whose title is the name its launch gave, exactly and then ignoring case. The part after the last `@` is a machine only when it is the name of a machine; otherwise the whole text is the name, so a name may hold an `@`. The sender's own session is never a candidate. No match is `not_found`. More than one is `ambiguous` (409), and the refusal lists `name:<name>@<machine>` and `lane:<id>` for each candidate. A name that two sessions of one machine share stays ambiguous with its machine, and the lane is the way out.
- **`coordinator:`** names a project by its slug. The recipient is the project's live session with the role `coordinator`: the one the project names as its coordinator when several are live, else the only one. That is a coordinator the console launched or a session the owner adopted as one, wherever it runs; adopting and releasing set the role, which `atcd`'s reports never change ([coordinators.md](./coordinators.md#how-the-console-applies-this)). No live coordinator is `not_found`.
- **`<role>:`** (release A7) names a role of the project by its slug and the project by its slug: the role's live session, the oldest when several are live. The prefix is taken as a role only when it is none of the other forms; a project with no such role, and a role with no live session, are `not_found`, and a message never starts one ([roles.md](./roles.md#addresses)).
- **`project:`** names a project by its slug. The recipients are the project's live sessions (not the sender, and not a launch that has not started) that can receive. Each recipient gets a message of its own, and the rows share a `broadcast_id`. A session that cannot receive is skipped, and the answer names it with the reason (`skipped`). A project with no other session that can receive is `not_found`. A reply cannot be a broadcast.
- **`owner`** has no lane. The owner cannot send to `owner`.

A session can receive when `atcd` has a route into it ([Delivery by provider](#delivery-by-provider)): a Codex session with a thread ID; a Claude Code session with a messaging socket that takes messages, or in a tmux pane. A session that is starting is accepted, and the message waits for its first look. One that cannot receive is refused with `undeliverable` (409). The directory shows the same judgement as `can_receive` and `route`; both are the console's reading of what discovery reported, and the delivery tries the routes again when it delivers.

The directory lists, for each live session, its `handle` and the addresses that reach it and no other, best first: `coordinator:<project>` for the project's only live coordinator, `handle:<handle>`, which always works (but is not yet the sender's address in a wrapper line while a machine's `atcd` predates handles, [worker-protocol.md](./worker-protocol.md#desired-state)), `name:<name>` when no other live session has the name, `name:<name>@<machine>` when no other session of the machine has it, and `lane:<id>`, which always works. The first is the address a message from that session carries as its sender ([What the recipient sees](#what-the-recipient-sees)). The first address of a role's only live session is `<role>:<project>` (release A7). The directory also lists the projects with their `project:` and `coordinator:` addresses and their roles (`roles`, each `{"slug", "name", "address", "description", "lifecycle", "live"}`), and the owner's. Each session carries its `context_pct` when a usage snapshot gives one, so a coordinator sees which worker to compact ([coordinators.md](./coordinators.md#tools)).

## Sending

Every entry point sends through the local `atcd`, which identifies the sender:

- **Agents:** the MCP tool `atc_send {to, body, reply_to?, expires_in?, kind?, attachments?}` or the shell command `atc send --to <address> [--reply <message-id>] [--kind instruction|notice|answer] [--expires-in <duration>] [--attach <file>]... [--json] <body>`. `attachments` and `--attach` name files by path ([Attachments](#attachments)). `to` is required unless `reply_to` is set, and then the reply goes to the sender of the message it answers; a reply to a notice of the console goes where [Replies to notices of the console](#replies-to-notices-of-the-console) says. `kind` defaults to `answer` for a reply and `instruction` otherwise. `expires_in` is a duration such as `30m` or `2h`, from 1 minute to 7 days (`168h`), 24 hours by default. A body of `-` makes `atc send` read it from standard input. `atc sessions [--json]` and `atc_sessions` list the addresses.
- **The owner:** the console UI (`POST /v1/messages`, [console-api.md](./console-api.md#messages)), or `atc send` from any shell with a terminal.

`atcd` identifies the sender from the Unix socket's peer process: `SO_PEERCRED` on Linux, `LOCAL_PEERPID` on macOS. It walks up the process tree to the agent process and maps it to its lane. A request from a process that isn't inside a known session is sent as the owner only when it comes from an interactive shell of the user `atcd` runs as. Otherwise it is refused (`forbidden`). Agents can't choose their sender identity. In `atcd`, "an interactive shell" is a process with a controlling terminal, and the walk, its limits and the PID-reuse guard are in [security.md](./security.md#local-socket); the answer to who is asking is `GET /v1/whoami` on the socket (`internal/localapi`), and every sending route starts from it. A session that the console has not given a lane yet cannot send: `atcd` answers `unavailable` with a wait of 5 seconds.

`atcd` forwards the send to the console with its machine credential ([worker-protocol.md](./worker-protocol.md#messages)), and answers the sender with what the console answered. It checks the body first: a body over the limit never leaves the machine. The console verifies the sender against its own rows: a session sends only as a live lane of the machine that forwards the send. A refusal that the sender can act on (`not_found`, `ambiguous`, `undeliverable`, `lane_ended`, `limit_reached` with the time to wait, `forbidden`, `too_large`, `invalid`) passes through as the console said it. A failure of the link (the console unreachable, a refused credential, a stale epoch) is `unavailable` with a wait, and says nothing of its cause.

The sender gives each send an `id`, a ULID that `atc` makes for each call, so that a retry after a lost answer sends once: the console answers a message it already stored with the stored message and `duplicate`. For a project broadcast the ID is the broadcast's, and the recipients' IDs are the console's. A sender may not reuse the ID of another sender's message (`invalid`). `sender_seq` is the console's: one more than the sender's largest, per sender, assigned in the transaction that stores the message.

The body is plain text up to 8 KiB; the console shows it as text, with its URLs as links that open in a new tab ([console-api.md](./console-api.md#web-ui), "Links in messages"). For anything larger, the sender writes it to a file in the repository, or saves it to the project's memory (Engram, when the project has it), and sends a reference. The limit is checked on the body as sent, and again after the console has taken credentials out of it ([Guards](#guards)).

A reply names the message it answers (`reply_to`), which must be a message that was sent to the sender: only the recipient of a message can reply to it (`forbidden`; a reply to the console has the console as its recipient, so nobody replies to it), and the answer joins the thread of the message and moves it to `replied`. A notice of the console is answered as [Replies to notices of the console](#replies-to-notices-of-the-console) says.

## Lifecycle

Messages use RopeShift's states, with one more move:

```text
queued -> at_worker -> handed_off -> admitted -> replied
              |             \-> refused
              \-> refused
queued | at_worker | handed_off -> expired
```

| State | Meaning |
|---|---|
| `queued` | Stored by the console; the recipient's machine hasn't fetched it |
| `at_worker` | The recipient's `atcd` has it |
| `handed_off` | `atcd` passed it to the provider's delivery mechanism |
| `admitted` | The recipient started a turn that contains it |
| `replied` | Answered: a message with `reply_to` set to this one arrived; or, for a message of the owner's inbox, the owner answered it together with others, or closed it without a reply ([Owner inbox](#owner-inbox)) |
| `refused` | Delivery failed permanently, for example because the session ended, or atcd could not fetch its files (`attachment_unavailable`) |
| `expired` | Not admitted before `expires_at` (default 24 hours) |

`at_worker` to `refused` is the one move that RopeShift's table lacks. In RopeShift the worker handed a message to a channel the moment it took it, so a message that reached `refused` had always been handed off. Here `atcd` takes a message first and tries the routes after, and a session that no route reaches must end its message, so `refused` follows `at_worker` too.

Each message records `from_kind`, `from_id`, `sender_seq` (increasing per sender, used to drop duplicates), `kind` (`instruction`, `notice`, `answer`), `thread_id`, and timestamps for every transition. The console shows threads and their states.

Who moves a message: the console creates it (`queued`), expires it (`expired`, `timed_out`), settles it when its session ends (`generation_ended`: `queued` and `at_worker` expire, `handed_off` is refused), moves its parent to `replied` when a reply is stored, and moves a message of the inbox to `replied` when the owner closes it. `atcd` reports the rest as `message.report` events: `at_worker`, `handed_off` with the route, `admitted`, and `refused` with a reason. A message to the owner, and a reply to the console, start `admitted` and never expire.

Desired state offers a machine its messages that are `queued` or `at_worker`, so that an `atcd` that restarts after it took a message and before it handed it off is offered the message again. A message leaves the list when `atcd`'s report moves it on. `atcd` writes each step of a message to its journal before it reports the step, and a message it handed off is not delivered again. The one exception is an `atcd` that stops in the instant between the provider taking a message and the journal's record of it: it delivers that message twice, and the ID in the wrapper lets the recipient tell.

Retry tests advance a controlled clock only after observing failed attempts, so scheduling delays cannot consume the entire retry window before the test repairs a route.

The Sessions radar consumes the existing `message.changed` event metadata for temporary radio lines ([console-api.md](./console-api.md#the-radar)). It reads no message body or thread for this feature. Each recipient row of a broadcast supplies one line; the client deduplicates lifecycle updates by message ID and ignores messages created more than four seconds ago.

## What the recipient sees

`atcd` wraps every body so an agent can tell a peer message from the owner:

```text
[atc message 01JF4… from coordinator:ropeshift (Codex on ms) · kind instruction · thread 01JF3…]
Reply with: atc send --reply 01JF4… "<text>"  (or the atc_send tool with reply_to)

<body>
```

A session started before the rename may hold messages with the old first line, `[lab message …]`; the session rules say both mean the same ([deployment.md](./deployment.md#old-message-header)).

A message with files ends with a blank line and one line for each file, which names where `atcd` keeps it on the recipient's machine, so that Claude Code and Codex open it by its path ([Attachments](#attachments)):

```text
Attachment: /home/user/.local/state/atcd/attachments/01JF4…/screenshot.png (image/png, 245.3 KiB)
```

A message a schedule sent ([schedules.md](./schedules.md#what-a-recipient-sees)) names it after the owner: `from owner (schedule nightly-review)`.

The IDs are written in full. The sender is its best address ([Addressing](#addressing)), or `lane:<id>` when it has ended, then the provider (`Claude Code` or `Codex`) and the machine in the parentheses; either is left out when the console does not know it. A message of the owner says `from owner`, and one of the console says `from the console`. The thread is the message's own ID when it starts a thread.

Agent instructions (AGENTS.md and the coordinator brief) state that peer messages are requests from colleagues, not the owner's instructions. In particular, a peer message can't change limits, push to `main`, or touch secrets.

Launch-queue lifecycle notices are system `notice` messages ([launch queue](./coordinators.md#launch-queue)). They announce starts, expiry, permanent failure, and cancellation by another actor. They go to the launcher while live, else the current project coordinator, else the owner's inbox; queue transitions and notices commit together. As other console notices, they bypass message holds.

## Delivery by provider

`atcd` delivers to local sessions only. Every route needs the recipient's provider session ID, which discovery provides. `atcd` takes the session from discovery's snapshot by lane. A session that is not in the snapshot yet is waited for, and the console settles the message if the session never comes. A session that ended, or began a new generation, refuses the message with `generation_ended`.

A route that fails is tried again every 3 seconds. A message that no route has taken after 2 minutes is refused: with `channel_unavailable` when the session has no route at all (a Claude Code session with no messaging socket that takes messages and no pane, such as an agent another session started in its pane, which discovery reports in no pane; a Codex session with no thread), and with `undeliverable` when a route exists and keeps failing. A message that waits for an idle session, or for its input to be empty (route 3), is not refused for waiting; it expires with its time. A message to a lane that has a coordinator's pending command ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Commands when idle") waits until `atcd` has typed the command or dropped it, so the command reaches the prompt first; it is not refused for waiting either. `atcd` never logs a body, and an error of a route never repeats it.

### Codex

`atcd` runs:

```bash
codex queue --thread <thread-id> --message "<wrapped body>"
```

The text is one argument of the command, so no shell reads it. `atcd` finds `codex` as it finds the provider CLIs ([worker-protocol.md](./worker-protocol.md#heartbeat)).

Verified on December 13, 2026, with Codex CLI 0.177.3: an idle interactive session, even one started with `--no-daemon`, picks up the queued message and starts a turn within about 30 seconds. The command exits after queueing. `atcd` marks the message `handed_off` when the command succeeds, and `admitted` when the session's rollout shows a `UserMessage` item containing the message ID.

A busy session receives the message when its current turn ends (spike S5, December 13, 2026, Codex CLI 0.177.3, `--no-daemon` TUI): a message queued 15 seconds into a 60-second turn started a new turn in the same second the first turn's `task_complete` was written. Codex never injects a queued message into a running turn. The queue ID that `codex queue` prints does not appear in the rollout; the queued text arrives as an `event_msg` `item_completed` record whose `item.type` is `UserMessage`, followed by `task_started`. `atcd` therefore finds the atc message ID inside the wrapped body, which it does anyway.

A Codex worker in a long turn would therefore not know that a coordinator wrote to it until the turn ends. The Codex sessions `atcd` launches carry a `PostToolUse` hook that tells them mid-turn ([Waiting messages](#waiting-messages)).

### Waiting messages

A message **waits** for its session from the moment `atcd` has it until a turn admits it: while it is pending (not handed off yet, for instance while discovery has no thread for the session), and after its handoff until its admission. `atcd` knows this from the delivery's memory, so the answer touches neither its journal nor the console's database.

`atc inbox` lists the messages that wait for the session the command runs in, by ID, sender (as the first line of the wrapped body names it) and kind, and says which are handed off and arrive when the current turn ends; `--count` prints their number and `--json` the list. `atcd` answers `GET /v1/waiting` on its local socket with `{"messages": [{"id", "from", "kind", "handed_off"}]}` for the calling session's lane and generation, and refuses a caller that is no session with a lane with `forbidden`. The sender and kind of a message handed off before a restart of `atcd` are not known, and it is listed by ID.

`POST /v1/waiting` answers the same, but only the messages that no earlier `POST` for the session listed, and marks them listed, in memory. `atc inbox --codex-hook` makes that call, with a limit of 2 seconds, and is the `PostToolUse` hook of the Codex sessions `atcd` launches ([terminal.md](./terminal.md#launch-command)). Codex runs it after every tool call and gives it the call on standard input, which it reads and ignores. When a message waits that no notice named, it prints Codex's hook output with the notice as `hookSpecificOutput.additionalContext`, which Codex adds to the turn for the model:

```text
[atc] An atc message waits for this session: 01JF4… from coordinator:demo (Claude Code on alpha) · kind instruction. Codex delivers atc messages only when the current turn ends. If one may change what you are doing, finish the step you are on and end your turn to receive it.
```

With several, it says `[atc] <n> atc messages wait for this session:` and names each, separated by `;`. It prints nothing when nothing new waits, and nothing when `atcd` is not running, refuses, or is slow; it always exits 0, so it never fails a tool call. Each message is named once, with no second reminder however long the turn goes on; a restart of `atcd` forgets what was named, so a message waiting across a restart may be named once more. A session whose launch reported `notice_hook_untrusted` has no hook, and gets no notice ([terminal.md](./terminal.md#launch-command)). The notice holds no body: the message itself still arrives when the turn ends, through `codex queue`, as the one admission the console counts.

A tool call costs one connection to `atcd`'s socket and a map read under the delivery's lock. Nothing is written anywhere. Verified on December 22, 2026, with Codex CLI 0.172.0 (`--no-daemon` TUI, in tmux): the hook ran after each tool call, and the model quoted the notice in the same turn.

### Claude Code

Spike S1 (December 13, 2026, Claude Code 2.1.332 on macOS, scratch sessions in tmux) tested three routes. Each woke an idle session within about 1 second, in bypass-permissions mode and in default mode alike:

| Route | Bypass mode | Default mode | Needs |
|---|---|---|---|
| Messaging socket | Delivered, about 1 s | Delivered, about 1 s | Nothing installed |
| `asyncRewake` hook | Delivered, about 1 s | Delivered, about 1 s | The hook in the session's settings |
| `tmux send-keys` | Delivered, about 1 s | Delivered, about 1 s | A tmux pane and an idle session with an empty input |

On Linux (ms, Claude Code 2.1.346), the socket route woke an idle session in about 2 seconds. The socket there is `/run/user/<uid>/cc-socks/<pid>.sock`, so `atcd` always takes the path from the registry file.

`atcd` uses them in this order:

1. **Cross-session messaging socket.** Each live session's file `~/.claude/sessions/<pid>.json` names a `messagingSocketPath` (`/tmp/cc-socks/<pid>.sock`). `atcd` connects, writes one line, and closes:

   ```json
   {"type":"user","message":{"role":"user","content":"<wrapped body>"}}
   ```

   The auth line `{"type":"auth","token":"…"}` is optional on macOS and Linux, so `atcd` never reads the session's `*.key` file or token. A message with no sender fields names no permission mode. Up to 2.1.349 it was delivered at once in both permission modes. From 2.1.353, with `crossSessionInbound` unset, a session that bypasses permission prompts holds it for the owner's approval, and every worker `atcd` launches bypasses them; a session that prompts still takes it at once. So each machine sets `"crossSessionInbound": "accept"` in `~/.claude/settings.json`. The session shows the message as "Another Claude session sent a message". Claude Code closes a connection that sends no complete line within 30 seconds, so `atcd` connects only when the message is ready. A message that arrives during a turn is read between tool calls, so this route also reaches busy sessions. It needs nothing installed and works for sessions in plain terminals. `atcd` writes only to a path that is a socket owned by its own user. The text is the wrapped body as a JSON string, with no escaping of `<`, `>` and `&`. A session whose `crossSessionInbound` setting is `hold` or `refuse` doesn't receive it; `atcd` falls back to the next route. None of the tested versions writes that setting into the registry file, so `atcd` reads it from the file when a version does (session discovery reports it as `messaging.cross_session_inbound`) and takes a session that names none as `allow`. Unverified: where Claude Code keeps the setting if the registry does not, and whether `hold` closes the connection or keeps the line. The line format is not documented: it comes from Claude Code's own debug log message. The fixtures in spike S2 pin the version, and `atcd` warns on untested versions (once for each session, in its log).
2. **An `asyncRewake` hook.** A command hook with `"asyncRewake": true` runs in the background. When it exits with code 2, its standard error wakes an idle session as hook feedback. In the spike, a `SessionStart` hook and a `Stop` hook that both wait for a message and then exit 2 woke the session, and the `Stop` hook rearmed after each turn. Claude Code enforces the hook's `timeout` (default 600 seconds) on `asyncRewake` hooks, so the hook exits 0 before its timeout and rearms at the next `Stop`; a session that stays idle past the timeout is unreachable by this route until its next turn. That limit makes it the fallback, not the main route. It would be installed globally, in each machine's Claude Code settings, only if the socket route proves unreliable. **`atcd` does not implement this route.** What the hook would wait for (a spool directory, a FIFO) is not specified, and it is useless until something installs the hook, so building the `atcd` side now would be a guess. `claude_hook` stays a valid `delivered_via` value, and the route is added when the socket proves unreliable on the real machines.
3. **Typing into the tmux pane.** `tmux send-keys -l` with the wrapped body, then `Enter` as a separate key, only when the session's state is `idle`. This is the last fallback. It never types into a busy session or one waiting for a permission, and never after unsent text: before typing, `atcd` captures the pane, and when it shows a recognized Claude Code (`❯`) input that holds text (Codex sessions never reach this route: theirs is `codex queue`) (the owner's draft, or a slash command whose submission was not confirmed, [terminal.md](./terminal.md#slash-command-input)), including a composer scrolled past its frame (`↑ N more` on its upper rule or `↓ N more` on its lower one) whose text cannot be read whole, the message waits as for a busy session, since Enter would submit the draft and the message as one prompt. A screen the reader does not recognize is typed into as before. The first time a message waits for this reason, `atcd` reports `message.waiting` with the reason `input_not_empty` ([data-model.md](./data-model.md#event-catalog)), and the console sends the owner a notice naming the message and the session and asking to submit or clear the text (Clear input), and, when a session sent the message to another session, a notice to that sender. The owner is told once per unsent input, not per message: `atcd` marks the first message to wait for it (`new_draft`), which is the one with no other message to that session already waiting for its input, and the console sends the owner a notice only for that one. The wait ends when its messages are delivered or expire, so a later draft is told again. Each sender is told of its own message. Neither notice holds the message's text or the input's. The message is delivered once the input is empty, or expires. For a managed session on the console's socket, `atcd` takes the pane of the tmux session whose `@lab_lane` is the lane, not the target of discovery's row, which can lag a rename by a few seconds ([terminal.md](./terminal.md#session-naming)). `atcd` uses the restricted `Observer` of `internal/tmux` on the session's tmux socket, which drops control characters but the line feed and the tab, and refuses text over 12 KiB. The state is read from discovery's snapshot at the moment of typing.

`atcd` records which route delivered each message (`delivered_via`).

### Admission

`atcd` finds out that a session started a turn on a message by reading what the provider wrote after the handoff:

- **Claude Code:** the session's transcript, `~/.claude/projects/<working directory>/<session ID>.jsonl` (the working directory encoded as Claude Code names its project folders, else any project folder that holds a file of that name), has a record of type `user` whose message content holds the message ID.
- **Codex:** the session's rollout, `~/.codex/sessions/YYYY/MM/DD/rollout-<time>-<thread>.jsonl`, has an `event_msg` record whose payload is an `item_completed` of a `UserMessage` item that holds the message ID.

The file's size at the moment of delivery is where `atcd` starts reading, so a line from before the delivery never admits a message, and a quotation of the ID in an assistant record, a tool result or an attachment is no admission. `atcd` polls every second, reads at most 1 MiB at a time and only whole lines, and reports `admitted` with the route (`delivered_via`), so a handoff whose report was lost still shows its route. The watch goes on for 10 minutes after the message expires, because the console lets an `expired` message be admitted late, and ends with the session. It survives a restart of `atcd`: the journal holds where each message was handed off and from which offset to read. `atcd` warns once, in its log, when it cannot find the file of a message that it handed off, because that message could never be seen admitted.

### Sessions in plain terminals

Sessions without tmux can receive messages only through routes 1 and 2 (Claude) or `codex queue` (Codex). The console shows when a session can't receive messages. A Codex session that `atcd` did not launch has no notice hook: it learns of a message only when its turn ends, though `atc inbox` in it lists what waits.

## Guards

The console enforces limits before routing:

| Guard | Default | Effect when exceeded |
|---|---|---|
| Messages from one sender to one target | 20 in 10 minutes | Refused with an error to the sender (`limit_reached`, with the time to wait); an owner notice |
| Messages within one project | 300 per hour | New messages are held as `queued`; an owner notice |
| Broadcast (`project:`) | 5 per sender per hour | Refused (`limit_reached`, with the time to wait) |
| Body size | 8 KiB | Refused (`too_large`) |

- **Who is counted.** The first and third limits bind sessions: the owner types at human speed, and the console's own notices are its own. The project limit counts every message to a session of the project.
- **A broadcast** is checked against the per-target limit for each recipient: one over its limit is skipped, and named in the answer, and a broadcast whose recipients are all over it is refused.
- **Held means:** the message is stored and stays `queued`, and desired state leaves it out until the hour has room. A message is held when it ranks past the 300th message of its project within the last hour, oldest first, so held messages are offered in the order they were sent as the hour passes. The console looks every 30 seconds while a project is at its limit, and once more after it is not, and tells the machines that have queued messages in it to read desired state again; at its start it tells every machine with a queued message, because what it held before may have been freed while it was down. A held message that is not freed in time expires like any other.
- **Owner notices.** A refusal by the per-target limit, and a message that the project limit holds, put a message of the console (`from_kind` `system`, kind `notice`) in the owner's inbox, naming the sender and the target or the project. The same guard raises one notice for the same sender and target (or project) in 10 minutes, however often it trips.
- **Credentials.** Before it stores a body, the console replaces text that has the shape of a credential with `[redacted:<kind>]` ([security.md](./security.md#secrets-in-data) lists the shapes), and the answer says `redacted`. The size limit is checked again on what is stored, because a placeholder can be longer than the secret it replaces.

The project kill switches in [coordinators.md](./coordinators.md) also hold every message from the paused project's coordinator and workers: a message stays `queued` and out of desired state while its sender is a coordinator or a worker of a paused project, or a coordinator while hands-off is on, and the machines are told when the switch goes off. A message *to* a paused project is not held.

## Attachments

A message carries up to 5 files, decided with the owner for v0.2.3, so that the owner can send a phone's photo or screenshot to a session and a session can send a file to the owner or to another session.

| Rule | Value |
|---|---|
| Files per message | At most 5 |
| Size of a file | 1 byte to 10 MiB |
| Types | `image/png`, `image/jpeg`, `image/webp`, `image/gif`, `image/heic`, `text/plain`, `text/markdown`, `text/html`, `application/pdf` |
| Kept by the console | 7 days after the upload; an upload that no send names within 1 hour is deleted |
| Kept by `atcd` | 7 days after the fetch |

The type is the content's: the console sniffs the first 512 bytes of every file (Go's `http.DetectContentType`, and the `ftyp` box for HEIC) and never takes the type a client names; `atcd` sniffs too before a file leaves the machine. Markdown and HTML are text, so two rules refine a sniffed `text/plain` by the file's name (release A2): a name that ends in `.md` or `.markdown` is `text/markdown`, and one that ends in `.html` or `.htm` is `text/html`. Content that sniffs as `text/html` is `text/html` whatever its name. Neither rule makes a file more dangerous than its content: a `text/html` file is only ever run in the sandbox of [HTML artifacts](#html-artifacts), and every other route serves it as a download. A file name is kept as its last path element, without control characters, separators or a leading dot, at most 128 bytes (`protocol.SanitizeFilename`).

A file goes up before the send that names it. The uploader is recorded, and a send attaches only uploads of the same sender that no message has yet (`invalid` otherwise), so the attachment IDs of the send are the console's answer to the upload:

- **The owner** picks files in the Message dialog or the reply box of the inbox (the phone's camera or photo library, any file, or an image pasted into the form). The browser uploads each to `POST /v1/attachments` ([console-api.md](./console-api.md#messages)) and sends the message with their IDs in `attachments`.
- **A session** (or the owner at a shell) names files by path: `atc send --attach <file>` (repeatable) or the `attachments` of `atc_send`. `atc` makes each path absolute against its own directory, and the upload records that absolute `source_path` (the given path, before resolving symlinks) for owner-only link resolution. This metadata is optional: atcd and the link writer omit paths with control characters, invalid UTF-8, or more than 2,048 bytes before forming multipart headers; the console drops overlong metadata without rejecting the file. `atcd` checks the file ([Attachment paths](#attachment-paths), [security.md](./security.md#attachments)): a regular file it can read, within the limits above, of an allowed type, and none of the places and names the check refuses. A refusal names the file and why, and nothing leaves the machine. `atcd` uploads the files over its link ([worker-protocol.md](./worker-protocol.md#attachments)) as the sender of the send, and forwards the send with the IDs the console gave.

The terminal page uploads files the same way for a file delivery, which types their paths at a session's or a machine terminal's prompt instead of sending a message ([terminal.md](./terminal.md#files-from-the-browser)); its files follow the rules of this section, and `atcd` keeps them in `~/.local/state/atcd/uploads/<delivery id>/`.

The console attaches the files when it stores the message, in the same transaction. A project broadcast gives each recipient's row its own attachment rows (new IDs, the same bytes, hard-linked), so that each message owns its files.

**Delivery.** The messages item of desired state lists each message's files (`id`, `filename`, `media_type`, `size_bytes`, `sha256`). Before it tries a route, the recipient's `atcd` fetches each over its link from `GET /v1/machines/{id}/attachments/{attachment_id}`, which the console answers only for a message to a session of that machine, checks its size and SHA-256, and keeps it at `~/.local/state/atcd/attachments/<message id>/<file name>` (mode 0600, the directories 0700; a second file of the message with the same name gets `2-` in front). The wrapped body then ends with a line for each file ([What the recipient sees](#what-the-recipient-sees)). A file already there that checks is not fetched again, so a retry or a restart costs nothing. A fetch that fails is tried 5 times, 3 seconds apart and doubling; then the message is `refused` with the reason `attachment_unavailable`, because a recipient never gets a message without the files it names. `atcd` deletes the directory of a message 7 days after it fetched the files, in the hourly upkeep of the delivery.

### Attachment paths

One check in `atcd` (`attachpath.Check`, release A2) decides which files a session may send, for `atc send --attach` and `atc_send`'s `attachments` and for `atc_ask`'s `files` ([owner-requests.md](./owner-requests.md#files)). It resolves symbolic links and refuses (`403 forbidden`, naming the path and the rule) when the path as given or its real path is:

- inside a directory a launch's `add_dirs` may never name ([terminal.md](./terminal.md#launch-options)): `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube`, `~/.docker`, `~/.claude`, `~/.codex`, `~/.config`, `~/.local/state/atcd`, `~/.local/share/atc-tower`, their names before the rename (`~/.local/state/labd`, `~/.local/share/lab-console`), `~/.local/share/keyrings` or `~/Library/Keychains`. One exception, for a send only: a file `atcd` itself fetched for a message it delivered (`~/.local/state/atcd/attachments/<message id>/`), so a session can pass on a file it was sent;
- a secret-looking name: `.env` or `.env.<anything>`, `*.key`, `*.pem`, `auth.json`, `.credentials.json`, or `id_*` (SSH keys, public ones included);

compared ignoring case on macOS. Then it requires a regular file, opens the real path with `O_NOFOLLOW` and checks that the open file is the one it checked (device and inode), so a link changed in between is refused. A send's files were refused before release A2 only for `*.key`, `auth.json`, `.credentials.json`, `~/.claude/sessions/` and `atcd`'s state directory; the wider list is a change, named in the [upgrade notes](./deployment.md#what-owner-requests-change). These are rules against a mistake, not a boundary against an agent, which the [trust model](./security.md#trust-model) rules out.

### HTML artifacts

An HTML file (`text/html`), such as a prototype a worker built, is shown running, so the owner can try it, and it never runs with the console's origin: it could otherwise read the owner's session cookie, call the owner API, or change the page around it.

- **Its own route.** `GET /v1/attachments/{id}/artifact` serves a `text/html` attachment for running ([console-api.md](./console-api.md#messages)); any other type is `404 not_found`. It is an owner route (the owner's session cookie, as for every file). `GET /v1/attachments/{id}` keeps serving every file, HTML included, as a download (`Content-Disposition: attachment`) under its sandboxing policy.
- **A sandbox by header.** The answer carries `Content-Security-Policy: sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' data: blob:; style-src 'unsafe-inline' data: blob:; img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'none'; frame-src 'none'; worker-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'`, so the document's origin is opaque even when it is opened in a tab of its own: no cookie, no storage, no access to any other document of the console. `sandbox allow-scripts` without `allow-same-origin` is the line that matters; the fetch directives add a second one: the page loads nothing from anywhere, the console included, and opens no connection, so a prototype must be self-contained (inline scripts and styles, `data:` and `blob:` resources).
- **And by frame.** The UI shows it in `<iframe sandbox="allow-scripts" src="/v1/attachments/{id}/artifact" referrerpolicy="no-referrer" loading="lazy">`, 480 pixels high, with "Open in a tab". The attribute holds for whatever the frame loads next, so a navigation the artifact makes inside its frame stays sandboxed, and the request it makes goes without the cookie (`SameSite=Strict`, from an opaque origin) and gets `401`. Without `allow-top-navigation`, `allow-popups` and `allow-forms`, it cannot move the console's page, open a window or submit a form. The UI listens to no `message` event, so a `postMessage` from the frame reaches nothing.
- **The other headers:** `Content-Type: text/html; charset=utf-8`, `Content-Disposition: inline` with the file name, `X-Content-Type-Options: nosniff`, `Cross-Origin-Resource-Policy: same-origin`, `Referrer-Policy: no-referrer`, `Permissions-Policy: camera=(), microphone=(), geolocation=(), usb=(), serial=(), hid=(), payment=(), clipboard-read=()`, and `Cache-Control: private, max-age=86400, immutable`, as every file.
- **One set of headers.** `console.ArtifactHeaders` writes them, for this route and for the file browser's artifact route ([files.md](./files.md#html-artifacts)), which differs only by `Cache-Control: no-store`.
- **What still holds.** An attacker who could bypass both the header and the frame would still meet `SameSite=Strict` (no cookie from an opaque origin), the Origin check (`Origin: null` refused on every `POST` and WebSocket upgrade), and no CORS header on any owner route (an answer it cannot read).

A browser test proves it ([console-api.md](./console-api.md#tests-of-the-ui)).

**Retention.** A job of the messaging module runs every 10 minutes: it deletes the attachment rows whose time is up, with their files, then any file of the directory that no row names and that is older than an hour (a row deleted with its message, or an upload whose send failed). A message outlives its files: the inbox shows a message whose files are gone without them.

## Owner inbox

Messages to `owner` appear in the console's inbox. Each is unread until the owner reads it (`read_at`): the inbox marks what it shows read, `POST /v1/inbox/read` marks some or all, and the Inbox tab carries the count of unread messages as its badge, which the browser reads again whenever the live feed brings a `message.changed`. The console marks `kind=instruction` messages from coordinators that need an answer, for example a supervised-launch approval: `needs_answer` is true while such a message is `admitted`, and the owner's reply, or closing it, moves it to `replied`; the inbox counts them as `awaiting`. The owner answers in the UI or with `atc send --reply`; the answer is a message from the owner to the coordinator's lane, in the same thread. The request of a launch approval that is still pending is one exception: a reply reaches the coordinator like any other, and leaves the request `admitted`, because only the approval's decision answers it. The decision then moves it to `replied` with the outcome and sends the coordinator its notice ([coordinators.md](./coordinators.md#how-the-console-applies-this)), which waits for an admitted request, so a reply before the decision can't keep the coordinator from learning the outcome. The message of an open owner request is the other: a reply reaches its sender and leaves the message `admitted`, because only one of the request's options answers it, and the request's outcome settles it ([owner-requests.md](./owner-requests.md#messages-of-a-request)). A notice of the console is answered as [Replies to notices of the console](#replies-to-notices-of-the-console) says: its reply goes to the session the notice is about, or to that session's coordinator.

A message of the inbox waits for the owner while a session sent it and nothing has answered it (`admitted`). The owner often answers a session in its terminal, so the inbox offers three ways to end the wait, and only the first sends anything:

- **Reply.** The answer is a message to the session, in the thread, as above.
- **Mark answered.** The owner answered elsewhere. `POST /v1/inbox/mark` with `as` `answered` moves the message to `replied` with no reply and writes `message.marked_answered`.
- **Dismiss.** No answer is needed: `as` `dismissed` does the same and writes `message.dismissed`.

A mark names up to 100 messages and answers a result for each: `marked`; `unchanged`, for a message `replied` already, however it got there, for which nothing is written; `skipped`, for a notice of the console, or the request of a launch approval that is still pending, which only the approval's decision answers ([coordinators.md](./coordinators.md#how-the-console-applies-this)); and `not_found`. Both events name the owner as actor. The inbox shows how the owner closed each message (`resolution`, read from those events), as "answered elsewhere" or "dismissed".

**Answering several messages at once.** The owner selects up to 50 messages of the inbox that one session sent and writes one answer (`POST /v1/inbox/reply`). The console sends one message to that session: a reply to the newest of them, in its thread, whose body starts with a line that names every message it answers, oldest first and in full (`Answers 01JF4…, 01JF5…`), then a blank line and the owner's text. It is the owner's send like any other, with the same checks of the address, redaction, size limit (the line counts), files and delivery. The send, its files and the move of every selected message to `replied`, with the answer as its `reply`, commit in one transaction: a refusal sends nothing and moves nothing. The messages must come from one session, and none may be a notice of the console or a pending approval's request (`invalid`); a session that has ended is `lane_ended`. A selected message that is `replied` already stays as it is, and a retry with the same `id` sends once.

**Owner requests in the inbox.** An [owner request](./owner-requests.md) and the inbox message that carries it are separate things. The request is a row of `owner_requests` with states of its own, and only one of its options, chosen on the Approvals page, answers it. The message is how the request reaches the inbox, and the console moves it to `replied` when the request is answered, expires or is canceled. None of the three ways above answers a request. While the request is open (its message is `admitted` and carries `request_id`), a mark skips the message (`skipped`) and an answer together refuses it (`invalid`), as for a pending approval's request; a reply to it is a message like any other and leaves the request open. Once the request is closed its message is `replied`, so a mark finds it `unchanged`. A request has no dismiss of its own: an asker offers an option such as "Not now" when waiting is a real answer, and expiry closes the rest.

The inbox and the threads filter by project (the messages from or to its sessions, and those addressed to `project:<slug>` or `coordinator:<slug>`), by session (the messages it sent or was sent) and to unread only, in any combination, and page with a cursor. The UI keeps the filter in the page's address (`#/inbox?project=lab&unread=1`), so a filtered view can be linked, and remembers it in `localStorage`. A session's page and a project's page each show their threads with the same filters, and a session's page has a button to message it. [console-api.md](./console-api.md#messages) lists the routes. Open question: whether to push notifications to the owner's phone, and how.

## Replies to notices of the console

The console sends notices (`from_kind` `system`, kind `notice`) to sessions and to the owner's inbox. Every message a session receives says "Reply with: atc send --reply <id>" ([What the recipient sees](#what-the-recipient-sees)), and a notice is answered the same way, with no address: who replies decides where the reply goes.

**A session's reply goes to the console.** `atc send --reply <notice-id> <text>`, or `atc_send` with `reply_to` and no `to`, stores a message of the session addressed to `console`: in the notice's thread, with no lane, `admitted` at once and never expiring, and it moves the notice to `replied`. Nothing delivers it and nobody replies to it. It is no message of the owner's inbox: the inbox, its unread and awaiting counts, the threads' counts and the owner's alerts ([notifications.md](./notifications.md)) leave it out. The threads, the session's page and the radar (a message "to tower") show it, so the owner reads it in the notice's thread. The console reads what it needs from it: a coordinator's reply in the thread of an idle-worker warning keeps the worker ([coordinators.md](./coordinators.md#idle-worker-safeguard)). Only a notice explicitly marked `notice_kind=acknowledgement` (the idle-worker grace warning, or another notice that asks the session to reply) rewrites a reply addressed to `owner` to the console. Other notices keep `--to owner --reply <notice-id>` in the owner's inbox, so escalations are not lost. Routing uses the stored kind, never a text match. The CLI and MCP answer plainly when a reply is recorded with the console, not the owner's inbox; to reach the owner for an acknowledgement notice, send without `--reply`. A reply that names any other address goes there, in the notice's thread, as any reply does; a project broadcast is still refused.

**The owner's reply goes to the session the notice is about.** A notice in the owner's inbox names the session it is about (`about_lane_id`, [data-model.md](./data-model.md#messages)), or none, and the console, never the client, chooses the reply's recipient from it:

- a coordinator: that coordinator;
- a session a coordinator launched (a worker or an on-demand role, whose `coordinator_lane_id` names another session): that coordinator; if it has ended or is gone, the project's current live coordinator, only in the same project. If none exists, Reply stays off with the reason. The button title and dialog name the fallback recipient and explain that the launching coordinator has ended or is gone;
- any other session (one the owner started, an observed session, a standing role): that session.

The reply is a message of the owner to that session, in the notice's thread, sent with Reply in the inbox (`POST /v1/messages` with `reply_to` and no `to`, [console-api.md](./console-api.md#messages)) or with `atc send --reply <notice-id>` from the owner's shell, and every rule of an owner's send applies: redaction, the size limit, files, the project's hourly hold and delivery. The recipient never saw the notice, so the body starts with `Re: the console's notice <id> to the owner`, then the notice's text with `> ` before each line, at most its first 2 KiB, then a blank line and the owner's text; the quote counts toward the 8 KiB (`too_large`). The reply moves the notice to `replied`, and a replied notice takes another reply; a retry with the same `id` sends once. A reply that names its own `to` is `invalid`. A notice about no session is `invalid`, and a recipient that is gone is `not_found`, one that has ended `lane_ended`, and one that cannot receive `undeliverable`; a gone or ended launching coordinator with no live same-project fallback is `lane_ended`. The inbox shows Reply off with the same reason (`notice_reply`).

Each notice of the owner's inbox is about one session or none:

| Notice | About | The owner's reply goes to |
|---|---|---|
| A worker ended without a stop request ([coordinators.md](./coordinators.md#unrequested-ends)) | The worker | Its coordinator, falling back to the same project's current live coordinator |
| A message waits because the session's input holds unsent text ([Delivery by provider](#delivery-by-provider)) | The session whose input waits | Its coordinator (with the same-project fallback), else the session; the dialog warns that its input holds unsent text and must be cleared in the terminal first |
| A queued slash command was not confirmed ([coordinators.md](./coordinators.md#how-the-console-applies-this)) | The session it was typed into: the worker, or the coordinator that asked for itself | Its coordinator (with the same-project fallback), else the session |
| A session sent more than 20 messages to one target ([Guards](#guards)) | The sender | Its coordinator, else the sender |
| A session reached its limit of owner requests ([owner-requests.md](./owner-requests.md#limits)) | The asker | Its coordinator, else the asker |
| A queued launch started, when the notice comes to the owner ([coordinators.md](./coordinators.md#launch-queue)) | The session that started | Its coordinator (with the same-project fallback), else the session |
| A standing session (the coordinator or a standing role) ended too often to restart, failed to launch for a cause a restart cannot fix, or ended after the owner adopted it | That session | That session, which has ended: Reply is off until it runs again |
| A project reached its hourly message limit ([Guards](#guards)) | No session | Nobody: Reply is off |
| A queued launch expired, failed or was canceled, when the notice comes to the owner | No session | Nobody: Reply is off |
| A schedule failed, was skipped by a limit or missed runs ([schedules.md](./schedules.md#firing)) | No session | Nobody: Reply is off |

## Agent Mail

The owner decided on December 13, 2026 (decision D3) to keep MCP Agent Mail out of the first release, for these reasons:

- **A second inbox.** The console's message store already gives durable threads with delivery states, and Beads tracks ownership. Agent Mail would duplicate both.
- **No wake mechanism.** Agent Mail agents poll for mail, so an idle recipient is not woken. The console's delivery routes above do that.
- **Context cost.** It adds 47 MCP tools to every session's context.
- **License.** Its license is "MIT + OpenAI/Anthropic Rider", which has not been reviewed.
- **What it offers that the console lacks.** Advisory file leases and Git-archived threads.
- **When to revisit.** If workers collide in shared checkouts. Because the console has one message store, Agent Mail can be added later as another transport.

## Outbound owner alerts

New owner messages create notification outbox references in their source transaction under [notifications.md](./notifications.md). Request and approval copies are excluded. Read or closed inbox items are suppressed before each delivery attempt. Admission alone is never attention.

## Open questions

- The `asyncRewake` hook route (above): its `atcd` side is built if the socket route proves unreliable on the real machines.
- Where Claude Code keeps `crossSessionInbound`, and what a session that holds or refuses does with the line.
- Whether a Claude Code session that has been handed a message by its socket and does not admit it within a few seconds should get the message again through its pane. The delivery does not do this, because a message that was only slow would arrive twice.
