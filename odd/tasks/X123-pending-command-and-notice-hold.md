# X123 A pending command stranded forever, and console notices held by the hourly limit

Branch `fix/x123-pending-command-notice-hold`. Specs: coordinators.md ("Commands when idle", Expiry), messaging.md ("Guards", Held means).

## Scope

Two defects found by a hunt of messaging and coordinators:

- **A pending command could stay in `pending_commands` forever.** When the command timer fired, `expireCommands` read the clock again after `ExpirePendingCommands` returned and dropped from memory every command due by that later time, as if it had left the table. A command that fell due while the expiry's transaction ran (two `when_idle` commands queued a millisecond apart, as a coordinator's parallel tool calls do) was never seen by the store's read and never deleted, but the module forgot it and armed no timer for it. Its row stayed until the console restarted: no `session.command_expired`, and its worker stayed out of the idle-worker safeguard, which checks `pending_commands`.
- **The console's notices to a session were held by the project's hourly limit.** `store.DesiredMessages` exempted the console's own messages from the kill-switch hold but not from the 300-an-hour project hold, so once a project was flooded its sessions got no waiting-input notice, launch-queue notice or approval outcome for up to an hour, or the notice expired. messaging.md already says console notices bypass message holds.

## Decisions

- **The store says what time it compared against.** `ExpirePendingCommands` now returns `asOf`, the time its read used, besides what it expired. The module forgets the commands it expired and any other it holds due by `asOf` (typed or replaced meanwhile, as before), and keeps every command due after `asOf`, so the timer, re-armed for an expiry already past, fires again at once. No new lock, and the module's clock is no longer compared with the store's.
- **Console notices are never held, but still count.** `DesiredMessages` offers a queued message with `from_kind = 'system'` whatever the project's count. Such notices still count toward the project's 300, as they did: whether they should is a separate question, and counting them changes nothing for the notices themselves.

## Tests

- `internal/console/coordinators`: `TestCommandDueWhileTheExpiryRunsStillExpires` queues two `when_idle` commands a millisecond apart and moves the clock a millisecond during the expiry's `DELETE`; the second command must stay in the module's memory and then expire with its own `session.command_expired`. It failed on `origin/main` on SQLite and Postgres.
- `internal/console/messaging`: `TestConsoleNoticeToASessionOfASaturatedProjectIsNotHeld` fills a project's hour, then has the console notice a session of it; the notice must be in its machine's desired state. It failed on `origin/main` on SQLite and Postgres.
- `internal/store`: `TestExpirePendingCommands` checks the returned `asOf`.

Validation, with Go 1.26.12 and `-race` under temporary homes: `internal/store`, `internal/console`, `internal/console/coordinators` and `internal/console/messaging` on SQLite and on a disposable Postgres 16 in tmpfs; the two new tests 20 times in a row on one CPU under load, on both databases; `golangci-lint`; `make hygiene`.
