# CI9 Lint the browser-tagged test files

Branch `ci/ci9-lint-browser`, based on `ci/ci7-no-sleeps` so `.golangci.yml` (the `forbidigo` rule and its allowlist) is the one CI7 adds. Specs: deployment.md ("CI", the `lint` job).

## Scope

`make lint` and CI's lint job did not build the `browser` tag, so no linter saw `internal/integration/browser/`, CI7's sleep rule included. Both now run `golangci-lint run --build-tags browser ./...`. A build tag only adds files, so the one run covers the untagged tree as well.

Six issues surfaced in files no change had touched, and are fixed:

- `goimports`: three files had an unsorted import group; `golangci-lint fmt` also regrouped the same imports in twelve more files of that package.
- `revive` `unused-parameter`: the `r` of a handler in `notifications_test.go` and the `what` of `pressAndWait` in `radar_command_test.go` are now `_`. `what` stays in the signature as a note at each call site.
- `unused`: the `ready` field of `checkoutMachine` was never read or set; removed.

## Decisions

- One run with the tag, not two: no file is excluded by `!browser`, so the tagged run is a superset.
- `pressAndWait` keeps its `what` argument rather than touching twenty call sites.

## Tests

- `golangci-lint run --build-tags browser ./...` (v2.15.0): 0 issues.
- `go vet -tags browser ./internal/integration/browser/` compiles the package.

## Not done

The `forbidigo` allowlist entries for the browser files stay until their sleeps go (CI7).
