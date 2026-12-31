# X150 Setup retry and daemon configuration

Branch `fix/x150-setup-retry-and-config`. Spec: deployment.md, “Setup and teardown.”

## Scope

Setup records pending configuration before publishing unit, environment, or secrets changes. A later invocation retries the reload and restart after a partial failure even when the saved files already match. A successful apply clears the markers, preserving the behavior of an unchanged working installation. Console secrets stored outside the service configuration directory use the service's shared marker.

Daemon setup shares the runtime metrics validation for forwarding URLs and absolute ccusage paths. It also validates loopback OTLP address syntax before joining or saving configuration. Refusals name the variable without printing its value; invalid settings leave the join token usable.

## Decisions

Use durable markers rather than process-local change flags. Unit changes need a reload, while environment and secrets changes need a restart. The unit marker sits beside the env marker (`.pending-apply-unit`), not in the service manager's directory, which launchd and systemd scan; an install removes a marker an earlier build left there. Uninstall clears both markers even when the unit is not ours, so purge can remove the configuration directory. Markers contain only a fixed pending label and are removed after a successful apply or uninstall. Setup validates address syntax without binding a listener, so an occupied telemetry port remains a runtime warning.

## Tests

The retry and invalid-configuration regression tests fail on the unchanged base. Retry coverage includes failed reloads, failed restarts, interruption before installation, and external secrets. The command test checks that invalid configuration does not consume a join token or write the service environment.

`go test -race ./internal/setup ./cmd/atcd ./cmd/atc-tower` passes on SQLite and Postgres. Lint reports zero issues. The stress gate passes all five selected tests 20 times each under CPU load with the race detector: the changed tests plus the existing systemd start/restart test. All setup tests use temporary homes and disposable paths; manager failures use injected runners.

## Not done

No real user service manager or production configuration was modified. No UI changes or screenshots are needed.
