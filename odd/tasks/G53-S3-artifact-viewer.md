# G53-S3 Artifact viewer

Branch `feat/0016-s3-viewer`. Proposal 0016, slice S3. Specs: messaging.md ("Attachments", "The artifact viewer"), console-api.md ("Messages", "Web UI", "Tests of the UI"), owner-requests.md ("The Approvals page"), security.md ("Attachments", "Serving"), demo.md.

## Scope

One viewer for every file a session attaches, in place of the inline previews of release A2:

- `web/app/viewer.js` (`LabViewer`): a file's tile (`card`, `cards`), the viewer (`viewer`), the lightbox (`open`) and a file's own page (`page`, `#/attachments/<id>`). An image at Fit or 100% with Compare for its versions, a PDF as its glyph with Open in a tab, markdown rendered by `markdown.js`, text and logs as numbered lines, HTML in its sandboxed frame at Desk, Tablet or Phone width; versions, Full screen, Open in a tab, Download and Close in the bar.
- `web/app/review.js` (`LabReview`): the file beside its request on the Approvals page on a desk (`#/approvals?request=<id>&review=<file>`, the request card as the rail), and the review page on a phone (`#/approvals/<id>/review/<file>`) with a sticky Answer… bar that opens the card's comment and options in a sheet.
- `web/app/files.js` draws tiles for the inbox, threads, a session's conversation, a project's threads and broadcasts, with each file's sender and time, and a thread's files for its versions.
- `GET /v1/attachments/{id}/view`: a PDF or an image, inline, for a tab of its own (`console.ViewHeaders`); `view_url` on the message and request views.
- The demo's tidewater worker attaches a markdown note, a PNG chart, a PDF estimate and the HTML table to its retention question, and a dry run's log to its backfill question.

Left to other slices: the notes column (S6, the viewer leaves `aside.vw-notes[data-hook="notes"]` empty) and S2's decision pane as the rail (the Approvals page uses `LabApprovals.reviewBeside` when it exists, and today's request card until then).

## Decisions

- **Versions** are the files of the same name in the same thread, or among one request's files, oldest first by their message's time. The viewer reads them from the files it is given; nothing new is stored (proposal 0016, open question 6). A session's conversation holds several threads, so each message reads the versions of its own thread (`LabFiles.threadFiles(messages, threadId)`).
- **Text, markdown and logs** are read from the file's own route (`GET /v1/attachments/{id}`, at most 1 MiB) and drawn by the UI as text or through `markdown.js`; **HTML** runs only through the artifact route in `<iframe sandbox="allow-scripts">`. The view route serves neither: it answers `404` for every type but a PDF or an image.
- **A tile reads at most 16 KiB** of a document for its first lines: the attachment route does not honour `Range`, so the tile reads the stream and cancels it once it holds 16 KiB, and keeps no byte past them.
- **A PDF opens in a tab of its own, never in a frame of the console's page.** Chrome's PDF viewer ignores the view route's `sandbox` header: a PDF at the route has the console's origin, opened in a tab or framed, and the console's page can read a framed PDF's document; a GIF at the same route gets origin `null`. A link annotation in a PDF framed in the viewer, pressed, navigated the console's page itself to the link. So the viewer draws a PDF as its glyph with Open in a tab (the view route, `noopener noreferrer`), and the route's header refuses every frame (`frame-ancestors 'none'`, which Chrome applies to a PDF and keeps a top-level PDF drawn). What keeps a PDF from acting as the owner is that the route serves only bytes sniffed as a PDF or an image, with `nosniff`, and that Chrome's PDF viewer runs no script of the document: a PDF/HTML polyglot and a PDF with JavaScript actions toward the console ran nothing and sent nothing, in a tab and in a frame. The header stays, for the sandbox it gives an image and as a second wall.
- **Open in a tab of a markdown or text file opens its own page of the UI** (`#/attachments/<id>`, drawn by the viewer from the file's route and its headers), not the file's download: the view route stays closed to text, and text is drawn only as text or through `markdown.js`. The prototype opens at its artifact route, a PDF or an image at the view route.
- **The file beside its request outlives the answer.** The Approvals page reads the request under review on every refresh when its list does not hold it (it lists open requests only), so after an answer from the rail, or for a link to a request decided before, the rail shows how it ended and the viewer stays as it was; a failed read keeps the last one. When the request is unknown or no longer has the file, the view closes: the viewer and its Escape listener go, the filters come back, and the address drops `&review=` in place (`location.replace`). `LabReview.beside`'s `destroy` may be called again, and a refresh that fails keeps the view.
- **An HTML tile's preview runs no script:** `sandbox=""` under the artifact route's header, at `#preview`, so the preview shows the page's markup only and a hostile prototype can do nothing from a tile. The probe test runs the hostile file in the viewer's frame beside its request.
- **The phone reaches review as a page**, not a lightbox, so Back returns to Approvals and the Answer… bar stays within thumb reach; a desk visiting the phone address is sent to the beside view, and a phone visiting the beside address to the page.
- **The PDF tests need a PDF viewer.** Chrome has one; its headless shell downloads a PDF. The tests read `navigator.pdfViewerEnabled` and skip with that reason in the headless shell; under `ATC_BROWSER_TESTS=1` any other browser without one fails them, so CI's Chrome (`browser-actions/setup-chrome`, stable) runs them.

## Tests

- `go test -race` of `internal/console`, `internal/console/requests`, `internal/console/messaging`, `internal/protocol` and `internal/console/webui`: pass; `internal/console/requests` and `internal/console/messaging` on Postgres 16 too: pass.
- `node --test web/app/*.test.js`: pass. `viewer.test.js`: Open in a tab's routes per type, a file page's headers, a tile's 16 KiB read of a 1 MiB log, no frame of a PDF. `files.test.js`: versions per thread (the conversation's case), the read cap, and `review.js` in the guards against `message` listeners and markup from strings. `review.test.js`: the beside view takes back its Escape listener and full screen on `destroy`, once or twice.
- `TestTheViewRoute`: the view route's headers (`frame-ancestors 'none'`), `404` for text, markdown, HTML and a page named `.pdf`, a PDF/HTML polyglot served as a PDF.
- Browser tests, in Chrome's headless shell and in Chrome for Testing 156 (the stand-in for Chrome stable): `TestTheArtifactViewer`, `TestTheViewRouteIsNeverFramed`, `TestOpenInATabDrawsADocumentOnItsPage`, `TestTheFileBesideItsRequestOutlivesTheAnswer` (new: answered from the rail, a decided request, Close, a missing file, the Escape listener counted), `TestAttachmentPreviewOverflow`, `TestMessageFileDrawer`, `TestAnHTMLArtifactCannotActAsTheOwner`, `TestABrowsedHTMLFileCannotActAsTheOwner` and the Approvals tests: pass. `TestAPDFRunsNoScriptAsTheOwner` and `TestALinkInAPDFMovesOnlyItsOwnTab` (new): pass in Chrome, skipped in the headless shell.
- On the base commit `TestTheFileBesideItsRequestOutlivesTheAnswer` fails: the page never reads the answered request again. With `frame-ancestors 'self'`, `TestTheViewRouteIsNeverFramed` and `TestAPDFRunsNoScriptAsTheOwner` fail.
- `make stress` on the new and changed browser tests: 20 runs in a row with `-race` under CPU load, in Chrome.
- `golangci-lint run --build-tags browser ./...`: no issue. `make hygiene`: pass.

## Not done

- The notes on a file (slice S6).
- The demo shows no versions: its files go in separate requests, and a version needs the same name twice in one thread.

## Follow-ups

- PDF pages drawn by a vendored pdf.js inside a sandboxed frame, so a PDF shows in the viewer again without the browser's PDF viewer: with slice S6b, which also needs it for pins on a PDF's pages.
