# X134 A status line reading replayed after a restart goes out with no subscription

Branch `fix/x134-macos-statusline`. Specs: metrics.md ("Subscription detection and assignment"), data-model.md ("Subscriptions").

## Scope

One Claude status line reading of a macOS machine reached the console with no subscription, 27 seconds after an attributed reading of the same window, while detection had a key and reported no change for 25 minutes. The cause is not macOS, and not the identity read. The steps below are what the console's rows and the code show; the replayed copy itself was not observed.

The status line reader keeps what it reported in memory only. After a restart of `atcd` it reads the newest reading of each window again. The reading in question was written before the restart, and the console had most likely dropped its first copy as within a minute of the attributed reading before it. The restart replayed it: it was written more than a minute before the first detection of the new run, so `TagUsage` left it unattributed ("the daemon does not guess which account produced it"). The console keys a reading by provider, window, machine and instant, and drops one only when a reading of the same subscription is within a minute, so it stored the unattributed copy. Every restart can do this for the newest reading of each idle window. When the console already holds the first copy at the same instant, the primary key drops the replay, which is why most restarts leave no trace.

The reading, and the same-instant rows around it, match this on the console's data: the machine's `usage.subscription` events were at its start and at the next restart, the two attributed neighbors were the machine's own, and the unattributed row's time was 25 minutes before the restart.

The change: a `usage.window` reading from the status line that is more than a minute older than the provider's first detection of this run is not journaled while detection has a key for the provider. With no key it is journaled unattributed, as before. A reading written after the first detection, but before a later change of login in the same run, is unaffected by this discard rule.

## Decisions

- **Discard, not attribute.** The drop file names no login, so a reading from before the first detection may belong to another one; attributing it would guess. Persisting the detection across restarts, so the reading could be attributed, was left out as in X77.
- **Age determines the discard.** The rule also drops a reading written while `atcd` was down that the console never received. The drop file names no login, so attributing this never-sent reading would guess. The specs state this case explicitly; the review correction changes no code.
- **Discard, not report unattributed.** With a key, the machine's current windows come from its subscription's readings and ignore unattributed ones, so the replayed copy only adds a row to the "Unattributed" history.
- **In `HoldUsage`, the one place every `usage.window` passes before the journal.** It covers the reading that waits for the first detection (it is checked again when released) and a reading read after it. The check needs the time of the first detection of the run, kept apart from the time of the last change of key, so a login change that the run saw keeps its rule.
- **Only the status line.** Rollout readings of Codex come from session discovery, which keeps its own offsets and does not replay.

## Tests

- `go test -race ./internal/daemon/usage/`: `TestARestartDoesNotReplayAnOldStatuslineReadingUnattributed` (fails before the change: the replayed reading is journaled with no key; after it, nothing is journaled, and the next reading of the status line carries the key), `TestARestartKeepsAFreshStatuslineReading`, `TestARestartReportsAnOldStatuslineReadingWhenTheMachineHasNoKey` and `TestAReadingBeforeALaterLoginChangeIsStillReportedUnattributed` (these pass before and after, and pin what does not change).

The wording-only review correction was verified with `go test -race ./internal/daemon/usage/`, `golangci-lint run`, and `make hygiene`. No code or tests changed.

## Not done

- A reading never reported because `atcd` was down for longer than a minute before the detection is no longer sent as an unattributed row.
