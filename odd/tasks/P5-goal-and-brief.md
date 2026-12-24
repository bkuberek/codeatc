# P5 Project goal and coordinator brief

Branch `feat/goal-and-brief`, based on `release/v0.11.0`. Specs: [coordinators.md](../../docs/specs/coordinators.md) ("The brief", "Opening prompts") and [console-api.md](../../docs/specs/console-api.md#project-settings-page).

## Scope

General settings now edit the project Goal, saved through the existing `coordinator_brief` API field. The project page's Settings summary shows it. Help explains the project's purpose, current priorities, that every brief includes the goal, and how the coordinator finds work from it without a tracker.

Coordinator settings labels the override "Custom opening prompt (replaces the brief)" and warns that the goal and rules are not sent with it. The start dialog uses the same explanation. Brief template help describes an optional layout override using the same project data. Preview brief fetches the rendered brief through the existing endpoint and displays it as safe Markdown.

## Decisions

Preview uses saved settings and the response's `brief`, even when `prompt` contains a custom opening prompt. This lets the owner inspect the brief independently of the override. Clearing Goal sends an empty string because the existing API ignores a null goal. The API names, launch behavior, and database schema stay as they are. The goal now receives the existing 64 KiB and NUL validation at creation and update, so invalid text is rejected before storage.

## Tests

Phone visibility checks scroll within each poll so settings repositioning cannot invalidate a one-time scroll. Browser coverage checks the accessible warning and failed-preview toast as well as saving and clearing the goal, its project summary, the opening prompt warning, and a rendered brief preview while a custom opening prompt is set, on desktop and phone. The summary preserves goal line breaks and wraps long text, and preview reminds the owner to save edits first. Remaining adoption and schedule wording uses "custom opening prompt". Screenshots capture General, the custom opening prompt controls, and the brief preview at both sizes.

- `node --test web/app/*.test.js`: all 262 tests pass, including the goal-clearing payload regression.
- `go test -race ./...`, with a temporary home: all packages pass except the known local `TestInstallScriptShellcheck` failure, where the temporary home leaves mise's shellcheck configuration untrusted.
- `go test -race ./internal/store/... ./internal/console/coordinators/...` against disposable Postgres 16 in Docker with tmpfs storage: passes. The container is stopped afterward.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: passes with no issues.
- `go test -tags browser ./internal/integration/browser/`, with the configured Chromium and a temporary home: the full suite passes.
- The phone browser case passes five repetitions with `-count=5` while the radar browser suite runs in a separate process; the radar suite also passes. Scrolling and measuring occur in the same polled expression, with no timed pauses.
- `TestProjectGoalValidation` checks create and update with NUL, oversized multibyte text, and exactly 64 KiB. Rejected updates leave the saved goal unchanged.
- `make hygiene`: run after the task commit.

## Not done

No migration or launch logic change is needed.
