# R3 Role machine choice

Branch `feat/role-machine-choice`. Specs: roles.md, coordinators.md, console-api.md.

## Scope

Add Coordinator chooses to role machine settings so planners and reviewers can run where capacity and provider availability fit each launch. Preserve existing configured machines.

## Decisions

Migration 0034 adds `machine_choice`, independent of provider selection. Automatic selection ranks eligible project machines by free cap, provider subscription usage, then name and ID. Standing roles retain an eligible last machine and fail over otherwise. Failover starts a new lane with start reason `relaunch`, keeps the previous launch settings, and counts toward the role’s restart limit across lanes. A launch with no eligible machine is refused with the existing reason, including a request to queue before any machine qualifies.

Unknown subscription usage sorts after known usage. Explicitly missing or signed-out providers are ineligible; older daemons without provider discovery retain the existing compatibility behavior. Local verification uses temporary no-op migrations 0032 and 0033 for contiguity; these are removed before committing because their real migrations land separately.

## Tests

- `go test -race ./...`: passed on SQLite and on disposable Postgres 16 in tmpfs, using Go 1.26.12 and a temporary HOME.
- `node --test web/app/*.test.js`: all 290 tests passed.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: passed with no issues.
- `go test -tags browser ./internal/integration/browser/`: the full browser suite passed with an explicit browser path. Role-form assertions cover the three machine choices, saving Coordinator chooses, and desktop and phone screenshots.

Regression coverage checks free capacity including role sessions, subscription ranking and expired windows, deterministic ties, provider sign-out, provider `other`, machine features, memory pressure, allowed machines, explicit overrides, coordinator policy, standing-role retention and failover, preservation of empty launch settings, and restart limits across machines.

The first full runs encountered an existing broken ShellCheck shim under temporary HOME. The final runs passed with the already-installed ShellCheck binary prepended to PATH; no toolchain changes were needed.
