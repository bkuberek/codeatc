---
status: landed
---
# F4 Files from the terminal page

Branch `feat/terminal-upload`. Specs: terminal.md ("Files from the browser", "Attach relay"), console-api.md ("Terminals", "Web UI"), worker-protocol.md ("Open a session and negotiate", "Desired state", "Event upload", "Attachments"), data-model.md ("Attachments", "File deliveries", "Retention", "Migrations", "Event catalog"), messaging.md ("Attachments"), security.md ("Attachments"), deployment.md ("atcd", "Teardown").

## Scope

The terminal page of a session (`/terminal?lane=`) and of a machine terminal (`/terminal?terminal=`) sends files to the pane's machine and types their paths at the prompt, the way dragging a file into Claude Code or Codex inserts its path:

- The key bar has Add photo (`image/*`, the phone's camera and library) and Add file, and the page takes an image pasted into it and files dropped on the screen. Up to 5 files of 10 MiB, the attachment types. The page shows the progress and the outcome above the key bar.
- The browser uploads each file to `POST /v1/attachments`, then asks `POST /v1/sessions/{lane}/files` or `POST /v1/terminals/{id}/files` for a file delivery, and follows `GET /v1/file-deliveries/{id}` until it settles.
- The console stores the delivery (`file_deliveries`, migration 0022 in both dialects), claims the uploads for it (`attachments.delivery_id`), writes `terminal.files_requested` and offers a `file_deliveries` item in desired state to an `atcd` that names `terminal_files`. `MachineAttachment` answers a delivery's files to its machine.
- `atcd` fetches the files (size and SHA-256 checked, 5 tries) into `~/.local/state/atcd/uploads/<delivery id>/`, types the shell-quoted paths with `tmux send-keys -l` and no Enter, and reports `terminal.files_delivered` or `terminal.files_failed`. The hourly upkeep of message delivery deletes upload directories after 7 days, and `atcd teardown --purge` removes them.

A separate commit moved the terminal page's Copy from the top bar to the key bar beside Paste.

## Decisions

- **A desired-state item, not a relay.** The fetch can take tens of seconds with its tries, longer than a relay request waits, and a delivery must survive an `atcd` restart: the journal key `files:<id>` applies it once.
- **The browser polls the delivery.** The terminal page has no live feed; one read a second for at most 2 minutes 15 seconds reads a row and writes nothing. A delivery left pending past its 2 minutes is not written either: it leaves desired state by its time, and a read says `expired`.
- **One subject per target.** The events of a delivery are about its session (the event's lane) or its machine terminal (`terminal_id`), so they show in the audit beside the pane's other events. The catalog leaves their subject empty and `Event.SubjectOf` decides, as it does for `usage.minute`. They name no file, path or content.
- **The control of an attach.** The route takes the attach's refusals, and an observed session needs `"confirm": "observed"`, which the page sends once the owner confirmed taking control. Only the owner's routes make a delivery.
- **Quoting.** A path of letters, digits and `_@%+=:,./-` is typed as it is; any other in single quotes, `'` written `'\''`. The paths are followed by a space, so the owner types the message after them.
- **The fetch is shared.** `daemon.FetchFiles` and `daemon.PruneFiles` serve both the files of messages and the deliveries, so the two keep one rule for names, modes and checks.
- **The screen's fit.** xterm.js's fit reads the screen's CSS height, which counted the screen's padding under `border-box`: depending on the height, the last row hid under what follows the screen. The progress line made it show; the screen is now `content-box`, and the browser test checks that the rows fit.

## Tests

- `go test -race ./...` on SQLite and on Postgres 16 (tmpfs container), `node --test web/app/*.test.js`, `golangci-lint run ./...` (2.15.0, and with `--build-tags browser` for the browser tests), `make hygiene`.
- New: the store's deliveries on both backends (claims, refusals, repeat and conflict, desired items for a session and a terminal, `MachineAttachment`, settling once, expiry without a write, retention), the schemas' parity and the copy order; the console's routes (refusals in order, observed confirmation, desired item, repeat, settling); `atcd`'s handler against real tmux (fetch into `uploads/` with modes, typed paths without Enter in a shell and in a fake Claude session, applied once, and each failure code); the end-to-end path with a real `atcd` and tmux (`internal/integration`); `termfiles.js`; and a browser test of Add photo, paste and drop on a desk and a phone, light and dark, read-only, too many files and an older `atcd`, with screenshots.

## Not done

- A delivery does not outlive its pane: when the session ends or the terminal closes before `atcd` types, it leaves desired state and expires, or fails with `no_pane`, and the owner sends again.
- The page does not retry an upload that failed; the owner picks the files again.
