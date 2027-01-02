# G53 Messaging and approvals: design and prototype

Branch `design/messaging-approvals`. Proposal: [0016-messaging-and-approvals.md](../../docs/proposals/0016-messaging-and-approvals.md). Specs read: messaging.md ("Owner inbox", "Attachments", "HTML artifacts"), owner-requests.md ("The Approvals page", "Files", "Routes"), work.md ("Owner requests on an item", "The Work page"), files.md, notifications.md, console-api.md ("Web UI"), demo.md.

## Scope

The owner asked for the Inbox and the Approvals page to be redesigned on purpose, on desk and phone, light and dark; for both to exist per project as well as console-wide; for messages and requests about a task to link to it and show on it; for the console to become the place where the owner views the files sessions share; and for a decision's document to open beside the question, take notes, and send the notes with the answer.

This task audits today's pages, writes the design as proposal 0016, and prototypes it in the real app behind a design flag (`#/inbox?design=0016`) on `atc-tower demo`: the Inbox and a conversation, Approvals and a decision, the artifact viewer with notes beside a question, a project's Inbox, Approvals and Artifacts tabs, and a work item's conversation. The prototype adds invented conversations, requests and files to the demo's own data (`web/app/design-fixture.js`). It is design work for the owner's decision: the branch is not meant to merge, and the specs change slice by slice once the design is accepted.

## Decisions

- **A list beside what it opens.** Both pages are a list and a pane in one frame on a desk, and a list that opens a page on a phone.
- **The answer never scrolls away.** A decision's options sit in a footer of equal buttons with the comment and the count of notes that go with them.
- **One viewer for every file type,** opened beside the question, over the page, or as a page on a phone; notes anchor to a point, a page, a quote, a line or the whole file.
- **Notes reach the asker as text and pictures:** the answer message lists them, and carries `notes.md` and the annotated images.
- **The work item is the link** between a message, a request, a file and a task; a message without `--item` takes the sender's latest `atc_progress` item (an open question with that recommendation).
- **Notices fold into one digest row** of the Inbox, which never counts as waiting.
- **Compatible with X170, X171 and X172:** the navigation is unchanged, requests' and launch approvals' messages stay out of the Inbox, and notification actions stay on launch approvals and on two-option requests without files.

## Tests

- `node --test web/app/*.test.js`: 572 pass.
- `go test -race ./internal/console/webui/` under a temporary home: pass (it serves the embedded files, the prototype's among them).
- golangci-lint 2.15.0 on `./web/...` and `./internal/console/webui/...`: no issue. `make hygiene`: no match.
- Screenshots of today's pages and of the prototype at 1440×900 and 390×844, light and dark, from `atc-tower demo` under a temporary home, with contact sheets, kept with the review material outside this repository. No Go or browser test changed, so the stress gate has nothing to run.

## Not done

- The specs, the tests and the demo's new scenes: slice by slice (proposal 0016, "Migration in slices") after the owner's decision.
- Pins on a PDF's pages, file retention and versions: open questions of the proposal.
