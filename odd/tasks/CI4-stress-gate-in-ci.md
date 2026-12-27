# CI4 Stress gate in CI

Branch `ci/stress-gate`. Specs: deployment.md ("Continuous integration", "Pull-request stress gate"); proposal 0008 ("Determinism", rollout step 4).

## Scope

Add the pull-request-only `stress` job to the required `tests` aggregate without changing branch protection. Select each test whose own lines changed against the pull-request base; new test files count whole. Run Go tests 20 times with the race detector beside two CPU loaders, browser tests 10 times, using Postgres and Chrome stable. Browser selection uses the unsharded package directly, independent of the browser jobs' sharding.

Keep local helper-aware stress selection unchanged. Exclude CI2's quarantined package/test pairs from changed and explicitly requested tests. Document the contributor and CI contracts. Release gates, browser sharding and polling-helper changes are outside this task.

## Decisions

- A `Stress-Tests:` description line accepts exact existing top-level names, separated by spaces or commas; multiple lines combine. Resolve names across tracked test files, union them with changed tests, then apply quarantine exclusions. Reject empty, unknown and invalid names. Pass the description through an environment variable, never executable shell interpolation. Description edits trigger a new run.
- Check out the pull-request head, not the synthetic merge commit, so the merge-base comparison describes the branch. Select before installing tmux or Chrome to keep docs-only requests fast.
- Keep the hard job limit at 25 minutes. Start a shared 22-minute deadline at selection, including dependency installation time, reserving headroom for checkout, toolchain setup and reporting. Bound builds and test runs by the remaining time; budget exhaustion fails with the complete selection, never a sample.
- Accept a skipped stress dependency only outside pull requests. Quarantine remains outside the required aggregate. Update CI2's workflow-contract assertion for the new dependency.

## Tests

- `go test -race ./scripts/changedtests/ ./scripts/quarantine/` passed with Go 1.26.12 under temporary homes and the existing module/build caches. No store package changed.
- `scripts/stress.sh -run '^Test' ./scripts/changedtests` passed 160 top-level runs; the same command for `./scripts/quarantine` passed 280. `STRESS_CI=1 scripts/stress.sh -direct -b origin/main` passed all 60 selected runs. On the local macOS worker, these ran beside two loaders without CPU pinning; the CI acceptance runs used CPUs `0,1`.
- A zero-budget smoke check exited 1 and printed the complete selection. Parser/selection regressions cover combined trailers, duplicate additions, shell syntax, patterns, subtests, unknown names, browser build tags, package-scoped quarantine and an entirely quarantined selection.
- `actionlint`, `shellcheck scripts/stress.sh`, `scripts/test-packages.sh check` and installed golangci-lint 2.15.0 with `GOOS=linux` passed. Run package classification natively before Linux lint: applying `GOOS=linux` to `make lint` would cross-compile its executed helper.
- `make hygiene` passed after committing, with its exit code checked.

Throwaway pull requests used a disposable base containing this implementation with unrelated CI jobs disabled to isolate stress behavior and runner usage. Each had a real Postgres service; no test-service stubs were used. All four requests were closed and all acceptance branches deleted after collecting evidence.

| Acceptance | Throwaway PR / CI run | Evidence | Stress runner time |
|---|---|---|---|
| Docs-only | #55 / `52057609447` | Success; dependency installation and execution skipped | 26 s / 0.43 min |
| One failure per ten runs | #56 / `52057613463` | `TestCI4OneInTen` selected; two failures in 20 runs; job failed | 57 s / 0.95 min |
| Browser and named trailer | #57 / `52057617066` | New `TestCI4ChromeStable` passed 10 runs in Chrome stable 159; unchanged `TestParseDiffKeepsTheNewSideOfEachHunk` added by the trailer passed 20 runs | 85 s / 1.42 min |
| Hostile trailer | #58 / `52057619435` | Shell-expression name rejected during selection with exit 1, before dependency installation | 24 s / 0.40 min |

Total stress runner time: 192 seconds (3.20 minutes); per-job whole-minute rounding totals 5 runner minutes. The failure-ledger workflows for the deliberately failing requests completed successfully and opened no issues: stress is not one of the ledger's test-artifact producers. The ledger issue list was checked. No screenshots apply to this CI-only change.

## Not done

No real feature pull request was opened; the coordinator owns it. The full Go suite was not run locally: CI owns it. Browser acceptance exercised the unsharded browser package in Chrome stable, not the whole browser suite. Subsequent proposal rollout steps are unchanged.
