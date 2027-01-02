# Owner requests

An owner request is a question a session asks that needs a decision it cannot make itself: a design choice, an approval, or a check of something only a person can see, such as a physical device. The asker gives 2 to 6 short options, and may attach files it snapshots when it asks (a screenshot, a PDF, a markdown note, an HTML prototype); the answer is one of the options, with an optional comment. A worker's request goes first to its coordinator, which answers it or escalates it to the owner; a coordinator's own request, and the request of a session with no coordinator, goes to the owner directly. Whatever reaches the owner appears on the Approvals page, next to the launch approvals, and the owner answers it there with one click. The answer comes back to the asker as an atc message in the request's thread.

The code is a console module, `internal/console/requests` (a `console.Module`): the owner's routes, the machine routes `atcd` forwards the tools to, the expiry timer, and the hooks that escalate or cancel a request when its coordinator or its asker goes away. The store writes each move of a request with its messages and its event in one transaction (`internal/store/requests.go`), with `CreateMessage` as the coordinators module writes an approval's inbox message, so a request's messages are ordinary messages: delivered, held and kept as [messaging.md](./messaging.md) says; the module redacts what it stores first, as a send does. The shapes are checked by one function in `internal/protocol` (`protocol.CheckRequest`), which `atc`, `atcd`'s socket and the console all call. Release A2 of [proposal 0002](../proposals/0002-schedules-handles-terminals.md#owner-requests).

## A request

| Field | Rule |
|---|---|
| `id` | A ULID that `atc` makes for each call, so a retry after a lost answer asks once (as a message's `id`). It is also the `thread_id` of every message of the request |
| `question` | 1 to 500 bytes of UTF-8 plain text, no control character (one line) |
| `options` | 2 to 6 labels, in the order given; each 1 to 64 bytes of UTF-8, no control character, no leading or trailing space, and distinct from the others ignoring case |
| `detail` | Optional; markdown, at most 6,000 bytes of UTF-8, no control character but the line feed and the tab |
| `kind` | `decision`, `approval` or `check`. It sets the card's label and the Approvals page's filter, and nothing else: every kind is answered, routed and limited the same way |
| `files` | Optional; at most 5 paths on the asker's machine, snapshotted by `atcd` when it asks and stored as attachments ([Files](#files)) |
| `expires_in` | A duration from 1 minute to 7 days (`168h`); 24 hours by default. The request's `expires_at` is fixed when it is made; an escalation does not move it |
| `item` | Optional; the tracker item the request is about, as the tracker names it (a unit's ID, or an [owner item](./work.md#owner-items) such as `Paid runs cap`): 1 to 200 bytes of UTF-8, one line, no control character. The console does not check it against the tracker; the Work page attaches the open request to the item it names ([work.md](./work.md#owner-requests-on-an-item)) |

The console takes credentials out of the question, the options, the detail, a comment and a note before it stores them, as it does for a message's body ([messaging.md](./messaging.md#guards)), and checks the sizes again on what it stores (`413 too_large`). The limits keep the message that carries a request under the 8 KiB of a message body: 500 + 6 × 64 + 6,000 bytes, an escalation note of at most 800, and at most 400 bytes of the console's own lines.

### States

```text
at_coordinator -> at_owner -> answered | expired | canceled
at_coordinator -> answered | expired | canceled
```

| State | Meaning |
|---|---|
| `at_coordinator` | Waiting on the asker's coordinator |
| `at_owner` | Waiting on the owner: escalated by the coordinator or the console, or asked of the owner directly |
| `answered` | Final: an option was chosen (`answer_index`, `answered_by`) |
| `expired` | Final: no answer before `expires_at` |
| `canceled` | Final: the asker canceled it (`cancel_reason` `asker`), or its session ended (`asker_ended`) |

Every move is a conditional update (`WHERE state IN ('at_coordinator', 'at_owner')`, and the state the move starts from), so of two answers, or an answer and the expiry, the first wins and the other finds the request closed (`409 request_closed`).

## Who asks, and where it goes

Only a session with a lane asks. `atcd` identifies the caller from the socket's peer process, as for a send ([messaging.md](./messaging.md#sending)): the owner at a shell is refused (`403 forbidden`, "the owner answers requests and asks none"), and a session the console has not given a lane yet gets `unavailable` with a wait of 5 seconds.

The console routes the request when it stores it, in this order:

1. **To the coordinator** (`at_coordinator`) when the asker has the role `worker` and a coordinator launched it (`coordinator_lane_id` is set), or, from release A7, holds one of its project's roles, whoever launched it ([roles.md](./roles.md#who-may-do-what)), and a live coordinator that can receive messages (`can_receive` of the [directory](./messaging.md#addressing)) answers for it: for an asker with a stream ([data-model.md, "Workstreams"](./data-model.md#workstreams)), the stream's own live coordinator (slice W3 of [proposal 0012](../proposals/0012-workstreams.md)), as `coordinator:<slug>/<stream>` resolves it, when one is live and can receive; otherwise, and for an asker without a stream, the project's, as `coordinator:<slug>` resolves it (a stream's coordinator is never the project's). The request records that coordinator's lane in `coordinator_lane_id`; it is the one coordinator that may answer or escalate it.
2. **To the owner** (`at_owner`) otherwise: a coordinator's own request, a worker the owner or a schedule launched, a `driven` session, an observed session (with or without a project), and a worker whose project has no live coordinator that can receive (a worker of a stream whose own coordinator and project's coordinator are both missing or cannot receive).

A coordinator's request never goes to another coordinator, and no request goes to another project.

## Messages of a request

Every message of a request carries its `request_id` (a column of `messages`) and joins the thread whose ID is the request's. The console writes them; none is a send of the asker or the coordinator, so the per-sender and broadcast guards do not count them (the ask's own limit below does), while the project's hourly limit and a kill switch hold them like any message ([messaging.md](./messaging.md#guards)).

| When | Message | From | To | Kind |
|---|---|---|---|---|
| Asked, to the coordinator | The request, with its ID as the message's ID | the asker's lane | the coordinator's lane | `instruction` |
| Asked, to the owner | The request, with its ID as the message's ID | the asker's lane | `owner` | `instruction` |
| Escalated | The request, with the coordinator's note or the console's reason | the asker's lane | `owner` | `instruction` |
| Escalated | `[escalated <request_id>]` | the console | the asker | `notice` |
| Answered | `[answer <request_id>] <option>` | the coordinator's lane, or the owner | the asker | `answer` |
| Answered by the owner while the request named a coordinator | `[answer <request_id>] <option>`, a copy | the console | the coordinator, when it is live | `notice` |
| Expired | `[expired <request_id>]` | the console | the asker, and the coordinator while the request was `at_coordinator` | `notice` |
| Canceled by the asker while `at_coordinator` | `[canceled <request_id>]` | the console | the coordinator | `notice` |

The first line of each body is fixed, so an agent can match it: `[<word> <request_id>]`, where the word is `request`, `escalated`, `answer`, `expired` or `canceled`; for `answer` the rest of the line is the chosen option, exactly as the asker wrote it. Each body ends with a line feed after its last line.

**The request** (to the coordinator, or, with `approvals_in_inbox` on, to the owner's inbox):

```text
[request 01JH2… · decision · expires 2026-12-22T14:00Z]
Which store should the cache use?

Options:
1. Postgres
2. SQLite

Detail:
<detail, as the asker wrote it>

Escalated by coordinator:codeatc: <note>
Answer with atc_answer_request (request_id 01JH2…, option: one of the labels above), or pass it to the owner with atc_escalate. A reply with atc send does not answer it.
```

`Detail:` and its text appear when there is a detail. The `Escalated by` line appears only in the owner's copy of an escalated request, and reads `Escalated by the console: <reason>` for a request the console escalated (the reasons are under [Escalation](#escalation)). The last line appears only in the coordinator's copy. The time is UTC, to the minute.

**The answer:**

```text
[answer 01JH2…] SQLite
Answered by the owner.
Comment: <comment>
```

The second line is `Answered by the owner.` or `Answered by coordinator:<slug>.`; the `Comment:` line appears when the answerer gave one. The coordinator's copy of the owner's answer is the same body. The other bodies are their first line and a sentence: `The coordinator passed your request to the owner.` (`The console passed your request to the owner.` when the console escalated it), `No answer came before <expires_at>.`, and `The asker canceled it.` (`The asker's session ended.` for `asker_ended`).

**Settling the request's messages.** When a request is answered, expires or is canceled, the console moves its messages to the coordinator and to the owner that are `admitted` to `replied`, with the outcome in `reply`, as it does for an approval's inbox message ([coordinators.md](./coordinators.md#how-the-console-applies-this)). A message still on its way is delivered as usual; a coordinator that answers it late gets `409 request_closed`, and it also has the notice of the outcome. A plain reply to a request's message (`atc send --reply`, or the owner's reply box) is a message like any other: it reaches the sender and does not answer the request, and while the request is open it leaves the message `admitted`, so the request's outcome still settles it and the inbox still counts it as waiting ([messaging.md](./messaging.md#owner-inbox)).

**A request is not its inbox message.** With `approvals_in_inbox` on, the inbox's mark answered, dismiss and answer together close messages, not requests ([messaging.md](./messaging.md#owner-inbox)): while a request is open, a mark skips its inbox message (`skipped`) and an answer together refuses it (`invalid`), and once it is closed the message is `replied` with the outcome. The owner closes a request only by choosing one of its options. A request's messages are messages in every other way too: a lane's pending command ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Commands when idle") holds them back at the lane's `atcd` until it is typed, as it holds any message.

**Where an approval shows.** A request that waits on the owner and a launch approval ([coordinators.md](./coordinators.md#how-the-console-applies-this), "Autonomy") show on the Approvals page and nowhere else: the owner decides them there, and no message of the owner's inbox carries them, so the Inbox has nothing to dismiss and its counts (`unread`, `awaiting`) leave them out, while the badge of Approvals counts them ([the badge](#the-approvals-page)). The console runtime setting `approvals_in_inbox` (a boolean, off by default, on the Settings page as "Also show approvals in the Inbox", `GET` and `PATCH /v1/settings`) brings the copies back: with it on, the console writes the messages of this spec and of the launch approval as it did before the setting existed, and every rule below about "the owner's copy" and "the inbox message" holds. The setting decides when a request reaches the owner or an approval is asked, in the transaction that writes it, from the stored row: a request or approval that has its copy keeps it when the setting goes off, and one that has none gets none when it goes on.

The launch approval card shows the repository (or home repository), role and lane served, permission mode and project default, inherited stream, machine, provider and model, with the inbox setting off too. The coordinator's outcome notice is claimed once by an update of `noticed_at`, so concurrent decision handlers and the supervisor send one notice.

- **What the setting leaves alone.** The requests' other messages are the same: the coordinator's message of a request at `at_coordinator` (and its settling when the request escalates or closes), the asker's notices (`[escalated]`, `[expired]`, `[canceled]`), the answer that comes back to the asker and to the coordinator, and the coordinator's notice of how a launch approval ended. Messages that are not approvals (notices of the console, a session's plain messages to the owner, a coordinator's instruction) stay in the inbox. The push notification of a request that reaches the owner and of a pending approval does not depend on an inbox message: its job is written with the request or the approval, it stays active until the request or approval is decided, expires or is acknowledged ([notifications.md](./notifications.md#sources-and-attention)), and the owner reading an inbox message ends it only when that message exists.
- **Turning it off.** When the setting is off, the console settles the copies that still wait: each message of the owner's inbox that is `admitted`, sent by a session, and is the copy of a pending approval (the message with the approval's ID) or of a request `at_owner` (the message with the request's `owner_message_id`, or the request's own ID) moves to `replied` with the reply "Moved to the Approvals page." and is marked read (`read_at`); no message is deleted, and no approval or request changes. Hiding a copy does not count as the owner reading it and never suppresses its pending push. The `PATCH` that turns the setting off settles copies in the settings transaction before it answers, and the expiry sweep (every 5 seconds) does it for any copy that is left, which is how an upgrade from a release that wrote the copies cleans the inbox at the first sweep. A settled copy is a `replied` message like any other: it stays readable in the inbox's history and the decision later settles nothing more.

## Tools and commands

| Tool | `atc` | Who | Does |
|---|---|---|---|
| `atc_ask {question, options, detail?, kind, expires_in?, files?, item?}` | `atc ask [--json] --kind <kind> --option <label> --option <label> [...] [--detail <text> \| --detail-file <file>] [--file <path>]... [--expires-in <duration>] [--item <id>] <question>...` | Any session with a lane | Asks; answers at once with the request's ID and where it went. The answer arrives later as a message |
| `atc_answer_request {request_id, option, comment?}` | `atc request answer [--json] [--comment <text>] <request-id> <option>...` | The request's coordinator | Answers a request that waits on it |
| `atc_escalate {request_id, note?}` | `atc request escalate [--json] [--note <text>] <request-id>` | The request's coordinator | Passes a request that waits on it to the owner |
| `atc_cancel_request {request_id}` | `atc request cancel [--json] <request-id>` | The asker | Cancels its own open request |

`--detail-file -` reads the detail from standard input. `atc` makes the request's ID; the MCP tool's handler does too, so neither the agent nor the owner gives one. `atc ask` prints the request's ID and where it went, and `--json` the console's answer. The tool descriptions in `internal/mcpserver` tell an agent to ask only for what its task and its instructions do not settle, to give options that each lead somewhere it can act on (an option such as "Not now" when waiting is a real answer), to go on with other work or end its turn after asking, and to read the answer from the message whose first line is `[answer <request_id>]`.

**`note`** (escalate) and **`comment`** (answer) are plain text: a note at most 800 bytes, a comment at most 2,000, with no control character but the line feed and the tab.

**`option`** must be one of the request's labels: exactly, else ignoring case. Anything else is `400 invalid`, with a message that lists the labels. The stored answer is the label as the asker wrote it, and its index.

## Files

`files` (`--file`, repeatable) names files the owner or the coordinator should see with the question. `atcd` takes a snapshot of each when the session asks, so the reader sees exactly what was asked about, whatever happens to the file afterwards.

| Rule | Value |
|---|---|
| Files per request | At most 5 |
| Size of a file | 1 byte to 10 MiB |
| All the files of a request | At most 25 MiB |
| Types | The types of message attachments ([messaging.md](./messaging.md#attachments)): `image/png`, `image/jpeg`, `image/webp`, `image/gif`, `image/heic`, `application/pdf`, `text/plain`, `text/markdown` and `text/html`, sniffed from the content |

**Paths.** `atc` sends each path as written. `atcd` reads a relative path against the asking session's working directory, the `cwd` its discovery snapshot holds for the lane (not the directory `atc` runs in, so `atc_ask` and `atc ask` agree), and takes an absolute path as it is. A path is refused (`403 forbidden`) when the path as given or its real path is refused by the shared check of attachment paths ([messaging.md](./messaging.md#attachment-paths)): every place a launch's `add_dirs` may not name, and every secret-looking file (`.env` and `.env.*`, `*.key`, `*.pem`, `auth.json`, `.credentials.json`, `id_*`), compared ignoring case on macOS.

**The snapshot**, for each path, in this order:

1. Resolve symbolic links (`filepath.EvalSymlinks`) and check the given path and the real path against the refusals; a missing file is `400 invalid`.
2. `lstat` the real path: a regular file only (`400 invalid` for a directory, a device, a socket or a FIFO), at most 10 MiB (`413 too_large`).
3. Open the real path one directory at a time from the root, each with `O_NOFOLLOW` relative to the one before, `fstat` the open file, and require the device and inode of step 2, so a file or a directory above it swapped between the check and the open is refused (`400 invalid`, "the file changed while it was read"). Each directory on the way is compared by device and inode with the refused places, so another spelling of one (another case on macOS, or the `/System/Volumes/Data` firmlink) is `403 forbidden` too.
4. Read at most 10 MiB and one byte, sniff the type, and compute the SHA-256. A type off the list is `400 invalid`.

When every file passed, and their total is at most 25 MiB (`413 too_large`), `atcd` uploads them in one call as the asker ([worker-protocol.md](./worker-protocol.md#attachments)) and forwards the ask with the IDs the console gave. A refusal names the path and the reason and sends nothing. `atcd` keeps no copy.

**Storage.** The console claims the uploads for the request (`attachments.request_id`) in the ask's transaction: they are the request's own files, which the Approvals page shows. The message to the coordinator gets copies with new IDs and the same bytes, hard-linked, as a broadcast does, so the coordinator's `atcd` fetches them like any message's files; a message of the owner's inbox that carries the request shows the request's own files, so an escalation, which the console may make inside the transaction that ends a coordinator, copies no file. The asker's snapshot is what everyone sees. Every row of a request keeps its file until 7 days after the request's `expires_at`, so the files outlive the request's last chance of an answer by a week; retention then deletes them as any attachment ([messaging.md](./messaging.md#attachments)).

**The live file.** A code span in the detail that holds a path links to the file in the project's Files view (release F2), read against the asker's working directory on the asker's machine, so the owner can open the file as it is now, and the files beside it ([files.md](./files.md#links)). The tool's description asks for paths as code spans.

## Checks

**Ask**, in this order:

1. **Shape** (`atc`, `atcd`'s socket and the console): `400 invalid`, or `413 too_large` for a size; more than 5 files is `400 invalid`.
2. **The files**, in `atcd`, before anything leaves the machine ([Files](#files)): a refused path is `403 forbidden` and any other failure `400 invalid` or `413 too_large`, naming the path and why. `atcd` then uploads the snapshots and forwards the ask with their attachment IDs. The owner at a shell has no session and so no working directory: `atcd` reads none of its files and forwards the ask, which the console refuses at step 3.
3. **The caller** is a session with a lane, live on the machine that forwards the request ([worker-protocol.md](./worker-protocol.md#common-rules)): the owner at a shell is `403 forbidden`; another machine's or an unknown lane `403 forbidden`; an ended one `409 lane_ended`.
4. **The ID.** A request the same asker made with the same ID answers `200` with the stored request and `duplicate: true`; another asker's ID is `400 invalid`.
5. **The limit** of the lane ([Limits](#limits)): `429 limit_reached`, with the reason and, for the hourly limit, `retry_after_ms` and `Retry-After`.
6. **The attachments** are uploads of this asker that nothing has claimed (`400 invalid`), at most 5 and 25 MiB together (`413 too_large`).
7. **Redaction**, then the sizes again on what is stored (`413 too_large`).
8. **One transaction**: the caller (step 3) read again, then the request ID (step 4: a request a concurrent call of the same ask stored is answered as a duplicate, before the limit counts it, and one of another asker is refused as in step 4), then the limit (step 5), with the same refusals; the **routing** ([Who asks](#who-asks-and-where-it-goes)) and the message's size on it (`413 too_large`); then the request's row, its attachments claimed, its message with copies of them, and `request.created`. Every write transaction of the store takes the events lock first, so these reads see every end, `/clear` and ask committed before it, and an end, `/clear` or escalation committed after it sees the request: an asker that ended in the meantime is refused (`409 lane_ended`) rather than left an open request its end's cancel missed; a request never waits on a coordinator that ended, nor on a generation it left; and two asks of one lane never pass the limit together. The answer is `201 {"request_id", "thread_id", "state", "to", "expires_at", "redacted"}`, where `to` is `coordinator:<slug>` or `owner` and `redacted` appears when set.

Kill switches do not refuse an ask: asking changes nothing, and the messages it makes are held while the asker's project is paused or, for a coordinator, while hands-off is on ([messaging.md](./messaging.md#guards)). A request is never canceled by a switch, by `manual`, or by archiving a project.

**Answer and escalate** (a coordinator), in this order:

1. **Shape**: `400 invalid`.
2. **The caller** is a live session of the forwarding machine: the owner at a shell is `403 forbidden`, with the message `answer requests on the console's Approvals page: an agent can pass for the owner here`. The reason is decision A13's ([architecture.md](./architecture.md#open-decisions-of-phase-a)): `atcd` takes a caller with a terminal and no session above it for the owner, an agent can fake that, and an answer is the owner's decision acting on another agent.
3. **The request** exists (`404 not_found`), and the caller is its coordinator: `coordinator_lane_id` is the caller's lane (`403 forbidden` otherwise; the asker included).
4. **The state.** A final request is `409 request_closed`, with its outcome; one `at_owner` is `409 request_escalated`.
5. **For an answer, the option** matches a label (`400 invalid`).
6. **One transaction**: the request's update, its messages ([Messages of a request](#messages-of-a-request)), and `request.answered` or `request.escalated`. The answer is `200 {"request_id", "state", "option"}` (`option` for an answer only).

Paused and hands-off do not refuse an answer or an escalation; the answer's message to the worker is held like any message of a paused project's coordinator.

**Cancel** (the asker): the shape; the caller (the owner at a shell `403 forbidden`); the request exists (`404 not_found`) and the caller is its asker (`403 forbidden`); it is open (`409 request_closed`). Then one transaction: the update, the coordinator's notice when it was `at_coordinator`, and `request.canceled`. `200 {"request_id", "state": "canceled"}`.

**The owner's answer** (`POST /v1/requests/{id}/answer`, the browser only): the owner's session and the Origin ([security.md](./security.md#sign-in-and-sessions)); the shape (`400 invalid`: an `option` or a `choice`, not both; `choice` is `approve` or `deny`; `source` is absent or `notification`); with `source: "notification"`, the `notification_actions` setting is on (`403 forbidden`); the request exists (`404 not_found`) and is open (`409 request_closed`); the option matches (`400 invalid`), or, for a `choice`, the request is of kind `approval` and its two options map to approve and deny (`400 invalid` otherwise), and the choice names the option that maps ([notifications.md](./notifications.md#answering-from-an-alert)). A Web Push alert's Approve and Deny buttons send a `choice` with `source: "notification"`; the Approvals page and the Work page send an `option`. The owner may answer a request in either open state: one `at_owner`, and one still `at_coordinator`, which the owner sees under On coordinators on the Approvals page and may settle in the coordinator's place (the coordinator then gets the copy of the answer). No route, `atc` command or MCP tool answers a request as the owner outside the browser.

## Limits

Per asking lane, counted from `owner_requests` in one query on `owner_requests_asker` when it asks, and counted again in the ask's transaction ([Checks](#checks), step 8):

| Limit | Value | Refusal |
|---|---|---|
| Open requests | 3 (`at_coordinator` or `at_owner`) | `429 limit_reached`, "3 requests wait for an answer: cancel one or wait for one" |
| Requests made | 10 in the last hour, whatever became of them | `429 limit_reached`, with `retry_after_ms` and `Retry-After` until the oldest of the hour is an hour old |

The values are constants of the module (`maxOpenRequests`, `maxRequestsPerHour`), not settings. The first refusal of a lane by either limit puts one notice of the console in the owner's inbox, naming the lane, and at most one per lane per hour, as the messaging guards do; a refusal in the ask's transaction writes its notice after the rollback, in a transaction of its own. A coordinator's escalations are not limited: each escalates a request its workers' limits already counted.

## Escalation

A coordinator escalates with `atc_escalate`: the request moves to `at_owner` with `escalated_by` its lane, `escalated_at` and the note, its copy goes to the owner's inbox with the note when `approvals_in_inbox` is on ([where an approval shows](#messages-of-a-request)), and the asker gets the `[escalated]` notice.

The console escalates by itself (`escalated_by` `system`) every request `at_coordinator` whose coordinator can no longer answer, in the transaction that makes it so, with one update on `owner_requests_coordinator` that writes only when such a request exists:

| Reason | When |
|---|---|
| `coordinator_ended` | A generation of the coordinator's lane ends (an end, a stop, a `/clear`, a restart by the console): a message it had not read is refused with `generation_ended`, and a fresh conversation does not know the request |
| `coordinator_changed` | The coordinator is released, the project adopts another, or the project goes to `manual`; for a stream's coordinator (slice W3b of [proposal 0012](../proposals/0012-workstreams.md)), the stream's coordinator is released, replaced or let go. A change of the project's coordinator leaves the requests at a stream's coordinator alone |
| `undelivered` | The request's message to the coordinator is `refused` (the coordinator never had it) |

The owner's copy reads `Escalated by the console: the coordinator ended before answering.`, `… the project's coordinator changed.` or `… the request could not be delivered to the coordinator.`

## Expiry and the asker's end

**Expiry.** The module keeps the open requests' `expires_at` in memory, in a min-heap of `(expires_at, id)`, filled by one read of `owner_requests_open` at start; a new request is pushed, and an answered or canceled one removed. One timer, a loop started with `Routes.Go` ([architecture.md](./architecture.md#how-features-join-the-console)), sleeps until the earliest instant, at most 60 seconds at a time, comparing the wall clock with the heap when it wakes, as the schedules' timer does ([schedules.md](./schedules.md#timer)); no query runs while it waits. When requests are due, each expires in its own transaction with a conditional update (one an answer closed in between changes nothing), its notices, its messages settled and `request.expired`.

**The asker's end.** When the asker's lane ends (`ended`, not a new generation), its open requests are canceled (`asker_ended`) in the transaction that ends it, with one update on `owner_requests_asker` that writes only when such a request exists, and the coordinator of one `at_coordinator` gets the `[canceled]` notice. A new generation of the asker keeps its requests: the answer goes to the lane as it is then, and the `[answer]` line names the request, so a resumed or compacted worker can match it.

## Routes

The owner's routes (`internal/console/requests`, [console-api.md](./console-api.md#owner-requests)):

| Route | Does |
|---|---|
| `GET /v1/requests` | `{"requests": [...], "at_owner": N, "at_coordinator": N, "next": "<cursor>"}`, oldest first. `state`: `open` (the default: `at_owner` and `at_coordinator`), `closed` (`answered`, `expired` and `canceled` together), one state, or `all`; `closed_since` (epoch milliseconds) adds the requests closed since then to the open ones, and with `state=closed` keeps only those closed since then, which the Approvals page asks for the last 7 days (its Decided tab); `project`, `lane` (the asker, a lane ID or a handle), `kind`, `limit` (100 by default, at most 1000) and `cursor` filter and page. `at_owner` is what the Approvals badge adds to the pending approvals |
| `GET /v1/requests/{id}` | `{"request": ...}` |
| `POST /v1/requests/{id}/answer` | `{"option", "comment"}`, or `{"choice", "source"}` from an alert's button: `200 {"request"}`. `400 invalid`, `403 forbidden` (an alert's answer while `notification_actions` is off), `404 not_found`, `409 request_closed` |

A request in JSON is its row, with `item` when it names one, and with `asker` and `coordinator` as parties (a session's handle, best address, provider, machine and `ended` when not live, as a message's parties are, [console-api.md](./console-api.md#messages)), `project` (the slug, or absent), `options` (the labels), `answer` (`{"option", "index", "comment", "by": "owner"|<party>, "at"}`, when answered), `escalation` (`{"by": "system"|<party>, "reason", "reason_text", "note", "at"}`, when escalated; `reason_text` is the console's sentence for its own escalations), `cancel_reason`, and `attachments`, the request's own files, each with `url` and, for HTML, `artifact_url`.

The machine routes `atcd` forwards the tools to are in [worker-protocol.md](./worker-protocol.md#owner-requests): `POST /v1/machines/{id}/requests`, and `POST /v1/machines/{id}/requests/{request_id}/answer`, `/escalate` and `/cancel`, each with `epoch` and `from`.

## The Approvals page

The Approvals page (`#/approvals`, `web/app/approvals.js` and `approvals.css`; proposal [0016](../proposals/0016-messaging-and-approvals.md), slice S2) is a queue beside the decision. It shows the owner requests and the launch approvals ([coordinators.md](./coordinators.md#autonomy-levels)) as one queue of decisions.

**Desk (1024 px and wider).** One frame the height of the window: the queue at the left (420 px), the open decision at the right. The head holds the title, one line under it ("5 wait for you", and in red "· 1 expires within the hour" when any does), and a search of the questions (the question, the asker's handle, the project and the item). Choosing a row opens it in the pane and changes the address (`#/approvals?request=<id>`, `?approval=<id>` for a launch approval, with `show=` and `kind=` when they are not the defaults) without drawing the page again. When the page opens, the pane shows the entry the address names, else the queue's first.

**The queue's bar.** Three tabs, each with its count: **Waiting on you** (requests `at_owner` and pending launch approvals), **On coordinators** (requests `at_coordinator`), **Decided** (requests answered, expired or canceled and launch approvals decided, in the last 7 days); on a phone they read For you, Coordinators and Decided. Under them the kind chips All, Decisions, Approvals (the requests of kind `approval` and the launch approvals), Checks. The queue is sorted by expiry, soonest first, so what is about to expire is at the top; Decided shows the latest first.

**A queue row** is a link to the entry's page (`#/approvals/<id>`), which a desk opens in the pane instead: the kind as a coloured tag (Decision blue, Approval green, Check violet, Launch amber), the project's chip, the item's shared task chip in both the row and decision pane (its ID, a link to the item on the project's Work page, `#/projects/<id>/work?item=<item>`), the expiry ("in 38m", red under an hour, amber under six, else muted), the question in the display face, the asker's mark (its role's shape in the project's colour: a coordinator's station, a worker's dot, a reviewer's or planner's hexagon, a driven session's square) and handle, "via <handle>" for an escalation, and small thumbnails of up to three files (an image's picture, else its type). A decided row shows its outcome ("✓ 90 days", Approved, Denied, Expired, Canceled).

**The decision.** From the top: the tags and the expiry; the question (26 px, display face); "Asked by <handle>" (a link to its session), how long ago, and its role, provider (`Claude Code`, `Codex`) and machine, with `ended` when its session is gone; for an escalated request a quote "Escalated by <handle>" with the coordinator's note, or "Escalated by the console" with its reason; the detail, rendered as safe markdown ([below](#rendering-the-detail)) and whole, because the pane scrolls; and "Attached · N files" with the files. The files show as the message views show attachments ([console-api.md](./console-api.md#web-ui)) until the artifact viewer (slice S3) draws them as cards that open the viewer; `LabApprovals.hooks.openFile` is where the viewer opens a file beside the question.

**The answer never scrolls away.** On a desk the decision's footer stays at the bottom of the pane while the rest scrolls: "Your answer", a comment box (optional, at most 2,000 bytes), one button per option in the asker's order, each with its number (1 to 6) and all of the same weight, so no option looks like the default, and one line that says what goes to whom ("Your choice and comment go to <handle> in the request's thread."). Pressing an option answers at once, with the comment when one is written: one click, no confirmation, because each option is the asker's own and the answer is a message, not an action of the console. While the answer is on its way the options are off; a refused answer shows its message in the footer and turns them on again, except a refusal that closes the request (`409 request_closed`: someone answered first, or it expired), which keeps them off. A request that waits on a coordinator has the same footer under the line "Waiting on <handle>. You can answer in its place."

**Keys.** While focus is anywhere in the decision but not in a field (the comment), the keys 1 to 6 move focus to that option, and Enter presses the focused option as any button. No single key answers, so a stray key sends nothing.

**A launch approval** is a row and a decision like a request: the question is the launch ("Launch a Claude Code worker on beta for EX-22", or "Relaunch <handle> as generation N"), the asker is the coordinator that asked, what the owner approves is under the asker as facts: the machine, the provider, the model and effort, the role and the lane it serves, the repository (or the directory, or the home repository when it names none; a role launch runs in the role's home), the branch, the permission mode, the stream (a lead's, or the one a role launch inherits from the session it serves, the request's `inherited_stream` when it has one, the display name of that stream), the folders, the mode, the name, whether it queues when blocked, and the launch options, the detail is the prompt in mono, and the options are Approve and Deny, of the same weight, with the comment as the decision's note. Approve starts the launch (or queues it, as the toast says) and Deny cancels it, through `POST /v1/approvals/{id}/approve` and `/deny`.

**Answered.** Once decided, the footer gives way to the outcome: "Answered: <option>" (with "(by <handle>)" for a coordinator's answer), how long ago, and a box "What <handle> received" with the answer message as the asker gets it ([above](#messages-of-a-request)); "Expired without an answer", "Canceled by the asker" and "Canceled: the asker's session ended" otherwise. A launch approval says Approved, Denied, Expired without a decision or Canceled, with its note. The pane keeps an entry the owner just answered open, though its tab no longer lists it.

**Phone and tablet (narrower than 1024 px).** The queue is the page; a row opens the decision as its own page (`#/approvals/<id>`, titled Decision, with the top bar's back button), with the answer at its end. An address that names an entry (`#/approvals?request=<id>`) rewrites to `#/approvals/<id>` and opens its page; on a desk `#/approvals/<id>` opens the entry in the page's pane. An address of an entry the lists do not hold (decided more than 7 days ago) reads it on its own, a request from `GET /v1/requests/{id}` and a launch approval from `GET /v1/approvals/{id}`; one the console does not know (neither route has it: it never existed, or it was removed) shows "Not found" and says it may already have been answered, and never stays on Loading. A read that fails for another reason shows its error.

**What the queue reads.** The page never hides what waits: it reads every open request (`state=open`, following `next` until it is gone, so no page cap) and every pending launch approval, so the tab Waiting on you and the badge count the same. The closed history is read apart from the open queue: the requests closed in the last 7 days (`state=closed&closed_since=`, following `next`) and the launch approvals settled in the last 7 days, newest first (`GET /v1/approvals?closed_since=&order=desc&limit=1000`), so a console with a long approval history still shows its latest decision. A read that fails shows its error beside what the others read; an empty tab never stands for a read that did not finish.

**Live.** The page reads again on each `request.`, `approval.`, `project.` and `launch.` event of the live feed and every 20 seconds; the decision in the pane is drawn again only when it changed, so a comment being typed keeps its place, and its expiry moves in place, on a desk and on a phone alike, and the expiry labels of the queue and of the open decision move every minute though nothing changed.

**On the Work page.** A request that names an item also shows on the project's Work page, on that item's card and sheet and in the Waiting on you strip, with **Answer**, which draws the request card of `requests.js` inline ([work.md](./work.md#the-work-page)). The answer is the same route, so the Approvals page and the Work page never disagree.

**The badge.** The Approvals link on a desk and its tab on a phone carry the pending approvals plus the requests `at_owner` (`at_owner` of `GET /v1/requests`), read again on each `approval.` and `request.` event of the live feed. With `approvals_in_inbox` on, the inbox shows a request's message with a link to its card (`#/approvals?request=<id>`, which scrolls to it and opens it) instead of the reply box's answer, and counts it in `awaiting` while the request is `at_owner`; with it off, the inbox holds no such message and its counts leave the request out.

**Phone notifications.** Requests entering `at_owner` follow [notifications.md](./notifications.md), independently of sign-in and network access to the linked console.

### Rendering the detail

The detail is stored and served as the asker wrote it (after redaction), and never rendered by the console. The UI renders it with `web/app/markdown.js`, which builds DOM nodes with `document.createElement` and `textContent` and never assigns `innerHTML`, so no markup in the text becomes markup on the page. It renders paragraphs, line breaks, headings (`#` as `h3` down to `h6`, below the page's own headings), `*emphasis*`, `**strong**`, `` `code` ``, fenced code blocks, bulleted and numbered lists, checklists (`- [ ]` and `- [x]`, a box a screen reader reads as done or not done), tables (a header row, a delimiter row with its alignments, rows, `\|` for a pipe in a cell; at most 50 columns and 1,000 rows), rules, block quotes, and links; anything else, raw HTML and images included, shows as its text. The Work page's item sheet uses the same renderer ([work.md](./work.md#the-work-page)).

**Links.** `[text](url)`, `<url>` and a bare `https://` or `http://` URL in running text become links when the URL parses (`new URL`) as an absolute `https:` or `http:` URL with a host and no credentials. Any other scheme (`javascript:`, `data:`, `vbscript:`, `file:`, a relative path) stays text. The element is built as `a` with `href` set from the parsed URL's `href`, `target="_blank"` and `rel="noopener noreferrer"`, and the link's host is shown after its text in muted type (`(example.com)`), so a link's text cannot hide where it goes. A link to the console's own origin opens in a new tab like any other.

The same renderer shows markdown attachments of requests and messages. `atc` and the MCP tools show the detail as text.

## Data

```sql
CREATE TABLE owner_requests (
  id                  TEXT   PRIMARY KEY,                -- ULID made by atc; the thread_id of the request's messages
  asker_lane_id       TEXT   NOT NULL REFERENCES sessions (lane_id) ON DELETE CASCADE,
  asker_generation    INT    NOT NULL,                   -- the generation that asked
  project_id          TEXT   REFERENCES projects (id),   -- the asker's project when it asked; NULL for none
  coordinator_lane_id TEXT   REFERENCES sessions (lane_id) ON DELETE SET NULL, -- the coordinator it went to; NULL: straight to the owner
  kind                TEXT   NOT NULL CHECK (kind IN ('decision', 'approval', 'check')),
  question            TEXT   NOT NULL,
  options             JSONB  NOT NULL,                   -- the labels, in order
  detail              TEXT,
  state               TEXT   NOT NULL CHECK (state IN ('at_coordinator', 'at_owner', 'answered', 'expired', 'canceled')),
  escalated_by        TEXT,                              -- the coordinator's lane, or 'system'
  escalation_reason   TEXT   CHECK (escalation_reason IN ('coordinator', 'coordinator_ended', 'coordinator_changed', 'undelivered')),
  escalation_note     TEXT,
  escalated_at        BIGINT,
  answer_index        INT,                               -- 0-based into options
  answer_comment      TEXT,
  answered_by         TEXT,                              -- 'owner', or the coordinator's lane
  cancel_reason       TEXT   CHECK (cancel_reason IN ('asker', 'asker_ended')),
  owner_message_id    TEXT,                              -- the inbox message, once the request reached the owner; NULL while approvals_in_inbox is off
  attachment_count    INT    NOT NULL DEFAULT 0,
  item                TEXT,                              -- migration 0023; the tracker item it is about, at most 200 bytes; NULL for none
  created_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, closed_at BIGINT, updated_at BIGINT NOT NULL
);
CREATE INDEX owner_requests_open        ON owner_requests (expires_at) WHERE state IN ('at_coordinator', 'at_owner');
CREATE INDEX owner_requests_asker       ON owner_requests (asker_lane_id, created_at);
CREATE INDEX owner_requests_coordinator ON owner_requests (coordinator_lane_id) WHERE state = 'at_coordinator';
CREATE INDEX owner_requests_closed      ON owner_requests (closed_at) WHERE closed_at IS NOT NULL;

ALTER TABLE messages ADD COLUMN request_id TEXT;        -- the request a message carries, answers or settles; no foreign key
ALTER TABLE attachments ADD COLUMN request_id TEXT REFERENCES owner_requests (id) ON DELETE CASCADE; -- a request's own files
-- and attachments.media_type gains 'text/markdown' and 'text/html'
```

`item` comes with migration `0023_request_item.sql`, in both dialects: a nullable column with no default, so no row is rewritten, and no index: the Work view reads a project's open requests on `owner_requests_open`, which retention and the open limit keep small. The table, the two columns and the wider media types come with migration `0015_owner_requests.sql`, and the subject kind `request` of `events` with `0013_terminals.sql`, which widens the subject kinds once for proposal 0002 ([data-model.md](./data-model.md#migrations)). Retention deletes a closed request 180 days after `closed_at`, as an approval; its messages follow message retention.

**Why a table of its own, not `approvals` with a kind.** An approval is a launch waiting to happen: `launch_id` is `NOT NULL UNIQUE`, approving creates a session, and pausing a project, `manual` and hands-off cancel it, because the launch would break the switch. A request makes no launch, routes to a coordinator first, has a free answer among its own options, and must outlive every switch: a worker of a paused project may still need a decision to stop cleanly. Putting it in `approvals` would make `launch_id` nullable and add a state, an answer and an escalation every approval path would have to skip, and every cancellation by a switch would need a kind filter. The new table is one migration of new columns, read by one module; `approvals` and its code do not change.

### Events

The subject kind is `request`, and the subject ID the request's. Events record sizes, never the question, the detail, an option's label, a note or a comment.

| Type | Actor | `data` |
|---|---|---|
| `request.created` | session (the asker) | `kind`, `asker_lane_id`, `project_id`, `to` (`coordinator` or `owner`), `coordinator_lane_id`, `option_count`, `question_bytes`, `detail_bytes`, `item_bytes` (when it names an item; never the item), `attachments` (each `id`, `media_type`, `size_bytes`; never a file name or a path), `expires_at`, `redacted` |
| `request.escalated` | session (the coordinator), or system | `reason` (`coordinator`, `coordinator_ended`, `coordinator_changed`, `undelivered`), `note_bytes` |
| `request.answered` | owner, or session (the coordinator) | `option_index`, `comment_bytes`, `from_state` (`at_coordinator` or `at_owner`), and `source: "notification"` for the owner's answer from an alert's button |
| `request.expired` | system | `from_state` |
| `request.canceled` | session (the asker), or system | `reason` (`asker`, `asker_ended`), `from_state` |

## Database cost

| Operation | Cost |
|---|---|
| Ask | The caller's checks a send already makes; one count on `owner_requests_asker`; with files, the upload's insert of one row per file (as a send's); then one transaction: the caller's read by key, the request's read by key and the count again, the routing's read of the project's coordinator, which `coordinator:` routing already makes, the request's insert, the files claimed (one update) and copied for its message, its message (with the coordinator's machine's `desired_rev` bump that any message to a lane makes), one event |
| Answer, escalate, cancel | One read of the request by key; one transaction: one update, its messages (at most three) and the settling of its earlier ones, one event |
| Expiry | One read of `owner_requests_open` at start; then the heap in memory, and a write only when a request expires |
| A coordinator's generation ends, a coordinator changes, a request's message is refused | One conditional update on `owner_requests_coordinator` (or by key) in the transaction that already writes the change; it writes only when a request waits on that coordinator |
| The asker's lane ends | One conditional update on `owner_requests_asker` in the end's transaction; it writes only when the lane has an open request |
| The Approvals page | One read of the open requests on `owner_requests_open`, with the askers' and coordinators' handles by key; the badge reads the two counts with it, and only on a `request.` or `approval.` event or the page's fallback refresh |
| Heartbeats, reports, desired state, the session lists | Nothing new: a request's messages are messages |

## Tests

- `internal/protocol`: table tests of `CheckRequest`: the sizes at and past each limit, control characters, 1 and 7 options, options equal ignoring case, a padded option, each kind and an unknown one, `expires_in` at 1 minute and 7 days and past them; the note's and the comment's shapes.
- Store, against Postgres (and SQLite once phase B lands): insert and each move; a conditional move that finds the request closed changes nothing; two answers at once, one wins; the open and hourly counts; the escalation by a coordinator's generation end, by a release and by an adoption, writing nothing when no request waits; the cancel by the asker's end, and none by a new generation; retention at 180 days; the migration on a seeded database (the column on `messages` with existing rows, the widened subject kinds).
- Console: the files claimed and copied to the request's messages, with the expiry of 7 days after the request's; an upload of another sender, or one already claimed, refused; 25 MiB in total. Every check of the ask, answer, escalate and cancel, in its order and with its code; routing to the coordinator and to the owner for each kind of asker (a coordinator's worker, the owner's worker, a schedule's worker, a coordinator, a `driven` session, an observed session with and without a project, a worker whose coordinator cannot receive); the owner at a shell refused on all four; a coordinator refused for another coordinator's request and for an escalated one; the owner's answer `at_owner` and `at_coordinator` and the coordinator's copy; a late coordinator answer gets `request_closed`; each message's first line exactly (`[answer <id>] <option>` with the option as the asker wrote it, after a case-insensitive match); the messages settled to `replied`; redaction and the size check after it; the limits and their owner notice once an hour; with another transaction run between the early checks and the ask's transaction (a store clock that fires once there): the coordinator's end (the request goes to the owner), its `/clear` (the message goes to the new generation), the asker's end (`409 lane_ended`) and another ask of the lane (the limit of 3 holds); a refused message escalates (`undelivered`); a paused project holds the messages and cancels nothing; the inbox's mark skips and its answer together refuses an open request's message, and a mark after the answer finds it `unchanged`; idempotency on the ID.
- Expiry, with a fake clock and a counting store: no query while waiting; the heap loaded from one read at start; a request expires once, with its notices; an answer just before the expiry wins; the 60-second cap.
- `atcd`: the socket's four routes forward with `from`; shapes are refused before forwarding; the owner at a shell reaches the console and gets its `403`. Files, in a disposable directory: a relative path read against the session's `cwd`, not `atc`'s; each refused name (`.env`, `.env.local`, `x.key`, `cert.pem`, `auth.json`, `id_ed25519`, `id_rsa.pub`) and a file under each refused directory, and the same through a symbolic link and through a symbolic link to a directory; a directory, a FIFO; a sixth file, an 11 MiB file and 26 MiB in total; a file swapped for another between the check and the open (the inode check); a file changed after the ask (the owner's copy keeps the snapshot); nothing uploaded when one file is refused.
- `atc` and `atc mcp`: each command and tool, `--detail-file -`, `--item` and `item` (at 200 bytes and past it), and the IDs they make.
- UI: `node --test web/app` covers the Approvals page (the queue's tabs, order, kind chips and search, the decision beside it, one click per option, the comment, a refusal in the footer, the keys, launch approvals and their facts, the outcome and what the asker received, the phone's decision page), the Work page's request card, the badge's sum, the inbox's link, and `markdown.js` with hostile input (`<script>`, `<img onerror>`, `javascript:`, `data:` and relative links, a URL with credentials, raw HTML) rendering as text, and a link's shown host.
- The inbox setting: with `approvals_in_inbox` off, a request that reaches the owner (asked, escalated by its coordinator, escalated by the console) and a launch or relaunch approval have no inbox message, `owner_message_id` is empty, the inbox's `awaiting` and `unread` leave them out, the Approvals badge counts them, their push job stays active, the owner's answer or decision still reaches the asker and the coordinator once, and the coordinator's and asker's messages are as before; with it on every message is as this spec says; turning it off settles an open copy of each kind (`replied`, read, the approval and the request untouched) and leaves a closed request's message, a notice of the console and a session's plain message alone; an upgraded database settles its open copies at the first sweep; the browser shows both on the Approvals page and neither in the Inbox, and the Settings check box brings the copies back and takes them off.
- Browser, with headless Chromium: the Approvals page at a desk's and a phone's size, light and dark (the queue beside the decision, the footer that stays while the detail scrolls, the keys and Enter, a launch approval, the decision's page on a phone); an HTML artifact of a request, in its card's frame and in a tab of its own, cannot read the cookie or storage, call the API or move the page ([console-api.md](./console-api.md#tests-of-the-ui)).
- Integration (`internal/integration`), with real tmux and a disposable directory: a worker asks, its coordinator escalates, the owner answers in the browser route, and the worker's pane receives `[answer <id>] <option>` in the request's thread while the coordinator receives the copy.

## Notification attention

Requests entering `at_owner` create notification jobs atomically, including escalation. The foreground detail explicitly acknowledges attention through the owner notification route; this never answers the request. Seen or closed requests are suppressed at every dispatch and retry. See [notifications.md](./notifications.md).

## Owner notes on attachments

The owner can keep console-backed drafts on a request's original attachments
(see console-api.md, "Attachment notes"). Choosing an answer with `include_notes: true` includes those
drafts only in the asker's answer: numbered text after the usual answer and
comment, `notes.md` containing all notes, and server-rendered JPEGs with numbered
pins on supported images. The coordinator's outcome notice keeps the original
answer and comment and receives no notes or generated files. Sent notes become
immutable in the same transaction as the answer. A failed answer leaves drafts
untouched. PDF page notes use a page number selected in the viewer menu.

The five attachment slots reserve one for `notes.md`, then include the first four
supported pinned images in first-note order. All notes remain in `notes.md`,
whose last line names any images omitted as annotated copies and their reasons;
the answer text also names those omissions. Completed image renders release
capacity before returning their results, as specified in messaging.md.

Without the explicit flag, answering leaves drafts untouched. The browser UI
shows “N notes go with your answer” with a toggle enabled by default.
