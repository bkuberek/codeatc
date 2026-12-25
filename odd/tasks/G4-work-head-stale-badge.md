# G4 Work head commit and stale badge

Branch `feat/limits-head`. Specs: work.md ("Head commit and stale review"), worker-protocol.md ("Work head reads").

## Scope

Show a tracked item's head commit on its card, list row, radar card, and sheet. A ledger's Head column wins; otherwise the newest associated session's branch supplies its tip. Ready and approved heads carry a stale badge when their branch tip differs or their current base has commits outside the head.

## Decisions

The tracker machine reads local refs only, through the existing viewed Work relay. It never fetches or changes a checkout. The console reuses its batched session read and join rules to send item/branch/repository hints. The daemon confines Git reads to registered repository checkouts, independently of a folder that holds the ledger. It reads refs once per relevant checkout and bounds ancestry comparisons, command output, and command time.

Git facts are refreshed independently of cached tracker parses and participate in the snapshot hash. Missing refs and failed reads remain unknown. The badge describes local evidence and changes no approval or tracker state. The existing relay interval, refresh throttle, and idle close govern these reads; no commit data is persisted. No migration is needed.

## Tests

- Go race tests for daemon Work readers, console Work, and protocol pass on SQLite and Postgres.
- Disposable Git fixtures cover ledger precedence, session-tip fallback, ready/approved states, moved branch tips, moved bases, missing refs, invalid commit expressions, cancellation, and detail/snapshot consistency without editing the ledger.
- Browser coverage drives the real reader and relay from a fixture repository and checks cards, list rows, and asynchronously loaded sheets at desktop and phone sizes in light and dark themes. Eight screenshots were captured; representative desktop and phone captures were visually reviewed.
- All 271 Node tests pass. `golangci-lint run` passes.

## Not done

Reads use the tracker machine's available local refs and cannot verify unseen remote changes. Older daemons return no verified head facts. Projects without a readable tracker retain their existing reported-items view without a Git relay.
