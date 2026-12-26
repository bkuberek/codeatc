# M1 Machine health

Branch `feat/machine-health`. PRD: R38. Specs: metrics.md ("Machine health", "Resource ring"), worker-protocol.md ("Heartbeat"), console-api.md ("Machines", "Stats", "Health in the UI"), demo.md ("Machines", "History").

## Scope

Each machine's page and the Machines list show CPU use, load, memory, swap, pressure, disks and uptime, with a state of `ok`, `warning`, `critical` or `unknown`.

- `internal/protocol`: `MachineReadings` in the report's `machine` section, the volume roles and `MaxVolumes`, and their validation. An older `atcd` sends none of the readings.
- `internal/daemon`: collectors for CPU use (`/proc/stat`, macOS `top`), swap, the `some` pressures, uptime, and volumes for the home, the worktree root and the registry's checkouts, one per device, with a 2-second deadline on the disk part.
- `internal/store`: the resource ring keeps CPU use, swap and the 60-second pressures, and `LatestResourceSamples` reads the newest minutes.
- `internal/health`: the thresholds and `Evaluate`.
- `internal/console`: `health` in every machine view, and the resources route's seven new columns.
- `internal/demo`: swap, pressures, disks and uptime for the invented machines.
- `web/app/health.js`: the Health panel at the top of the machine page, with a state badge and reasons, tiles for CPU, load per core, memory, swap, pressure, each disk, uptime and agent sessions, and 24 h charts for CPU, load, memory available, pressure and sessions running.
- The Machines list: a Health column (badge and first reason) and a Resources column (CPU %, load per core, memory used, lowest disk free %).
- `web/app/stats.js`: the Stats panel no longer shows load and memory, which moved to the Health panel.
- `internal/integration/browser/health_test.go` and the updated `stats_test.go`.
- `scripts/demo-record`: the machine-health scene.

## Decisions

- The console gives the CPU rule the ring's last 11 minutes, not 10: the newest sample is the previous minute's until the first heartbeat of a minute, and a window of exactly 10 minutes would then drop the rule for a few seconds each minute. The rule itself still needs the 10 minutes that end with the newest sample's.
- The demo's sampler keeps 5 GiB of memory available on a machine with no fixed band, so the smallest invented machine keeps its capacity at the busiest time of day.
- `MachineReport.Validate` is explicit: the embedded load and readings types both have `Validate`, so the promoted method would be ambiguous.
- The thresholds in metrics.md, "Machine health", are fixed constants, not settings.
- A busy CPU is at most a warning.
- Health is display only: no notification, and no effect on capacity or launch rules.
- Swap is judged only on Linux, and only while memory is short.
- Load per core is `load_5 / cores`, computed by the console.
- Health is unknown when the heartbeat or report is older than 30 seconds.
- Load and memory moved from the Stats panel to the Health panel, so they are not shown twice.
- The panel lives in its own file (`health.js`), with a minimal insertion in `machines.js`.
- The Stats request count in the browser test ignores the ring request, which belongs to the Health panel.

## Tests

- `go test -race` of `internal/protocol`, `internal/daemon`, `internal/store`, `internal/console`, `internal/console/metrics`, `internal/health` and the unit tests of `internal/demo`.
- The ring, route and console tests also ran on Postgres 16.
- `GOOS=darwin go build ./...` and `go vet ./internal/daemon/...`. macOS parsing is covered by fixtures only: `top`, `vm.swapusage` and `kern.boottime` were not run on a Mac.
- `node --test web/app/*.test.js`: 313 of 313 pass.
- The headless shell browser tests for health and stats pass, as do the files from `stats_test.go` on.
- Health and stats also pass on Playwright's full Chromium 1248. Chrome stable was not available on the test machine.
- `TestTheDemoStartsAndStopsCleanly` passes without `-race`.
- The full suite, `go test -race ./...`, on SQLite and on Postgres 16, `make lint`, and the whole browser package on the headless shell. The only failures were timing failures under heavy host load, in code this change does not touch (`internal/tmux`'s slow submit case, the work sheet's markdown browser test), plus `TestTheDemoStartsAndStopsCleanly`'s 3-minute readiness limit. Each passed when run again alone, and the demo test passes with `-race` on an idle host.

## Not done

- Notifications when a machine turns critical: a follow-up.
- Configurable thresholds: a follow-up.
- macOS readings verified on a real Mac: a follow-up. Fixtures only so far.
