# X84 A newer window reading within a minute of a stored one is dropped

Branch `fix/x84-window-reading`. Specs: data-model.md ("Usage snapshots"), worker-protocol.md (`usage.window`), metrics.md ("What it reports").

## Scope

`atcd` spaces two reports of a changed window by the wall-clock time of its last report, but stamps each `usage.window` event with the reading's observed time. The console dropped any reading observed within 60 seconds of a stored row of the same key, before or after it. So when the status line wrote 85% and then 100% fifty seconds later, `atcd` held the 100% for the rest of the minute and sent it with its real observed time, and the console dropped it. A session that has hit its limit stops rendering the status line, so the drop file never changes again and `atcd` never re-sends the reading: the console kept 85% as the current window until the reset, and the coordinator ceiling let launches start on an exhausted account.

`RecordProviderWindow` now lets the newer reading win. The table still keeps at most one row per minute per `(provider, window_name, machine_id, subscription_id)`.

## Decisions

- A reading within a minute of a stored row of its key replaces that row when it is newer than every row of the key within the minute; otherwise it is dropped. Rows of a key are at least a minute apart, so at most one older row lies within the minute before a reading, and moving it forward keeps the rows a minute apart.
- A reading of the same instant as a stored row is dropped, as before, and so is a replacement whose instant another subscription's row already holds (the primary key has no subscription).
- The replacement is an `UPDATE` of the older row, then the old guarded `INSERT` when nothing was replaced. Console event application runs both in its transaction.
- `atcd` is unchanged: gating its minimum gap on observed time would still send a held change with its real observed time, so the console has to accept it.

## Tests

- `TestProviderWindowNewerReadingWithinAMinuteIsKept` (the Q3 hunt's failing test) failed on `origin/main` on SQLite and Postgres (the current reading stayed 85%) and passes with the fix on both.
- `TestProviderWindowsKeepAtMostOneReadingPerMinute` now asserts the new rule: a newer reading within the minute replaces the row, an older or same-instant one is dropped, a reading two minutes later adds a row.
- `go test -race` of `internal/store`, `internal/console`, `internal/console/{coordinators,logins,metrics,schedules}` and `internal/demo` on SQLite and on Postgres 16 in tmpfs, and `internal/daemon/usage`: pass.
- Both window tests, `-race -count=20` pinned to one CPU beside a busy loop, on SQLite and Postgres: pass.
- `golangci-lint run` on the changed packages: 0 issues.

## Not done

The Q3 hunt's daemon-side test (two reports under a minute apart in observed time) is not added: it asserts `atcd` behaviour this fix keeps on purpose.

## Review fix

A review found that the `UPDATE` moved every row of the key in the minute before the reading. `MergeSubscriptions` relabels `provider_windows` rows without spacing them, so a merged key can hold two rows less than a minute apart; a newer reading within a minute of both moved both onto one primary key, and the event was refused with `ErrConflict` (the X84 symptom again).

The `UPDATE` now moves only the row with the newest `observed_at` of the key in the minute before the reading. The older close row stays, as the merge left it.

- `TestProviderWindowAfterMergeMovesOnlyTheNewestRow` (SQLite and Postgres) merges two keys with rows 20 s apart and records a reading 50 s after the first; it failed with a UNIQUE/23505 conflict before the fix.
- `TestProviderWindowBoundaryAndBetweenRows` covers a reading exactly 60 s after a row (a new row) and a reading between two rows a minute apart (dropped).
