# CI5 Daily and on-demand release gate

Branch `ci/release-gate`. Specs: [versioning.md](../../docs/specs/versioning.md), [deployment.md](../../docs/specs/deployment.md). Implements the Releases section and rollout step 5 of [proposal 0008](../../docs/proposals/0008-testing-and-ci.md).

## Scope

Release runs on dispatch and daily at 06:17 UTC instead of CI completion. It selects the newest green commit on main's first-parent history without going behind the current version tag. The daily run batches the commits since that tag through the candidate into one svu version. Existing svu and GoReleaser versions, Homebrew and website jobs, production environment, and secret references are retained.

The gate reads open ledger issues labeled `ci-failure` AND (`untriaged` OR `bug`), including recurrence comments in the CI1 ledger. A failing commit at or before the candidate blocks publication, with an issue link in the summary. Dispatch can bypass individual issue numbers; the tag annotation and GoReleaser notes footer retain the bypass links. A documented `dry_run` input runs selection and the gate without tagging or publishing. Scheduled runs without a new tag publish nothing; non-dry manual dispatches from main republish the newest reachable tag to repair publishing.

## Decisions

- Green means that `tests`, `lint`, `hygiene`, and `setup-local` all succeeded in one push-CI attempt on this repository's main. Read every relevant attempt's paginated jobs rather than the workflow conclusion: the parallel quarantine rollout adds a non-required job whose failure makes the workflow red. A failed quarantine job alone must not disqualify a candidate. Missing or unsuccessful required jobs do disqualify it.
- The highest version tag reachable from main is the release floor. Failures on merged side commits count through Git ancestry, while failures after the candidate do not block it.
- Missing trusted ledger metadata blocks conservatively. GitHub compare resolves ancestry independently of the clone; HTTP 404 means no blocking commit, while other API errors fail the job. API errors fail the job. Named bypasses apply only to blocking issues, and every remaining blocker still stops publication.
- Owner overrides live in the annotated tag as well as release notes so retries retain the audit record. The existing GoReleaser changelog stays intact.
- Manual dispatch repairs the newest reachable tag when no new tag is created. Homebrew checks out that tag's formula and renderer.
- Earlier unsuccessful required jobs and matrix legs require flake-triaged ledger sections naming the same commit and job. Missing evidence blocks eligibility unless the owner supplies a single-line `rerun_reason`, retained with the commit and job names in the tag annotation and release footer.
- Only ledger-bot bodies and comments and this repository's Commit rows count. Separate per-run preview concurrency groups cannot cancel pending real main releases. The floor tag uses svu's `versionsort.suffix=-`; blockers emit a workflow warning.
- The pinned checkout preserves annotated tags: its [ref helper](https://github.com/actions/checkout/blob/3d3c42e5aac5ba805825da76410c181273ba90b1/src/ref-helper.ts#L65-L72) fetches `+refs/tags/*:refs/tags/*` for full history and selects the tag ref directly (lines 41–44). Its [source provider](https://github.com/actions/checkout/blob/3d3c42e5aac5ba805825da76410c181273ba90b1/src/git-source-provider.ts) passes these refspecs to Git when fetch depth is zero. Git fetch preserves the referenced tag object, so the annotation remains available to the existing footer step; no extra fetch is necessary.
- Restored the jobs/permissions table, release notes rules, and no-release-commit rationale. The `.goreleaser.yaml` reference to versioning.md resolve to the restored rules.

## Tests

- `node --test scripts/release-candidate.test.cjs`: 18 passing tests. The tests execute the selector and its GitHub adapter with API-shaped fixtures, use no subprocesses, clocks, or concurrent work, and verify historical attempts, required-job completeness, exclusion of fork and non-push runs, ledger comments, ancestry, fail-closed behavior, bypass notes, and dry-run output. The release job runs them before selection.
- The manual publish shell was also executed with a disposable read-only Git fixture: an empty new-tag output selected the existing tag, and a new-tag output retained that tag. No real tag or release was created.
- Acceptance also exercised the executable selector with `DRY_RUN=true` in a disposable local clone, real Git ancestry, two local fixture commits, existing version tags, and a fixture `gh` executable that rejects unexpected calls. The red tip chose its green parent; an untriaged issue on that parent stopped publication and appeared as a link in the summary; checking out the existing tag selected no candidate; a tip with all required jobs green and only quarantine failed was selected. The tag list stayed unchanged in every case. No tag or release was created, no remote mutation was made, and the clone and fixtures were removed.
- `actionlint .github/workflows/release.yml` with shellcheck available: passed. Separate shellcheck 0.12.0 checks of all eight multiline workflow shell scripts: passed.
- `mise x golangci-lint@2.15.0 -- make lint`, with the pinned Go toolchain, installed lint binary on PATH, and a temporary HOME: passed.
- `git diff --check` and `make hygiene`: passed. Hygiene also runs after the commit.

## Not done

No real release or tag was created for validation. No PR was opened. No Go, database, browser, or web code changed, so Go package tests, database tests, browser tests, and the process stress gate are not applicable. Screenshots are not applicable to this workflow change.
