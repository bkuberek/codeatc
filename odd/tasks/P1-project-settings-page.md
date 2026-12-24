# P1 Project settings page

Branch `feat/project-settings-page`. Specs: console-api.md ("Web UI", "Project settings page"), work.md ("Settings").

## Scope

Replace the narrow project settings dialog with a dedicated page at `#/projects/{id}/settings`. Group controls into General, Autonomy and merging, Limits and machines, Coordinator, Workers, Tracker, and Memory panels. Link it from the project's heading and Settings facts panel.

Reuse the existing field builders and changed-field PATCH logic. Add responsive section navigation, section deep links, growing monospace prompt editors with UTF-8 byte limits, a sticky save bar, discard, field errors, and guards against losing drafts through navigation or refresh.

## Decisions

The General panel includes the project name because the existing PATCH endpoint supports editing it. The unsaved count reports changed PATCH keys, including the tracker's related keys. Section links replace the current history entry and keep the draft mounted. The phone save bar sits above the existing tab bar and safe area. Screenshot review prompted hiding the bar until the first change and giving it an opaque viewport-wide backdrop. A ResizeObserver reserves its current height below the form, including when errors wrap. General places name and home repository together before full-width colour; the phone heading names the project with Settings as its crumb.

CI exposed a remaining deep-link race on slower runners: the observer could replace an incoming section query before its hash-change handler or deferred positioning ran. Positioning now keeps the latest query pending through font readiness and consecutive stable layout frames, verifies the resulting scroll position, and only then releases the scroll-spy. New navigation cancels older positioning; stale form observers and unmounted views cannot replace the query.

## Tests

Browser coverage runs at desktop and phone sizes against the console and a disposable tracker checkout. It checks tracker connection testing, section deep links, one PATCH containing only the changed key, save, discard, hash navigation and unload guards, dirty refresh protection, UTF-8 prompt size validation, colour field errors, and horizontal overflow. Screenshots cover both sizes with clean and dirty forms. Follow-up coverage checks hidden clean actions, keyboard focus on visible Save, the full-width opaque backdrop, measured bottom padding, last-field clearance, singular and plural counts, General’s desktop grid, and the phone heading.

- `node --test web/app/*.test.js`: 248 tests pass.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: passes.
- `go test -race ./...`, with a disposable HOME and Postgres in tmpfs: every package passes except the documented local `TestInstallScriptShellcheck` failure, where mise refuses its untrusted configuration under the temporary HOME.
- `go test -tags browser ./internal/integration/browser/`: the full browser suite passes.
- `go test -tags browser ./internal/integration/browser/ -run TestTheWorkViewInABrowser -count=1`: passes at desktop and phone sizes, including the screenshot-review follow-up (8.045 seconds). Node and lint checks also pass after the follow-up.

The CI regression reproduces on the previous implementation in all five desktop runs with 4× CPU throttling: the tracker query becomes General without scrolling. Regression coverage keeps that CPU throttle enabled and deliberately holds font readiness while observers run, changes the requested section, and shifts the layout before releasing fonts. All waits added for this regression use observable conditions or animation frames. With the fix, `go test -tags browser ./internal/integration/browser/ -run TestTheWorkViewInABrowser -count=5` passes on SQLite (38.475 seconds) and Postgres (50.413 seconds): five repetitions of both desktop and phone with 4× CPU throttling. The 248 Node tests and lint also pass.

## Not done

No roles UI changes, new framework, build step, or database migration.
