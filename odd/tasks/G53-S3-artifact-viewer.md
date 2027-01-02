# G53-S3 Artifact viewer

Branch `feat/0016-s3-viewer`. Proposal 0016, slice S3. Specs: messaging.md ("Attachments", "The artifact viewer"), console-api.md ("Messages", "Web UI", "Tests of the UI"), owner-requests.md ("The Approvals page"), security.md ("Attachments", "Serving"), demo.md.

## Scope

One viewer for every file a session attaches, in place of the inline previews of release A2:

- `web/app/viewer.js` (`LabViewer`): a file's tile (`card`, `cards`), the viewer (`viewer`) and the lightbox (`open`). An image at Fit or 100% with Compare for its versions, a PDF in the browser's viewer, markdown rendered by `markdown.js`, text and logs as numbered lines, HTML in its sandboxed frame at Desk, Tablet or Phone width; versions, Full screen, Open in a tab, Download and Close in the bar.
- `web/app/review.js` (`LabReview`): the file beside its request on the Approvals page on a desk (`#/approvals?request=<id>&review=<file>`, the request card as the rail), and the review page on a phone (`#/approvals/<id>/review/<file>`) with a sticky Answer… bar that opens the card's comment and options in a sheet.
- `web/app/files.js` draws tiles for the inbox, threads, a session's conversation, a project's threads and broadcasts, with each file's sender and time, and a thread's files for its versions.
- `GET /v1/attachments/{id}/view`: a PDF or an image, inline, for the viewer's frame (`console.ViewHeaders`); `view_url` on the message and request views.
- The demo's tidewater worker attaches a markdown note, a PNG chart, a PDF estimate and the HTML table to its retention question, and a dry run's log to its backfill question.

Left to other slices: the notes column (S6, the viewer leaves `aside.vw-notes[data-hook="notes"]` empty) and S2's decision pane as the rail (the Approvals page uses `LabApprovals.reviewBeside` when it exists, and today's request card until then).

## Decisions

- **Versions** are the files of the same name in the same thread, or among one request's files, oldest first by their message's time. The viewer reads them from the files it is given; nothing new is stored (proposal 0016, open question 6).
- **Text, markdown and logs** are read from the file's own route (`GET /v1/attachments/{id}`, at most 1 MiB) and drawn by the UI as text or through `markdown.js`; **HTML** runs only through the artifact route in `<iframe sandbox="allow-scripts">`. The view route serves neither: it answers `404` for every type but a PDF or an image.
- **A PDF's frame has no `sandbox` attribute.** Chrome draws no PDF in an `<iframe sandbox>`, with any flags, but does under a `sandbox` CSP header. The view route's header (`sandbox; default-src 'none'; …; frame-ancestors 'self'`) gives the document an opaque origin and no script, and only the console's page may frame it. The old note in console-api.md that Chrome draws no PDF "under a sandboxing policy" was about the frame attribute, and is replaced.
- **An HTML tile's preview runs no script:** `sandbox=""` under the artifact route's header, at `#preview`, so the preview shows the page's markup only and a hostile prototype can do nothing from a tile. The probe test now runs the hostile file in the viewer's frame beside its request.
- **The phone reaches review as a page**, not a lightbox, so Back returns to Approvals and the Answer… bar stays within thumb reach; a desk visiting the phone address is sent to the beside view, and a phone visiting the beside address to the page.

## Tests

- `go test -race` of `internal/console`, `internal/console/requests`, `internal/console/messaging`, `internal/protocol`, `internal/console/webui` and `internal/demo`: pass; `internal/console/requests` and `internal/console/messaging` on Postgres too: pass.
- `node --test web/app/*.test.js`: pass, with `viewer.test.js` and `review.test.js` new.
- Browser tests, in Chrome's headless shell and in Chrome stable: `TestTheArtifactViewer` (new; desk 1440×900 and phone 390×844, light and dark), `TestAttachmentPreviewOverflow` and `TestMessageFileDrawer` (rewritten to open the tile), `TestAnHTMLArtifactCannotActAsTheOwner` and `TestABrowsedHTMLFileCannotActAsTheOwner`, and the other inbox, thread, broadcast, conversation, approvals and files tests: pass.
- On the base commit `TestTheViewRoute` fails (`404`), as do `TestTheArtifactViewer`, the rewritten overflow and drawer tests, and the new node tests.
- `make stress` on the new and changed tests: 20 runs in a row with `-race` under CPU load.
- `golangci-lint run --build-tags browser ./...`: no issue. `make hygiene`: pass.

## Not done

- The notes on a file (slice S6).
- The demo shows no versions: its files go in separate requests, and a version needs the same name twice in one thread.
