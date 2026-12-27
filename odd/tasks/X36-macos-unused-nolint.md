# X36 macOS unused nolint

Branch `fix/x36-macos-nolint`. Specs: metrics.md ("Machine health", "Readings").

## Scope

Fix the unused `unconvert` suppression in the daemon's filesystem device probe
on macOS while keeping Linux lint clean. Resource reporting behavior is unchanged.

## Decisions

Move `systemProbe.Device` into the existing OS-selected `resources_linux.go` and
`resources_darwin.go` files. Linux returns its native `uint64` device ID; macOS
converts its signed device ID to `uint64`. Neither implementation needs a
suppression, and all lint checks remain enabled. The spec describes the native
device IDs used to deduplicate volumes.

## Tests

- `golangci-lint run ./...` with installed 2.15.0 on Darwin: passed, 0 issues.
- `GOOS=linux CGO_ENABLED=0 golangci-lint run ./...`: passed, 0 issues.
- `go test -race ./internal/daemon/` on Darwin with Go 1.26.12, a temporary
  `HOME` and local module/build caches: passed.
- `GOOS=linux CGO_ENABLED=0 go vet ./internal/daemon/` with the same isolated
  Go environment: passed.
- `scripts/test-packages.sh check`: passed.
- `git diff --check` and `make hygiene`: passed.

## Not done

No UI, database, migration or test changes. The existing
`TestVolumesOfOneDeviceIsOneVolume` exercises the real filesystem probe; no other
package's tests reference it. Postgres and browser checks do not apply.
