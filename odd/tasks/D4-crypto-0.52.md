# D4 Update x/crypto to v0.52.0

Branch `feat/limits-head`. Spec: notifications.md ("Channels and configuration").

## Scope

Update the indirect `golang.org/x/crypto` dependency from v0.31.0 to v0.52.0 with `go get` and `go mod tidy`. Update NOTICE to match the selected version.

## Decisions

Keep the existing bundled BSD-3-Clause license: it is byte-for-byte identical to the license in the v0.52.0 module. No application code, notification contract, or database migration changes are needed. Module tidying also removes an unused older JWT module checksum without changing the selected JWT version.

## Tests

- `go mod verify` passes, and `go mod tidy -diff` reports no changes.
- `CGO_ENABLED=0 go build ./cmd/...` passes.
- `go test -race ./...` runs on SQLite and on a disposable Postgres server with data in tmpfs. Both runs pass 51 packages and fail only the known local `TestInstallScriptShellcheck` check: the installed mise shim cannot locate Shellcheck. No application package fails.
- All 271 Node tests pass.
- `mise x golangci-lint@2.15.0 -- golangci-lint run` passes with no issues.
- The full browser suite, `go test -tags browser ./internal/integration/browser/`, passes with Chromium configured explicitly.

## Not done

The existing local Shellcheck shim failure is outside this dependency update. The toolchain is not changed to work around it. No migration is needed.
