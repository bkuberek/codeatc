# Versioning and releases

CodeATC follows [Semantic Versioning](https://semver.org). The version is derived from [Conventional Commits](https://www.conventionalcommits.org) on `main` and is recorded as a git tag, and nothing else: no file in the repository holds the version, and no commit bumps it. Releases run on demand and daily at 06:17 UTC, batching the work since the last tag from the newest green commit on `main`. Each release is a GitHub release with the archives of [deployment.md, "Releases"](./deployment.md#releases), and the `codeatc` formula in the Homebrew tap, the repository `homebrew-tap` of the repository's owner. The binaries get their version from the tag, through GoReleaser's linker flags (`internal/version`).

## Commit types and bumps

| Commit | Bump while `0.x` | Bump from `1.0.0` |
|---|---|---|
| `fix:`, `perf:` | patch | patch |
| `feat:` | minor | minor |
| `feat!:`, `fix!:`, or a `BREAKING CHANGE:` footer | minor | major |
| `docs:`, `chore:`, `ci:`, `build:`, `refactor:`, `style:`, `test:` | none | none |

Every commit since the last tag counts, and the highest bump wins. When none warrants a bump, the workflow tags nothing and succeeds, and says why in its log. The first release is `v0.3.0`: with no tag yet, the workflow tags that version. A breaking change does not jump to `1.0.0` by itself; release `1.0.0` deliberately, by pushing the tag by hand ([Releasing by hand](#releasing-by-hand)).

[svu](https://github.com/caarlos0/svu) computes the version, pinned in the workflow (`go run github.com/caarlos0/svu/v3@<version>`, whose hash Go checks against the checksum database), with `--v0` so that a breaking change bumps the minor version while the major version is 0. A pull request merges with a merge commit, so each of its commits keeps its type; every commit in a pull request must be a Conventional Commit, or its change is not counted. To keep a merge from releasing, put `docs:`, `chore:` or another type that bumps nothing on every commit of it. Merged work waits for the next daily or on-demand release; svu counts every commit through the selected candidate.

## What the workflow does

`.github/workflows/release.yml` runs on `workflow_dispatch` and daily at 06:17 UTC, never on CI completion. Only runs from `main` can publish. The version job walks the first-parent history of `main`, newest first, no earlier than the current version tag. It selects the first commit with a push-CI attempt on this repository's `main` in which all four required jobs (`tests`, `lint`, `hygiene`, and `setup-local`) concluded `success`, including an earlier successful attempt of a later failed rerun. The overall workflow conclusion is not the gate: a failed non-required `quarantine` job does not disqualify that attempt. Missing, skipped, pending, cancelled, or failed required jobs do not qualify. Pull-request, dispatch, and fork CI runs do not qualify. A red or pending tip can therefore release its green parent. Missing API data fails the job; it never grants permission to release.

Before tagging, the job reads open ledger issues labeled `ci-failure` AND (`untriaged` OR `bug`). User bug reports without `ci-failure` never block. Only bodies and comments authored by `github-actions[bot]` with type `Bot`, and Commit rows naming this repository, supply failure commits. An issue blocks when a ledger Commit row names a failing commit that is an ancestor of, or equal to, the candidate, including commits merged through a pull request. A failure strictly after the candidate does not block it. Ancestry uses the GitHub compare API, independent of the clone. A missing commit (HTTP 404) does not block; other API errors fail the job. Missing trusted Commit rows block conservatively. The summary links each blocking issue. Closing an issue, or removing both blocking labels after triage, lifts its block.

The dispatch input `ignore_issues` accepts comma-separated issue numbers, for example `12,34`. Only those named issues are bypassed. The summary and release notes record the links of the issues actually bypassed. The boolean `dry_run` input defaults to false; when true it runs the same selection and gate, reports the candidate and blockers, and creates no tag, release, formula update, or website request. It is safe on a feature branch too; ordinary dispatches on feature branches skip publication.

With no candidate newer than the tag, a non-dry manual dispatch from main republishes the newest reachable tag to repair GoReleaser, the tap, and the website. A scheduled run publishes nothing. With a candidate but no version-worthy commits, svu leaves the version unchanged and a manual dispatch can republish the existing tag. Otherwise the version job checks out the candidate, uses the existing svu rules, and pushes one annotated tag. GoReleaser builds the tag, the Homebrew job updates the formula, and the website hook requests a rebuild. The tag annotation also records any bypassed issues, so a retry retains the audit record.

A successful attempt after attempt 1 qualifies only if every required job or test matrix leg that failed, timed out, or was cancelled in an earlier attempt has a `ci-failure,flake` ledger entry naming that commit and job. The `tests` aggregate is covered only when its failed matrix legs are all recorded. Lint, hygiene, setup-local, or missing-report failures therefore block without triage evidence. Dispatch can explicitly override these failures with a nonempty, single-line `rerun_reason`; the tag annotation and release footer record the commit, jobs, and reason.

| Job | Does | Holds |
|---|---|---|
| `version` | Selects and gates the candidate, pushes an annotated tag, or selects an existing tag for manual repair | `actions: read`, `issues: read`, `contents: write` |
| `release` | Builds the tag and publishes archives, checksums, and notes with the tag annotation's override footer | `contents: write` |
| `homebrew` | Renders the formula using the released tag's template and script and updates the tap | `contents: read`, `production` secret |
| `website` | Calls the website deploy hook | no repository permissions, `production` secret |

The workflow makes no commit. `main` is protected and requires status checks; the version exists only in the tag.

**Release notes.** GoReleaser groups commits into Breaking changes, Features, Bug fixes, Performance, and Other changes. It excludes `docs`, `test`, `chore`, `ci`, `build`, `style`, `refactor`, and merge commits (the `changelog` section of `.goreleaser.yaml`). There is no `CHANGELOG.md`: GitHub releases are the history, and a file would require a release commit that main's protection refuses. The override footer comes from the annotated tag.

**Token and environment.** The tag is pushed with `GITHUB_TOKEN`, never a personal access token. Events caused by `GITHUB_TOKEN` start no workflow runs (except `workflow_dispatch` and `repository_dispatch`), so publishing remains in this workflow. Only the Homebrew and website jobs use `production`; their existing secrets and deployment restrictions are unchanged. The version job needs Actions and Issues read access and Contents write access. It executes the release selection script from the workflow checkout before checking out a candidate; it never executes pull-request or fork code.

**Concurrency.** One group, `release-main`, serializes real main runs without cancelling the active run. Dry runs and branch runs each have a unique `release-preview-<run_id>` group, so they cannot replace a pending real release. Daily runs batch every commit since the tag through the candidate into one version. GoReleaser keeps existing notes and replaces incomplete uploads, and Homebrew skips an unchanged formula.

## The archives

[deployment.md, "Releases"](./deployment.md#releases) lists them. The install script and the formula depend on the names `codeatc_<version>_<os>_<arch>.tar.gz` (`<version>` without the `v`), and `scripts/install_test.go` fails when `.goreleaser.yaml` stops using them.

## The Homebrew tap

The `homebrew` job downloads `checksums.txt` from the GitHub release, so the formula hashes exactly what the release serves. `scripts/homebrew-formula.sh` renders `packaging/homebrew/codeatc.rb`, a template, with the version and the four sha256 values, and the job checks the rendered version against the tag and the Ruby syntax. It commits the file as `Formula/codeatc.rb` to `main` of that repository through the contents API, with the message `codeatc X.Y.Z`, and changes no other file in the tap, which other tools share. The formula installs `atc-tower`, `atcd` and `atc`, links `lab` to `atc`, depends on `tmux`, and `brew test` runs `atc --version` and `atcd --version`. Change the formula in the template, never in the tap: the next release overwrites the tap's copy.

Without the secret `HOMEBREW_TAP_GITHUB_TOKEN` in the `production` environment, the step warns and the release still succeeds ([One-time setup](#one-time-setup)).

The `website` job sends a `POST` to `WEBSITE_DEPLOY_HOOK_URL`, a secret of the `production` environment: a deploy hook of the website's host that builds its `main`. The site reads the releases when it builds, so the hook carries nothing. Without the secret the job warns and the release still succeeds.

## One-time setup

Set once in the repository's settings on GitHub:

1. Under Actions, General, Workflow permissions, allow read and write, or the `contents: write` of the `version` and `release` jobs is capped.
2. If `main` or the `v*` tags are protected by a ruleset, the tag ruleset must let `github-actions[bot]` create tags. Rules about commits on `main` do not matter: the workflow pushes none.
3. Under Environments, keep an environment named `production` whose deployment branches are limited to `main`. The `homebrew` and `website` jobs are the only ones that use it.
4. Create a fine-grained personal access token whose resource owner is the repository's owner, with access to the repository `homebrew-tap` only and the repository permission Contents set to read and write. Save it as `HOMEBREW_TAP_GITHUB_TOKEN`, a secret of the `production` environment and not a repository secret: `gh secret set HOMEBREW_TAP_GITHUB_TOKEN --env production --repo <owner>/codeatc`. Renew it before it expires; when it does, the step fails with an authorization error, and a manual run after renewing repairs the tap.
5. Optional: create a deploy hook for the website's `main` in its host's project settings, and save its URL as `WEBSITE_DEPLOY_HOOK_URL`, a secret of the `production` environment: `gh secret set WEBSITE_DEPLOY_HOOK_URL --env production --repo <owner>/codeatc`.
6. Branch protection on `main` requires CI. The release selector reads `ci.yml` push runs and requires successful jobs named `tests`, `lint`, `hygiene`, and `setup-local`; keep that list aligned when required checks change.

With no version tag yet, the first eligible daily or dispatched release uses `v0.3.0`.

## Publishing again

A manual run selects and gates the newest green candidate exactly as a daily run does:

```sh
gh workflow run release.yml --ref main
# Preview selection and blockers without publishing:
gh workflow run release.yml --ref main -f dry_run=true
# Explicitly bypass named issues (recorded in the notes):
gh workflow run release.yml --ref main -f ignore_issues=12,34
```

A non-dry manual run from main with no new tag republishes the newest tag reachable from main, skipping completed work. This repairs failed publishing jobs even after their rerun window expires. Scheduled runs with no new tag publish nothing. To replace assets deliberately, delete the affected release assets first and rerun the publishing jobs.

## Releasing by hand

When GitHub Actions is unavailable, or for a version the rules do not choose such as `1.0.0`, from a clean checkout of `main` at the commit CI passed on, with `gh` signed in as an owner and GoReleaser v2 installed:

```sh
git switch main && git pull --ff-only
git tag --annotate v0.3.1 --message v0.3.1
git push origin v0.3.1
GITHUB_TOKEN="$(gh auth token)" GORELEASER_CURRENT_TAG=v0.3.1 goreleaser release --clean
```

The formula, by hand, with a clone of the tap beside the repository:

```sh
gh release download v0.3.1 --dir assets --pattern checksums.txt
sh scripts/homebrew-formula.sh assets/checksums.txt ../homebrew-tap/Formula/codeatc.rb
cd ../homebrew-tap && git add Formula/codeatc.rb && git commit -m "codeatc 0.3.1" && git push origin main
```

Pushing a tag from a workstation starts no release workflow, so a hand release is complete only after these steps. The next workflow release counts the commits since that tag.

## Tests

`node --test scripts/release-candidate.test.cjs` checks candidate selection, required checks including quarantine-only failures, historical attempts, issue ancestry and recurrence comments, bypass notes, and dry-run outputs with API fixtures and no subprocesses. The version job runs these tests before selection.

`scripts/homebrew_formula_test.go` renders the formula from fake checksums and checks that the script refuses missing, mixed and malformed ones. Before changing `.goreleaser.yaml` or the scripts, check them locally, from the repository root, and remove `dist/` afterwards:

```sh
goreleaser check
goreleaser release --snapshot --clean
sh scripts/homebrew-formula.sh dist/checksums.txt dist/Formula/codeatc.rb
ruby -c dist/Formula/codeatc.rb
actionlint .github/workflows/release.yml
```

`go run github.com/caarlos0/svu/v3@<version> next --v0 --tag.mode current` previews the next version from the current branch.
