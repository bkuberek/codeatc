# X77 Window readings with no subscription

Branch `fix/x77-null-subscription`. Specs: metrics.md ("Subscription detection and assignment"), data-model.md ("Subscriptions").

## Scope

After a release rollout, a few `provider_windows` rows recorded around the `atcd` and `atc-tower` restart had a null `subscription_id`, on machines that each have a detected account. The live counts over 7 days (read-only, by the operator) showed a wider pattern: about 1,100 Codex readings with source `codex_token_count` and about 900 Claude status line readings were unattributed.

The console is not the cause. It attributes a reading from the key in the event and the machine's manual assignment, in the same transaction, with no state that a restart loses. A row is null when `atcd` sends no key. `atcd` had three ways of doing that:

- **Codex rollout readings were never tagged.** Session discovery hands its events to the journal already encoded as JSON. `TagUsage` matched only the typed `UsageWindow` payload, so a Codex window read from a rollout always went out with no key. The attributed `codex_token_count` rows come from `atcd`'s own app-server reads, which use the same source name. Every unattributed Codex row in the sample came from rollouts.
- **A failed Codex read cleared detection.** When the detection pass's app-server read timed out or got no answer, the pass reported Codex with an empty key. Until the next pass, about a minute later, every Codex reading went out unattributed, and the machine briefly showed no account. Over 24 hours, 20 of 21 empty-key `usage.subscription` events were Codex ones, typically followed by a good one 36 to 59 seconds later, and one cluster hit four machines at once.
- **Readings right after a start.** Until the console sends the HMAC secret and a detection pass runs, `atcd` knows no key, so the status line and rollout readings of the first seconds after a restart went out with none. These are the rows in the report: within 4 seconds of the restart.

Most of the Claude rows (826 of 917) predate subscription attribution and are null by design. The remaining 91 fit the start case.

The change:

- `TagUsage` decodes an encoded `usage.window` before tagging it, so rollout readings carry the detected key.
- A failed Codex read leaves the last detection as it is. Only reads that have failed for 10 minutes since the last good one, or since the start, report an empty key. An answer with no account still clears detection at once.
- For 5 minutes after `atcd` starts, a window reading of a provider with no detection pass since the secret arrived waits in memory, at most 256 of them. The first pass releases it with its key. With no pass in that time (an older console, a refused env file), the waiting readings go out unattributed, as before.
- data-model.md says which null rows are still expected. Readers already handle them: launch ceilings, role ranking and `atc hosts` read unattributed rows only for a machine on no subscription of that provider, and the Usage page shows them as "Unattributed".

## Decisions

- Fixed in `atcd`, not the console. Falling back to the machine's stored detection at ingest would also attribute the readings that the spec deliberately leaves unattributed (older than the current login), because the console cannot tell those from readings sent before detection ran.
- The wait is in `atcd`'s `Emit` path (`HoldUsage`), so it covers every source of window readings: the drop files, the Codex probe, and session discovery. No caller reads the event that `Emit` returns, so a held reading looks journaled to its source.
- The wait is bounded in time and in count, so a machine whose detection never runs still reports its windows after 5 minutes.
- Persisting detection across restarts, to attribute drop files written just before a restart, is not done. Those readings are usually already stored, and the data showed no rows from it.

## Tests

- `go test -race ./internal/daemon/usage/`: `TestARolloutWindowCarriesTheCodexKey`, `TestAFailedCodexReadKeepsTheDetection` (a failed read reports nothing and keeps the key; failures past 10 minutes report an empty key), `TestAWindowWaitsForTheFirstDetection` (held before the secret and before the first pass, released with the key, not held afterwards) and `TestHeldWindowsGoOutAfterTheWait`. The tests use the package's fake clock; none touches processes, timers or tmux.
- `go test -race ./internal/daemon/`, for `hostOf.Emit`, and the packages that emit or read windows: `internal/daemon/discover`, `internal/discovery`, `internal/integration`, `cmd/atcd`.

## Not done

- `session_usage` rows from transcripts are all unattributed too (the same 7-day sample: every Claude and Codex transcript row). Discovery's `usage.session` payload carries no provider, so `TagUsage` cannot pick a key for it. This is a separate fix, reported to the coordinator.

## Review fixes

A Claude review asked for one fix and four smaller changes.

- **Held readings survive a stop.** A held reading lived only in memory, and `Collector.Run`'s graceful stop flushed open minutes but not held windows. A restart within the hold dropped them, while session discovery had already moved its offsets past them; before X77 they were journaled, unattributed. On stop, `Run` now journals every held reading with the flush context (`releaseHeld`), tagged with whatever detection knows, and holds nothing after it. metrics.md and data-model.md say so.
- **The Codex keep after a sign-in.** metrics.md now states the keep's cost: when the login changes outside CodeATC and the reads then fail, rollout readings of the new login carry the old key for up to 10 minutes. After a provider sign-in through CodeATC (`WakeSubscriptions`), the next failed read keeps nothing and reports an empty key. The wake flag is taken before the read, so a wake during a read stands for the next pass.
- **Bounds in the spec.** The fallback fires on the first detection tick after the 5 minutes (up to about 6 minutes, plus the Codex read's timeout); past 256 held readings a newer one is journaled at once, ahead of the held ones; a release whose journal write fails is logged and dropped, not retried. Retrying would keep a reading in memory past the wait with nothing to bound it.

Tests added:

- `TestAStopJournalsTheHeldWindows` (`internal/daemon/usage`): `Run` with a held reading and an ended context journals it, and holds nothing after.
- `TestAFailedCodexReadAfterASignInClearsTheDetection`: after `WakeSubscriptions`, a failed read reports an empty key and rollout windows carry none.
- `TestACodexAnswerWithNoAccountClearsTheDetectionAtOnce`: the poll path, with a key detected, then an answer with no `accountId` inside the keep, reports an empty key on that pass.
- `TestHostEmitHoldsAWindowAndTagsItsRelease` (`internal/daemon`): a fake `Metrics` with `HoldUsage` and `TagUsage` behind a real `atcd`; the host holds before tagging, journals nothing for the held reading, and tags its release. Checked to fail with the hold dropped and with tagging moved before the hold; the stop and sign-in tests fail without their fixes.
