# Versioning and releases

CodeATC follows [Semantic Versioning](https://semver.org). The version is derived from [Conventional Commits](https://www.conventionalcommits.org) on `main` and is recorded as a git tag, and nothing else: no file in the repository holds the version, and no commit bumps it. Merging to `main` releases the merged work as soon as CI passes. Each release is a GitHub release with the archives of [deployment.md, "Releases"](./deployment.md#releases), and the `codeatc` formula in the Homebrew tap, the repository `homebrew-tap` of the repository's owner. The binaries get their version from the tag, through GoReleaser's linker flags (`internal/version`).

## Commit types and bumps

| Commit | Bump while `0.x` | Bump from `1.0.0` |
|---|---|---|
| `fix:`, `perf:` | patch | patch |
| `feat:` | minor | minor |
| `feat!:`, `fix!:`, or a `BREAKING CHANGE:` footer | minor | major |
| `docs:`, `chore:`, `ci:`, `build:`, `refactor:`, `style:`, `test:` | none | none |

Every commit since the last tag counts, and the highest bump wins. When none warrants a bump, the workflow tags nothing and succeeds, and says why in its log. The first release is `v0.3.0`: with no tag yet, the workflow tags that version. A breaking change does not jump to `1.0.0` by itself; release `1.0.0` deliberately, by pushing the tag by hand ([Releasing by hand](#releasing-by-hand)).

[svu](https://github.com/caarlos0/svu) computes the version, pinned in the workflow (`go run github.com/caarlos0/svu/v3@<version>`, whose hash Go checks against the checksum database), with `--v0` so that a breaking change bumps the minor version while the major version is 0. A pull request merges with a merge commit, so each of its commits keeps its type; every commit in a pull request must be a Conventional Commit, or its change is not counted. To keep a merge from releasing, put `docs:`, `chore:` or another type that bumps nothing on every commit of it. To merge `feat:` or `fix:` commits and release later, there is no switch: the next merge to `main` releases both.

## What the workflow does

`.github/workflows/release.yml` cuts a release only after CI passes on the commit it releases. It runs each time a run of `.github/workflows/ci.yml` completes on `main`, and on manual dispatch. After CI, it goes on only when that CI run succeeded, was for a push, and its commit is still the tip of `main`. A failed, cancelled or pull request run releases nothing. When `main` has moved past the commit, the newer commit's own CI run releases both once it passes, because the next version counts every commit since the last tag. Its three jobs run in order, each after the one before succeeds:

| Job | Does | Holds |
|---|---|---|
| `version` | When a commit since the last tag warrants a bump, pushes an annotated tag `vX.Y.Z` on the commit CI passed on, then names the tag to publish | `contents: write`, for the tag |
| `release` | Builds the archives from the tag with GoReleaser and attaches them and `checksums.txt` to the GitHub release, whose notes GoReleaser generates | `contents: write`, for the release |
| `homebrew` | Renders `Formula/codeatc.rb` from the release's `checksums.txt` and commits it to the tap | `contents: read`, and the `production` environment with its secret |
| `website` | Calls the website's deploy hook, so the site rebuilds its changelog and latest version from the GitHub releases | none, and the `production` environment with its secret |

The workflow makes no commit. `main` is protected and requires status checks, so a bot commit with a version or a changelog could not be pushed, and the tag lands on the commit that CI passed on. The version is the tag; the release notes are the changelog.

**Release notes.** GoReleaser writes them from the commits since the previous tag, grouped as Breaking changes, Features, Bug fixes, Performance and Other changes, and leaves out `docs`, `test`, `chore`, `ci`, `build`, `style` and `refactor` commits and merge commits (the `changelog` section of `.goreleaser.yaml`). There is no `CHANGELOG.md`: the GitHub releases are the history. A file would need a commit per release, which the protection of `main` refuses.

**The token.** The tag is pushed with `GITHUB_TOKEN`, never a personal access token. Events caused by `GITHUB_TOKEN` start no workflow run (`workflow_dispatch` and `repository_dispatch` excepted), so the tag starts no run of this workflow or of any other, and no loop is possible. For the same reason a workflow triggered by the tag or by the release would never run, so publishing is part of this workflow.

**Forks and pull requests.** A `workflow_run` run uses the workflow file as it is on the default branch and gets the permissions the jobs declare, whatever started it, so it must never check out or run code from a fork or a pull request. `branches: [main]` keeps out CI runs of other branches, and the `version` job's `event == 'push'` keeps out those of pull requests, including a fork's branch named `main`: the only CI run that leads here is a push to this repository's `main`. The jobs check out the repository's own `main` or its own tag.

**Concurrency.** One group, `release-<ref>`, runs one release at a time and never cancels the one in progress, so two merges release in order and never race on a tag. GitHub keeps one pending run per group, and a newer one replaces it, which loses nothing: the newer run's commit contains the older one, and the version counts every commit since the last tag. A run that cannot release (a failed CI run, a pull request's) gets a group of its own, so it never displaces one that can.

**Skipping what is done.** `version` tags nothing when no commit warrants it, and publishes the tag already on the commit when there is one, as on a rerun. `release` builds nothing when the GitHub release already has its four archives and `checksums.txt`; a release with some of them, from an upload that stopped, is built again, its files replaced and its notes kept. `homebrew` commits nothing when the tap's formula is already the rendered one.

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
6. Branch protection on `main` requires CI. The workflow depends on a CI workflow named `CI`, and a job that CI skips does not fail it.

The first merge to `main` after this workflow lands releases `v0.3.0`, once CI passes: there is no tag yet, and `v0.3.0` is the first release.

## Publishing again

A manual run on `main` publishes the newest tag reachable from `main`, skipping the steps already done, so it repairs a release or a formula that failed or never ran:

```sh
gh workflow run release.yml --ref main
```

When a CI run of a push of the run's commit passed, the run first cuts a release, as a run after CI does, when a commit warrants one, and then publishes it. When CI did not pass on that commit, it tags nothing and publishes the newest tag. To replace the files of a published release, delete them from the GitHub release first; the next run builds and uploads them again and updates the formula. A manual run on another branch publishes nothing. Re-running a failed run from the Actions page does the same for that run's commit.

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

`scripts/homebrew_formula_test.go` renders the formula from fake checksums and checks that the script refuses missing, mixed and malformed ones. Before changing `.goreleaser.yaml` or the scripts, check them locally, from the repository root, and remove `dist/` afterwards:

```sh
goreleaser check
goreleaser release --snapshot --clean
sh scripts/homebrew-formula.sh dist/checksums.txt dist/Formula/codeatc.rb
ruby -c dist/Formula/codeatc.rb
actionlint .github/workflows/release.yml
```

`go run github.com/caarlos0/svu/v3@<version> next --v0 --tag.mode current` previews the next version from the current branch.
