# X177 Pinned image render capacity

Branch `fix/x177-pinned-notes`. Specs: messaging.md ("Owner attachment notes"),
owner-requests.md ("Owner notes on attachments").

## Scope

Release a completed image render's concurrency slot before publishing its result.
Previously the buffered result could wake the caller before the worker's deferred
release ran. Following renders could then report exhausted capacity despite the
completed work, omitting annotated images from the owner's answer.

Keep the two-render concurrency limit and retain admission for timed-out work
until its decoder exits. Keep the five attachment slots: notes.md followed by up
to four annotated images, with every note and omission reason preserved as text.

## Decisions

No new product decisions. Clarify slot reuse and the existing answer attachment
budget in the specs.

## Tests

The regression runs two callers through repeated small image renders, with no
more callers than available slots. On the original product code it failed with
`render capacity exhausted` in eight of twenty race-enabled runs; after ordering
release before completion, twenty runs passed. A second original-code check
failed seven of twenty runs.

The existing five-image answer test remains unchanged. On the original product
code it passed 200 consecutive race-enabled runs under CPU load on each of
SQLite and Postgres; the focused regression exposes the scheduling window that
this larger scenario did not reproduce locally.

Final validation passed:

- `go test -race ./internal/console/messaging ./internal/console/requests` on
  SQLite and Postgres.
- `scripts/stress.sh -n 20 -run '^TestNoteRender' ./internal/console/messaging
  -run '^TestOwnerAnswerWithFivePinnedImagesKeepsAllNotes$'
  ./internal/console/requests` on each backend: all five renderer tests and the
  five-image answer test passed twenty consecutive runs under CPU load with the
  race detector, including the timeout admission test.
- `mise x golangci-lint@2.15.0 -- make lint` and a final
  `golangci-lint run --build-tags browser ./...`: no issues.
- `make hygiene` after committing.

## Not done

No UI or schema changes.
