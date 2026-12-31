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

## Not done

No full-suite or browser run; validation covers discovery and its integration callers.
