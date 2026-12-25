# E5 GitLab tracker

Branch `feat/gitlab-tracker`. Specs: work.md ("Trackers," "GitLab," "Settings"), proposal 0003, coordinators.md ("The brief"), terminal.md ("Worktrees"), and data-model.md ("Projects").

## Scope

Add a read-only GitLab tracker for project issues on GitLab.com or a self-managed HTTPS API. The daemon uses the shared credential file and host-bound client, with an exact GitLab kind and API base. Reads work without a checkout through `AdaptAPIReader`. Project Settings includes the project path, API base, optional board, credential-file path, state mappings, tracker machine, and Test connection. The coordinator brief describes claims and closure through the agent's own GitLab tools. Launch and progress IDs accept local issue numbers and qualified subgroup paths, with `lab/issue-<iid>` worktree branches.

## Decisions

Optional project boards supply label-list state names for the project's issues. Their filters, assignee lists, and milestone lists do not narrow the issue list. List position then ID determines the first matching label, and unused label states remain available for mapping. Closed issues always remain done. Parent and dependency links are not fetched; the brief tells agents to inspect dependencies before choosing work.

Snapshots scan at most 500 issue records, open before recently closed, and report unscanned records using supplied totals or a lower bound. Pagination never follows server URLs; duplicate issue IDs and inconsistent page headers fail safely. Snapshot and detail share rate-limit backoff. Credentials reload before each request and upstream errors remain redacted.

Migration `0033_gitlab_tracker.sql` widens the check on both database backends. The SQLite rebuild preserves project fields and incoming references.

## Tests

Fake TLS-service tests cover project and subgroup paths, board ordering, unused states, owner mappings, closed precedence, detail confinement, credential rotation, safe errors, redirects, pagination limits, repeated pages, and rate-limit backoff. Console tests cover checkout-free relays, progress IDs, the brief, and supervised approval. Integration coverage starts an approved worker in real tmux and checks its issue, branch, and progress. Browser coverage exercises Settings, Test connection, mapping persistence, the board, and item detail at desktop and phone widths.

Validation used Go 1.26.12 with a temporary HOME and shared module/build caches; external APIs were local fakes.

- `go test -race -p 4 ./...` passed on the original GitHub-tracker base before the requested release rebase.
- After rebasing onto `release/v0.14.0`, the full protocol, GitLab reader, and shared remote-client race suites passed. Targeted `TestGitLab` and `TestMigration0033` tests passed on SQLite and Postgres, including the real-tmux supervised cycle.
- `node --test web/app/*.test.js` passed all 291 tests after the rebase.
- `ATC_BROWSER_TESTS=1 go test -tags browser ./internal/integration/browser/` passed the full browser suite with a configured headless Chromium. GitLab Settings, Work, and detail screenshots were captured at both desktop and phone widths.
- `mise x golangci-lint@2.15.0 -- golangci-lint run` reported zero issues. `make hygiene` passed for the tracked additions.

The rebased checks used temporary, untracked no-op migration 0032 files while the preceding notification migration was integrating. Those files were removed after validation and are not part of this change. Integration must apply the real notification migration 0032 before GitLab migration 0033.

## Not done

GitLab dependency links, board filters, tracker writes, and other GitLab work-item types remain outside this task. Migration 0033 follows notification migration 0032 and the shared API tracker migration 0031.
