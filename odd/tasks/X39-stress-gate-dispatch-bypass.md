# X39 Close the dispatch stress-gate bypass

Branch `ci/stress-dispatch`. Specs: deployment.md ("Continuous integration", "Pull-request stress gate").

## Scope

Prevent a manual CI run on a pull-request head from satisfying the required `tests` check while stress is skipped. GitHub matches required checks by name across events. Update the workflow, deployment contract, and contributor instructions together.

## Decisions

- Run stress for both pull requests and `workflow_dispatch`. Dispatch checks out its exact SHA, selects against `origin/main`, and has an empty pull-request description; pull requests keep their own head, base, and description.
- Accept skipped stress only for `push` on `refs/heads/main`. Require successful stress on every other event and ref, including dispatch on main. Failed or cancelled Go, browser, or stress dependencies cannot pass the aggregate.
- Keep the existing required check name. A search of all workflows found only the CI aggregate reporting `tests`.

## Tests

- Extracted the aggregate shell script from the changed workflow and executed 384 combinations: pull request, dispatch, or push; main or another branch; and success, skip, failure, or cancellation for each dependency. Every result matched the contract, including rejecting skipped stress for dispatch on either ref and accepting it for main push only.
- `actionlint` 1.7.12 and ShellCheck 0.12.0 passed for the workflows, stress script, and extracted aggregate script.
- `mise x golangci-lint@2.15.0 -- make lint` passed with zero issues.
- `make hygiene` passed with the private denylist after committing; its exit code was zero.
- `go test -race ./scripts/quarantine/ ./scripts/changedtests/ ./scripts/testreport/` passed with Go 1.26.12, temporary HOME, and the existing module and build caches. These include the packages asserting the affected workflow contracts; no store or UI package changed.
- The disposable branch's one changed test passed local `STRESS_CI=1 scripts/stress.sh -direct -b origin/main`: 20 runs with `-race` on two CPUs beside two busy loops.
- Disposable PR #62 changes only one test, `TestParseDiffKeepsTheNewSideOfEachHunk`, alongside the CI fix. Dispatch `52060892507` ran stress successfully: logs confirm `STRESS_BASE=origin/main`, an empty `STRESS_PR_BODY`, selection of that test, and 20 passing runs with `-race` beside two CPU loaders. The complete dispatch passed, including `tests` after stress success; its aggregate log reports Go, browser, and stress success. Stress completed at 05:18:09 UTC and the aggregate began at 05:22:26 UTC on December 27, 2026.
- Main push CI run `52060024595` passed with `stress` skipped and `tests` successful. The extracted updated aggregate independently verifies that this exception remains valid.

The disposable PR was closed without merging, and its remote branch and local worktree were deleted. The ledger issue list was compared before and after: no new issue was opened. Duplicate throwaway push and pull-request runs were cancelled; the dispatch ran the full CI workflow.

## Not done

The full Go suite is left to CI. No real feature pull request is opened; the coordinator owns it. No screenshots apply to this workflow-only change.
