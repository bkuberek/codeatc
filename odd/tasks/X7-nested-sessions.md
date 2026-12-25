# X7 Nested sessions

Branch `fix/nested-sessions`. Specs: session-discovery.md ("Nested sessions"), console-api.md ("Sessions"), data-model.md ("Nested session parent").

## Scope

Attribute an observed agent started by a managed session to its parent lane and project, including agents running in disposable directories and homes. Retain that relationship in SQLite and Postgres, show who started the agent, and hide nested agents by default behind the shared Show nested control in the session list and radar. Nested agents never consume worker capacity.

## Decisions

Only `ATC_LANE_ID`, `ATC_PROJECT`, and `ATC_ROLE` survive environment parsing. Linux checks the environment file's user before reading procfs. macOS checks the process UID with `ps`, reads `ps eww`, and removes the ordinary argument prefix before parsing the environment suffix. Failed reads preserve ordinary discovery; retries are bounded by the process-scan interval. Environment contents are never logged or persisted.

The console validates a parent on the reporting machine and rejects self-links and cycles. The parent's stored project takes precedence over checkout resolution when it is set. A parent with no project preserves the child's working-directory project on discovery and subsequent heartbeats. Missing environment data on a later heartbeat does not erase an established relationship. Parent handles are resolved in one query for session lists.

Migration 0030 adds a nullable parent reference and index to both backends. Retention clears references when deleting a parent; database copying restores parent references after inserting all sessions. The migration has its own commit because it changes the schema.

After ten minutes from process start, an observed session still starting without a transcript becomes idle with the explicit diagnostic `no_transcript`. This does not indicate completion. Later provider evidence clears the diagnostic, including an idle-to-idle update.

## Tests

- Targeted discovery, console, migration, and cross-backend copy tests pass on SQLite and Postgres.
- Linux procfs and macOS ps fixtures cover the allowlist and command-argument exclusion. A macOS-specific runner test checks ownership; the process-reader test binary cross-compiles for Darwin arm64. Native macOS execution requires a macOS host.
- A real-tmux nested fake verifies inherited parent metadata; cleanup stops the disposable server and agent.
- `node --test web/app/*.test.js`: 286 tests pass.
- Full `go test ./...` on Postgres: all packages pass except the documented local `TestInstallScriptShellcheck` failure caused by the machine's shellcheck shim.
- Full browser suite on Postgres passes. Browser coverage checks default hiding, parent-first ordering, the parent link, the no-transcript diagnostic, and the shared list/radar control at desktop and phone sizes. Eight screenshots cover both views with nested agents on and off.
- `golangci-lint run` with version 2.15.0: passes.

## Not done

No native macOS runtime was available for live process inspection; parsing fixtures and cross-compilation cover the macOS implementation here.
