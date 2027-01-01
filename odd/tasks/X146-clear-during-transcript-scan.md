# X146 Preserve final usage during transcript scans

Branch `fix/x146-clear-during-transcript-scan`. Spec: [session discovery](../../docs/specs/session-discovery.md), "Merge algorithm," "Reading files," and "Report to the console."

## Scope

Retain unfinished Claude transcript and subagent scans when a generation ends through `/clear` or process exit. Report their final cumulative usage under the original lane and generation once all known bytes have been scanned. Keep the shared scan budget and let the next generation proceed independently.

## Decisions

Persist pending scan ownership and the last reported counters in `lanes.json`; the existing offset cache resumes the scans after a daemon restart. Neither file stores transcript content. A scan that previously reached the end still needs final scanning when appended bytes remain unread. Release retired scan references after completion, and suppress an unchanged final usage report.

## Tests

The seven regression scenarios fail on the unchanged base: clearing during initial scanning, an unfinished subagent scan, restarting after clearing, process exit, restarting after exit, clearing followed by exit, and unread appended usage after an earlier report. The base loses all 140 output tokens in the initial-scan case and the final 11 output tokens in the earlier-report case.

Validation uses Go 1.26.12 under a temporary home:

- `go test -race ./internal/discovery ./internal/integration` on SQLite.
- `go test -race ./internal/integration` on disposable Postgres 16 with its data in tmpfs.
- `make stress STRESS_ARGS='-run TestClearDuringBackscanKeepsFinalUsage ./internal/discovery'`: 20 repetitions with the race detector on two CPUs under load.
- `scripts/test-packages.sh check` and golangci-lint 2.15.0 with the browser build tag. The lint run allows parallel runners because another checkout holds the shared runner lock.
- `make hygiene` after committing.

The tests use fixture processes and an advanced clock, with no sleeps. There is no UI change.

## Review fixes

The review asked for three changes.

- **Bounded retirement.** A pending final scan whose transcript was deleted or cannot be read never finished, so it stayed in memory and in `lanes.json` forever. Each pending scan now records when its generation ended; one that has not finished 15 minutes later is abandoned without a report and logged, and the age survives a restart. At most 32 wait at once, oldest dropped first. Entries written before this change get their age stamped on the first cycle.
- **Cost-only corrections.** The final report of a deferred generation compared token counters only, so a status-line cost that changed between the last report and the end of the scan was suppressed. The engine now remembers the last `usage.session` payload it emitted or held for the session, cost included, and the pending path selects the cost before comparing with it. The pending path builds its payload with `costOf`, which X147 keeps, rather than the engine's `usagePayload` method, which X147 turns into a package function. Deferral moved out of `emitRetired` into `deferRetired`, so `emitRetired` is again as on main and X147's edits to it apply unchanged.
- **Restart with a prior report.** New scenarios combine a prior report with a restart during the final scan and a second restart after it finished, and a plain restart after completion; both assert the exact number of reports for the original lane and generation, the final counters, and no duplicate after the restart.

New scenarios cover a deleted transcript and an unreadable one, each with and without a restart, and a transcript truncated during the final scan through a restart. `TestDeferredFinalUsageCarriesCostOnlyCorrection` reports at one cost, appends non-usage bytes, changes the old session's cost, clears, and expects the final report at the new cost with unchanged counters, while the next generation keeps its own cost. `TestPendingFinalScansAreBounded` loads 40 pending scans from `lanes.json` and checks the limit and the expiry. Disabling the age and count limits fails the missing, unreadable and bounded tests; dropping the cost from the final payload fails the cost test.

## Not done

No full-suite or browser run; validation covers discovery and its integration callers.
