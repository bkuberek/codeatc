# X6 Clear a worker's input box

Branch `fix/terminal-clear`. Specs: [terminal.md](../../docs/specs/terminal.md#clear-input), [coordinators.md](../../docs/specs/coordinators.md#clearing-a-workers-input).

## Scope

Add an idle-only clear action to the session and session-terminal pages, `atc command <worker> --clear`, and `atc_command` with `clear: true`. Reuse the guarded command prompt reader and single-key cleanup through the existing pane relay. This recovers unsent drafts that otherwise block slash commands.

## Decisions

Clear is separate from the `/clear` conversation command and never sends Enter. Working and unrecognized screens refuse. Recognized search receives Escape alone and fresh captures. Ctrl+U receives a fresh capture before success. Coordinator permissions and owner confirmation for observed sessions remain the same as command and pane input. Return at most 200 Unicode characters of the discarded input, without persisting it in events or logs. Machine shells have no clear action.

## Tests

The affected tmux, protocol, daemon terminal, console terminal, coordinator, and CLI package tests pass. Captured Claude Code and Codex layouts cover draft clearing, spaces, search, busy and unknown layouts, ignored cleanup, and truncation. Real disposable tmux tests verify clearing through both adapters without Enter. All 270 Node tests pass. The browser terminal/session tests pass with Chromium.

## v0.13.0 release gate

Clear input is off in v0.13.0 while X6 review remains open. The console release switch defaults to off: clear requests return HTTP `409` with code `feature_disabled` and message "Clear input is not available in this release", before opening a pane or sending any keys. Session payloads expose `clear_input: false`; the session page, terminal page, and radar card omit Clear input controls. CLI `--clear` and MCP `clear: true` report the refusal. The guarded implementation and direct tmux tests remain for a later release to enable after review.

Branch `fix/clear-input-off`. The single console constant `ClearInputEnabled` controls both the guard before pane lookup and the session capability. It stays false until review is complete; enabling a later release requires flipping this constant. The tmux implementation is unchanged.

### Release gate validation

Targeted console terminal, coordinator, protocol, CLI/MCP, and tmux tests pass. The route returns `409 feature_disabled`, the fake pane receives no clear input, and CLI/MCP show the refusal. Browser checks at desk and phone sizes in both color schemes verify that the session page, terminal page, and radar omit Clear input. Retained clear UI success tests use a synthetic enabled capability. All 286 Node tests and golangci-lint pass.

The full Go suite against disposable Postgres in tmpfs passes every package except `scripts`: `TestInstallScriptShellcheck` fails because the environment has an invalid shellcheck shim. No toolchain or installer changes belong to this release gate.

The full browser suite against the same disposable Postgres completes with one failure: `TestOwnerBlockersOnTheWorkPage/desk-light` times out waiting for `details.work-owner > summary`, with the tracker reporting no items. The focused Clear input browser tests pass in all four size/scheme combinations. The Work-page failure is outside this change and remains for the release coordinator to assess.

## v0.14.0 release enablement

Branch `fix/v13-review2`. Merge the v0.13.0 release gate from the main branch, then enable the existing `console.ClearInputEnabled` constant after the guarded-composer fixes in [X6 review clear drafts](X6-review-clear-drafts.md). Keep the capability in session payloads and the disabled-release guard available. Restore positive CLI, MCP, coordinator and browser tests. An observed session still requires confirmation before pane lookup.

Targeted tmux, daemon and console race suites pass on SQLite and disposable PostgreSQL 16 with tmpfs storage. The full PostgreSQL Go suite passes, including installer ShellCheck with the installed binary first on PATH. All 289 JavaScript tests and golangci-lint 2.15.0 pass. After enablement, focused CLI/MCP, console, coordinator and tmux tests pass with race detection, and enabled session, terminal and radar browser checks pass at desktop and phone sizes in both themes. Screenshots include the enabled controls, observed confirmation and refusal results. Successful clear and empty-input results are verified by browser assertions.

Two full browser runs were attempted. The first failed only in YouTrack settings with a transient browser-context error; its focused retry passed. The second failed in Linear settings with the same browser-context error and in the previously documented owner-blockers Work-page empty-tracker timeout. Linear passed on focused retry; the owner-blockers timeout reproduced. These unrelated browser failures are tracked separately and were accepted for this change. All Clear input cases passed in both full runs and in the focused enabled run.
