# X28 Testing, CI and releases: a design

Branch `design/test-ci`. Proposal: [testing-and-ci.md](../../docs/proposals/0008-testing-and-ci.md). Specs: none changed; the proposal lists the specs each rollout step changes.

## Scope

Evidence and design only: how CodeATC tests, runs CI and releases so that `main` stays green and a release does not wait on a rerun. No product code, test or workflow changes. The owner decides the open questions at the end of the proposal; each rollout step is a later task.

## Evidence gathered

- Every CI run from the v0.10.0 release pull request to v0.19.0 (54 runs, 16 pushes to `main`), every failed job of every attempt, and the first failing test of each, from the Actions API and `gh run view --attempt 1 --log-failed`, classified against the records X1, X12 to X15, X17, X18, X20 and X22.
- Job durations from the jobs API, package durations from the logs of the two latest green runs on `main`, and test durations from a local `-json` run.
- The time from each push to `main` to its finished Release run.
- Branch protection (`strict: false`, merge commits only, auto-merge off) and the repository's owner type (a personal account).
- For X27: the tree `main` failed on first (`adbfeb4`) is identical to the `pull/41/merge` tree that passed on the pull request, so the failure is not merge skew.

## Decisions

- **Up-to-date branches, not a merge queue.** GitHub offers merge queues only to repositories owned by an organization; moving the repository would change the Go module path. Only 1 of 16 merges was behind `main`, so the up-to-date rule costs about one extra CI run per 16 merges.
- **Release from the newest green commit, on demand and daily**, with a gate on untriaged failures, because a green rerun shipped two product races (v0.15.0, v0.15.2) and a red tip stalled six releases.
- **A failure ledger before any quarantine**, so that no rerun is silent and a quarantine always has an issue, an owner and an expiry.
- The proposal is named `testing-and-ci.md`, as the task asked, not numbered like 0001 to 0007.

## Tests

Documentation only: `make hygiene`.

## Not done

Every rollout step of the proposal; each is a later task with its own acceptance check.
