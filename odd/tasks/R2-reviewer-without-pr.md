# R2 Reviewer without a pull request

Branch `feat/reviewer-without-pr`. Specs: roles.md ("The brief", "The reviewer and merge_policy"), coordinators.md ("Work cycle", "The brief").

## Scope

Reviewer sessions accept a pull request or a repository branch and range (`base..head`). Local reviews use the checkout, inspect the log and diff, run the task's tests, and return markdown findings by file and line without looking for or requesting a pull request. Pull request reviews keep their existing `gh pr review` workflow.

The coordinator names the target in the opening prompt and checks approval on the pull request or, without one, the reviewer's `[review approve] <branch>` answer in the thread of its message. Merge instructions cover either target while retaining the other-provider and green-CI requirements. The launch tools sentence is unchanged.

## Decisions

The opening prompt selects the target per review; no project setting is added. Reviewers never merge. Owner-only merge policy remains owner-only, and projects without a reviewer role use a worker of the other provider.

## Tests

- `go test ./internal/console/coordinators/...` passes under a temporary home, including regenerated goldens and launch prompt coverage for a branch and range.
- `node --test web/app/*.test.js`: all 254 tests pass.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- `go test ./...` under a temporary home fails on the known `TestInstallScriptShellcheck` mise trust error and a timeout in `TestFilesFromTheTerminalPageAreTypedAtTheShellPrompt`. The latter passes on an isolated rerun with `-count=1`.
- `git diff --check` passes. The required post-commit hygiene check is reported with the delivery results.

## Not done

No UI changes or screenshots. Browser and Postgres suites were not run for this brief-only change. Existing shellcheck setup and the intermittent terminal test are outside this task.
