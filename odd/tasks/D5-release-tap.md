---
status: landed
---
# D5 Release workflow and Homebrew tap

Branch `ci/release-tap`. Specs: versioning.md (new), deployment.md ("Releases").

## Scope

A merge to `main` that passes CI releases itself: `.github/workflows/release.yml` tags the commit, GoReleaser builds the release from the tag, and the formula is committed to the owner's `homebrew-tap`. `scripts/homebrew-formula.sh` renders `packaging/homebrew/codeatc.rb` with the version and the four sha256 values. `docs/specs/versioning.md` states the rules; the plan's tap item is done. It tags nothing itself: the first merge to `main` after this lands releases `v0.3.0`.

## Decisions

- The release workflow follows the owner's other tools: `workflow_run` on CI, `permissions: {}`, a concurrency group that ruled-out runs never share with one that can release, and the commit pinned to the tip of `main`. Version, release and homebrew are separate jobs, and only homebrew is in the `production` environment.
- No release commit and no `CHANGELOG.md`: `main` is protected, so a bot commit could not be pushed. The version is an annotated tag and the notes are GoReleaser's, grouped by commit type.
- svu (pinned, run with `go run`) computes the version with `--v0`. With no tag the first release is `v0.3.0`.
- The workflow names the tap through `GITHUB_REPOSITORY_OWNER`, and the docs say "the owner's `homebrew-tap`", because the hygiene denylist refuses the owner's other repository names.
- A release that already has its four archives and `checksums.txt` is not built again; a partial one is rebuilt with its files replaced and its notes kept (`release.mode: keep-existing`, `replace_existing_artifacts`).

## Tests

- `goreleaser check` and `goreleaser release --snapshot --clean` (v2.20.6): passed. `scripts/homebrew-formula.sh` rendered the formula from the snapshot's `checksums.txt`; `ruby -c` passed; `install.sh` installed the snapshot archive from a directory and `atc --version` reported its version.
- GoReleaser's changelog on a scratch repository with feat, feat!, fix, perf, docs and chore commits: grouped as Breaking changes, Features, Bug fixes and Performance, with docs and chore left out.
- svu v3.4.4 on scratch repositories: `--v0` gives patch for fix, minor for feat and for a breaking change, and the current tag when nothing warrants a bump.
- `actionlint` and `shellcheck` on the workflow and the scripts: clean for the files this task touches. `go test ./scripts/`, `golangci-lint run ./...` and `make hygiene` with the private denylist.

## Not done

- The workflow itself cannot run before it is on `main`: the tag push, the GitHub release, the environment's secret and the push to the tap are untested.
- `codeatc.com/install.sh` is still the owner's to publish.
