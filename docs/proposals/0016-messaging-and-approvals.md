# Proposal 0016: messaging and approvals

- **Status:** proposed on 2027-01-01; a prototype runs on the branch `design/messaging-approvals`
- **Date:** 2027-01-01
- **Builds on:** the owner inbox and threads ([messaging.md, "Owner inbox"](../specs/messaging.md#owner-inbox)), attachments and HTML artifacts ([messaging.md, "Attachments"](../specs/messaging.md#attachments)), owner requests and the Approvals page ([owner-requests.md](../specs/owner-requests.md#the-approvals-page)), requests on a work item ([work.md, "Owner requests on an item"](../specs/work.md#owner-requests-on-an-item)), the file browser's artifacts ([files.md](../specs/files.md#html-artifacts)), notifications ([notifications.md](../specs/notifications.md)), and the brand's tokens ([console-api.md, "Web UI"](../specs/console-api.md#web-ui))
- **Affects:** [messaging.md](../specs/messaging.md), [owner-requests.md](../specs/owner-requests.md), [console-api.md](../specs/console-api.md) ("Messages", "Owner requests", "Web UI", "Tests of the UI"), [work.md](../specs/work.md) ("The Work page"), [data-model.md](../specs/data-model.md), [notifications.md](../specs/notifications.md), [demo.md](../specs/demo.md)
- **Keeps compatible with:** approvals only on the Approvals page, not in the Inbox (the setting `approvals_in_inbox`, task X172); Approve and Deny on an approval's push notification (task X171); Approvals before Machines in the navigation and its phone tab (task X170)

**Recommendation in one paragraph.** Make the Inbox and Approvals two work surfaces, not two feeds of cards. The Inbox becomes a list of conversations beside the open conversation (a page of its own on a phone), with the console's notices folded into one digest row. Approvals becomes a queue beside the decision: the question, who asks and why, the files, and equal option buttons in a footer that never scrolls away. Every file a session attaches opens in one artifact viewer (image, PDF, markdown, text, HTML prototype), which can sit beside the question, where the owner pins notes on the file; the answer carries the notes to the asker as `notes.md` and annotated images. A project's page gets Inbox, Approvals and Artifacts tabs built from the same parts, and a message, a request and a file can name a work item, whose sheet then shows its conversation. Ship it in seven slices; the first three change no API.

## Why

Messaging and approvals are where the owner and the fleet meet: every decision a session cannot make lands here, and most of them come with something to look at. Both pages grew one feature at a time (filters, then attachments, then requests, then marks, then answers together) and read as lists of boxes with controls around them. The owner asked for both to be redesigned on purpose, on desk and phone, per project as well as console-wide, linked to the tasks they are about, and for the console to become the place where the owner opens the documents and designs the sessions share, writes notes on them, and answers with the notes.

## Audit of today's pages

Screenshots of `atc-tower demo` at 1440×900 and 390×844, light and dark, are kept with the review material outside this repository.

| Element | What it is for | What is wrong |
|---|---|---|
| Inbox head ("Inbox (5 new) · 2 waiting", Only what waits for me, Broadcasts, Mark all read, New message) | Triage and act | Five controls of equal weight and a title that repeats the badge. On a phone they wrap into three rows above the first message |
| Filters (All projects, All sessions, Unread only) | Narrow the list | The session select is a 400 px menu of every session ever seen; with "Only what waits for me" and "Unread only" there are two overlapping checkboxes |
| Message card | One message | Each message is a full-width card with its whole body, four badges (`new`, `notice`, `admitted`, `needs your answer`), and Reply and Thread. Nothing groups a conversation: a thread of five messages is five cards. Delivery states (`admitted`, `queued`) are the console's words, not the owner's |
| Console notices | Sessions that ended, launches that failed, loops stopped | They take most of the Inbox: each is a card as heavy as a question from a worker, with a worktree path and a ULID in its text, and none needs an answer |
| A request's message in the Inbox | The request reached the owner | Its raw text (`[request 01MB… · decision · expires …]`, the options as a numbered list) is shown as a message, beside its real card on Approvals (X172 removes it) |
| Threads page | Every thread | A table whose subject column is the first line of the first message, so most rows are the same console sentence |
| Approvals card | A request | The card stacks the detail, a 480 px frame for an HTML file, the asker, the escalation, the times, a comment box and the buttons: the buttons are two screens below the question on a phone, and the file is squeezed into the card's width |
| Attachments | What a session shows | Inline, at the card's width, one after another. An image cannot be zoomed, a PDF only downloads, a markdown file is a block inside a card, there is no way to see two versions of a design, and no way to say anything about a part of a file |
| Launch approvals | A launch that waits | A different card design from requests, with a facts table and a collapsed prompt |
| Project page | A project | Its messages are a panel at the bottom of a long page, its approvals a panel at the top; there is no place for a project's files |
| Work item sheet | A task | Shows an open request's question with Answer, and nothing else the sessions said or attached about the task |
| Phone | Glance and answer | Every page is the desk page in one column: the thing to read and the thing to press are far apart |

The pattern: the pages show the console's records (messages, requests, attachments) one card each, when the owner thinks in conversations, decisions and documents.

## Purpose and the owner's jobs

In order of how often:

1. **Answer what waits.** A decision, an approval or a check; a question in a conversation. Often on a phone, often in seconds.
2. **Look at what was shared.** A design, a screenshot, a report, a prototype: open it large, compare versions, come back to it later.
3. **Say something about a part of it.** "This label", "this row", "page 2", "this sentence", and send those notes with the answer.
4. **Follow a conversation** with a session or a coordinator, and reply.
5. **Work one project or one task:** its conversations, decisions and files together.
6. **Skim the console's notices** to see that nothing is wrong.

## Principles

1. **A list beside what it opens.** On a desk both pages are a list and a pane in one frame; on a phone the list opens a page. The owner never loses the queue to read one item.
2. **The answer never scrolls away.** The options sit in the decision's footer, one weight for all (as today: no option looks like the default), with the comment and the count of notes that go with it.
3. **Files are first-class.** One viewer for every type, at the window's size, beside the question or over the page. A file has a name, a type, a size, a sender, a version and notes.
4. **Notes go where the owner points.** A pin on an image or a page, a quote from a document, a line of a log, or a note on the whole file; numbered, listed, and sent with the answer.
5. **The owner's words, not the console's.** "Waits for you", "Answered: 90 days", "via lumen-coordinator-1", never `admitted` or a ULID in the reading path.
6. **One set of parts everywhere.** The console-wide pages, a project's tabs and a work item's sheet draw the same rows, cards, viewer and decision.
7. **Quiet what needs nothing.** Notices fold into a digest; only what needs the owner carries the amber mark.

## Information architecture

| Place | Inbox | Approvals | Artifacts |
|---|---|---|---|
| Console (`#/inbox`, `#/approvals`) | Every conversation with the owner, the notices' digest | Every request and launch approval that reached the owner, the ones waiting on coordinators, the decided | Reached from a conversation or a decision; a console-wide gallery is an open question |
| Project (`#/projects/<id>?tab=inbox\|approvals\|artifacts`) | The project's conversations (today's project filter) | The project's requests and launch approvals (today's project filter; the project page's "Waiting for your approval" panel moves here) | The project's files, grouped by work item |
| Work item (the Work page's sheet) | The conversations that name the item | The requests that name it (today's `item`), with Answer | Its files, latest versions |

The navigation does not change: Inbox and Approvals stay two sections (X170's order), with their badges. A project's tabs are, in order, Sessions, Inbox, Approvals, Artifacts, Files and Work (a link), and the tab bar moves to the top of the project page, above Roles; the Inbox and Approvals tabs carry the count of what waits for the owner.

The link between the three is the **work item**: a request names it today (`item`); a message and a file name it in slice S5. Every row and decision shows its item as a chip (the item's ID, and its title where there is room) that opens the item's sheet on the Work page; every item sheet lists what names it.

## The Inbox

**Desk (1024 px and wider).** One frame the height of the window: the list of conversations at the left (400 px), the open conversation at the right. The head holds the title with one line under it ("3 wait for you · 3 unread"), a search, the project filter, Broadcasts and New message. The list's bar is one segmented control: All, Waiting on you, Unread, each with its count. The first conversation that waits is open when the page opens; choosing another changes the address (`#/inbox?thread=<id>`) without drawing the page again.

**A conversation's row.** The sender's mark (the role's shape in the project's colour: a coordinator's station, a worker's dot, a reviewer's hexagon, the console's gear), the handle in mono, the time, the subject (the first line of the thread's first message, or the request's question), two lines of the latest message ("You: " when it is the owner's), the project chip, the item chip, "Waits for you" in amber, a paperclip with the count of files, and thumbnails of the latest two images or PDF pages. An unread row has a blue dot at its edge and a bolder subject; a row that waits has an amber one.

**The notices' digest.** Every notice of the console (a session that ended without a stop request, a launch that failed, a loop that was stopped) folds into one row at the end of All, "Console notices · 12", which opens in place to their one-line texts. They never count as waiting. A notice that offers a reply ([messaging.md, "Replies to notices of the console"](../specs/messaging.md#replies-to-notices-of-the-console)) keeps its Reply in the expanded row.

**The conversation.** A head with the sender's mark, the subject, the handle (a link to the session), its role, provider and machine, and Session, Mark answered and a menu (Dismiss, Mute thread, Copy link). Under it the project and the item, in full. Then the messages, oldest first, scrolled to the newest: the session's at the left on the panel's colour, the owner's at the right on a light amber, each with its time, its body as text (code spans kept) and its files as cards. A request that names the same item shows as a row in the conversation ("Decision · Which empty state should the station picker ship with? · Open in Approvals"). The composer is at the bottom: attach, the text, the count of notes on this thread's files that will go with the reply, and Send. Answering several messages of one session at once stays, from a selection mode in the list's menu.

**Phone (720 px and narrower).** The list is the page; a row opens the conversation as its own page (`#/inbox/<thread>`, with the top bar's back button), whose composer sits above the tab bar. The search fills the head's width; Broadcasts moves to the More menu.

## Approvals

**Desk.** One frame: the queue at the left (420 px), the decision at the right. The head says how many wait and, in red, how many expire within the hour. The queue's bar: Waiting on you, On coordinators, Decided (the last 7 days, today's Show decided), each with its count, and the kind chips All, Decisions, Approvals (launch approvals among them), Checks. The queue is sorted by expiry, soonest first, so what is about to expire is at the top.

**A queue row.** The kind as a coloured tag (Decision blue, Approval green, Check violet, Launch amber), the project chip, the item chip, the expiry ("in 38m", red under an hour, amber under six), the question in the display face, the asker's mark and handle, "via <coordinator>" for an escalation, thumbnails of up to three files, and the count of notes the owner has written on them. A decided row shows "✓ <option>".

**The decision.** From the top: the tags and the expiry; the question (26 px, display face); "Asked by <handle>", its time, role, provider and machine; an escalation as a quote ("Escalated by lumen-coordinator-1 · A design choice for the product, not the code: yours."); the detail as safe markdown, no longer cut after 12 lines because the pane scrolls; "Attached · 3 files · 3 notes" and the files as cards. The footer holds "Your answer": the comment, one button per option in the asker's order, each with its number (1 to 6) and all of one weight, and one line that says what goes to whom ("3 notes go with your answer to combobox-with-async-options, as notes.md and the annotated images"). Pressing an option answers at once, as today. A request waiting on a coordinator has the same footer under "Waiting on harbor-coordinator-1. You can answer in its place."

**A launch approval** is a row and a decision like a request: the question is the launch ("Launch a Claude Code worker on nova for LUM-022"), the detail is the prompt in mono, and the options are Approve and Deny. The facts of today's card (queue if blocked, model, the coordinator) go in a line under the question.

**Answered.** The footer turns into the outcome: "Answered: Variant A · inline hint", and a box "What combobox-with-async-options received" with the answer message as the asker gets it (the answer line, the comment, the numbered notes) and the files attached to it (`notes.md`, `empty-state-a-annotated.png`).

**Phone.** The queue is the page; a row opens the decision as its own page (`#/approvals/<id>`), with the files as full-width rows and the answer at the end. A file opens the review page (below).

## The artifact viewer

One component shows every file a session attaches to a message or a request, and every file of the Artifacts tab.

| Type | Shown as | Notes anchor to |
|---|---|---|
| Image (PNG, JPEG, WebP, GIF, HEIC) | The picture on a dotted stage, Fit or 100% | A pin at a point |
| PDF | Its pages one under another, Fit or 100% | A pin at a point of a page |
| Markdown | Rendered by `markdown.js`, as a page | A quote: the owner selects text |
| Plain text | Lines with numbers, in mono | A line: the owner clicks its number |
| HTML | Running in its sandboxed frame ([messaging.md, "HTML artifacts"](../specs/messaging.md#html-artifacts)), at Desk, Tablet (768 px) or Phone (390 px) width | A pin at a point of the frame, over a shield that takes the click while Annotate is on, so the prototype gets no event |

Every type also takes a note on the whole file. The viewer's bar shows the type, the name, the size, the sender and the age, then the tools: the versions (v1, v2, …, and Compare for an image, side by side), the width of an HTML frame, the zoom, **Annotate**, full screen, Open in a tab, Download and Close. The notes pane (300 px at the right; under the file on a phone) lists the notes by number, with where each points ("Pinned on the image", "Page 2", "Line 7", "“Works in the 240 px popover…”") and its text, and has a box for the next note: a click on the file while Annotate is on pins it, a selection in a document quotes it, Cmd+Enter adds it.

**Three ways to open a file.**

- **Beside the question** (desk, from a decision): the queue steps aside and the frame becomes the viewer with its notes (left) and the decision as a 420 px rail (right), options stacked, so the owner reads, annotates and answers without leaving either. Full screen gives the pair the whole window. The address keeps it (`#/approvals?request=<id>&review=<file>`).
- **Over the page** (from a conversation, the Artifacts tab or a work item): a lightbox at the window's size, with the notes.
- **As a page** (phone, from a decision): `#/approvals/<id>/review/<file>`, the file above its notes, and a sticky **Answer…** bar that opens the options in a sheet.

**Versions.** A file a session attaches again under the same name in the same thread (or the same request's thread) is a new version of it: the card says "v2 of 2", the viewer switches between them and compares images side by side. Nothing new is stored: versions are read from the attachments of the thread (recommendation in the open questions).

**PDF.** Today a PDF only downloads. The viewer shows it inline from a new route (`GET /v1/attachments/{id}/view`), under the sandbox headers of HTML artifacts, in the browser's own PDF viewer; pins on a PDF's pages need its pages drawn by the console's UI, which is slice S6's open question.

## Notes and answering with notes

A note belongs to the owner and to one file (an attachment): its anchor (`point` with x and y from 0 to 1 and, for a PDF, a page; `quote` with the selected text; `line`; or `file`), its text (at most 2,000 bytes), and its state (`draft` until sent). Drafts are kept by the console, not the browser, so a note written on the desk is there on the phone.

**Answering a request** sends its drafts on the request's files with the answer, and moves them to `sent`:

- the answer message keeps its first line (`[answer <request_id>] <option>`), then the comment, then "Notes (3), also in notes.md:" and one line per note ("1. empty-state-a.png, pinned on the image: Say “station”, not “match”…"), within the message's 8 KiB (the notes that do not fit are only in the file);
- the message carries `notes.md` (every note, with its file, anchor and text) and, for each image or PDF page with pins, the page drawn with its numbered pins (`<name>-annotated.png`), made in the browser and uploaded as the owner's attachments, at most 5 files in all as a message allows;
- the asker's `atcd` fetches them like any message's files, so the session reads the notes as text and sees the pins.

A **reply** in a conversation sends the drafts on that thread's files the same way. A note can be deleted while it is a draft; a sent note stays with the file, read-only, so the owner sees what was said.

## Linking to tasks

- **Requests** already name an item (`item`). The decision and the queue row show it as a chip, and the Work page keeps drawing the request on the item.
- **Messages** gain `item` (`atc send --item <id>`, `atc_send`'s `item`, the same rules as a request's). When a session sends without one, the console takes the item of the session's latest `atc_progress` (its `work` item), so a worker's messages link to its task without the agent doing anything. A thread's item is its first message's.
- **Files** take the item of the message or request that carries them.
- **The item's sheet** on the Work page starts with a Conversation section: its requests (queue rows, Answer opens the decision), its conversations (rows, open the thread), and its files (cards, open the viewer), with counts. The Work page opens an item's sheet from the address (`#/projects/<id>/work?item=<id>`), which the item chips link to.

## Data model and API changes

All migrations take the next free number when their slice is built, in both dialects, with no rewrite of existing rows.

| Change | Slice | Rule |
|---|---|---|
| `messages.item TEXT` | S5 | Nullable, at most 200 bytes, one line; a partial index `(item, created_at) WHERE item IS NOT NULL` for an item's threads |
| `annotations` | S6 | `id`, `attachment_id` (cascade), `request_id` or `thread_id`, `anchor` (JSON: `kind`, `x`, `y`, `page`, `text`, `line`), `body`, `state` (`draft`, `sent`), `sent_message_id`, `created_at`, `updated_at`; index on `attachment_id` |
| `attachments.pinned_at BIGINT` | S7 | A pinned file outlives retention |
| `owner_requests.answer_note_count INT` | S6 | For the decided row; events record counts, never a note's text |

| Route | Slice | Does |
|---|---|---|
| `GET /v1/requests?item=` | S4 | A filter beside `project` and `lane` |
| `GET /v1/artifacts?project=&item=&type=&cursor=` | S4 | The attachments of messages and requests to or from the owner, newest first, with their sender, project, item, thread or request, and versions |
| `GET /v1/attachments/{id}/view` | S3 | A PDF or an image inline, under the artifact headers; any other type `404` |
| `GET /v1/inbox?item=`, `GET /v1/threads?item=` | S5 | Filters |
| `GET /v1/attachments/{id}/annotations`, `POST /v1/annotations`, `PATCH` and `DELETE /v1/annotations/{id}` | S6 | The owner's notes; `PATCH` and `DELETE` refuse a sent note (`409`) |
| `POST /v1/requests/{id}/answer` | S6 | Adds `notes` (true to send the drafts on the request's files) and `attachments` (the annotated images' upload IDs); one transaction with the answer |
| `POST /v1/messages` | S6 | Adds `notes` for a reply |
| `POST /v1/attachments/{id}/pin`, `DELETE …/pin` | S7 | Keep a file past retention |

`atc send` and `atc_send` gain `item` (S5). Nothing changes for `atc ask`, whose `--item` exists.

## Notifications

A request that reaches the owner notifies as today ([notifications.md](../specs/notifications.md)); the text adds "with 3 files" when it has files, and the link opens the decision (`#/approvals/<id>`, the decision page on a phone). X171's Approve and Deny actions stay on launch approvals; a request gets option actions only when it has two options and no file, because a file is there to be looked at before answering. A reply with notes and an answer with notes are messages like any other to their session.

## Migration in slices

Each slice is one pull request that changes its specs with its code, and a browser test at desk and phone width, light and dark.

| Slice | Ships | Specs |
|---|---|---|
| **S1 Inbox** | The list beside the conversation, the rows, the notices' digest, the conversation page on a phone | messaging.md ("Owner inbox"), console-api.md ("Web UI") |
| **S2 Approvals** | The queue beside the decision, the footer, launch approvals as decisions, the decision page on a phone, the outcome | owner-requests.md ("The Approvals page"), console-api.md |
| **S3 Viewer** | The viewer for every type, the lightbox, the document beside the question, full screen, the review page on a phone, `GET /v1/attachments/{id}/view` | messaging.md ("Attachments"), console-api.md ("Messages", "Web UI"), security.md |
| **S4 Projects** | A project's Inbox, Approvals and Artifacts tabs, the tab bar at the top, `GET /v1/artifacts`, `requests?item=` | console-api.md, owner-requests.md ("Routes") |
| **S5 Tasks** | `messages.item`, `atc send --item`, the default from `atc_progress`, the item sheet's Conversation, the Work page's `?item=` | messaging.md, work.md ("The Work page"), data-model.md |
| **S6 Notes** | `annotations`, the notes pane, answering and replying with notes, `notes.md` and annotated images | owner-requests.md, messaging.md, data-model.md |
| **S7 Keeping files** | Versions, pinning, the longer retention of the open question | messaging.md ("Attachments"), data-model.md |

The demo ([demo.md](../specs/demo.md)) grows with S1 to S6: conversations with images and documents, a request with two designs and a spec, a launch approval, a check with a phone screenshot, a task with its conversation.

## The prototype

The branch `design/messaging-approvals` runs the design in the real app, on `atc-tower demo`, behind a design flag: open the console with `#/inbox?design=0016` (and `?design=off` to leave it). It redraws the Inbox, a conversation, Approvals, a decision with its files beside it and notes, a project's Inbox, Approvals and Artifacts tabs, and a work item's conversation. It reads the demo console's projects, sessions, requests, launch approvals and messages, and adds its own invented conversations, requests, designs, screenshots, a PDF report, documents and logs (`web/app/design-fixture.js`). Answering the demo's real request or launch approval calls the real routes; notes and answers to the prototype's own requests stay in the browser's storage. It is never merged: the slices above rebuild it with tests.

## Open questions

1. **How long the console keeps files.** Today 7 days, which is too short for a place to view artifacts. *Recommendation:* 30 days for every attachment of a message or request to or from the owner, pinning to keep one past that, and a console-wide cap (5 GiB by default, a setting) that deletes the oldest unpinned files first. Files between sessions keep 7 days.
2. **What the asker receives.** *Recommendation:* the notes in the message's text and in `notes.md`, plus annotated PNGs for pinned images and pages, because every provider reads markdown and images; no structured JSON, which agents would have to be taught.
3. **An item on messages without `--item`.** *Recommendation:* the sender's latest `atc_progress` item, explicit `item` winning; a coordinator's messages carry an item only when it names one.
4. **Where drafts live.** *Recommendation:* in the console (`annotations`), so desk and phone share them; the browser keeps nothing.
5. **Pins on a PDF.** The browser's PDF viewer in a sandboxed frame shows a PDF but cannot take pins. *Recommendation:* S3 ships the frame and notes on a page ("Page 2", chosen from a menu); pins on pages wait for a vendored PDF renderer (pdf.js, Apache 2.0), decided when S6 is built.
6. **Versions without a column.** *Recommendation:* read them from the same file name in the same thread or request thread; add `attachments.supersedes` only if sessions need to name a previous file explicitly.
7. **Keys that answer.** *Recommendation:* 1 to 6 move focus to an option and Enter presses it, only while focus is in the decision; no single key answers, so a stray key sends nothing.
8. **A console-wide gallery of files.** *Recommendation:* not now: the project's Artifacts tab and a file's own conversation cover the jobs; revisit with the owner after S4.
9. **Notices in the Inbox.** *Recommendation:* the digest, collapsed, always last in All and absent from Waiting on you and Unread; a setting can hide it.
