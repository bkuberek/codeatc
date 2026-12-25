# P4 Project notifications in Settings

Branch `feat/settings-icons`. Specs: console-api.md (Project settings page and Notifications), notifications.md (Channels and configuration).

## Scope

Move per-project notification choices from the project overview into a Notifications panel after Memory on project Settings. The panel has one heading and help sentence, a side-navigation entry, and a `section=notifications` deep link. The project overview keeps one Notifications fact, global defaults or custom, linking to that panel.

## Decisions

Reuse the existing notification rule API and controls. Notification saves and restoring global defaults remain independent of the project's main Save bar, preserving unsaved General and other project fields. The panel uses a div inside the existing Settings form, avoiding nested forms. Enter in notification text or time inputs cannot submit unrelated project drafts. Short controls use two columns on a desktop and stack on a phone; actions share a wrapping row.

Settings waits for the notification content before positioning a deep link, so loading cannot move the target after positioning. Late rule responses cannot restore Settings after the owner navigates away. Phone navigation reveals the selected section chip without changing the page's vertical position. The overview shows a read-only summary link and no notification editor. Global notification administration remains on runtime Settings.

## Tests

- `node --test web/app/*.test.js`: 265 passed, including inherited, explicit, and unrelated-project summary cases.
- `TestProjectNotificationsBelongToSettings` covers the overview summary and link, panel heading/help and navigation, responsive columns, no nested forms, saving a project override, restoring inheritance, and retaining unsaved project fields during both operations.
- The icon browser regression requires both resource summaries, no project errors, the read-only notification summary, and no overview editor. It recaptures the full project page at desktop and phone sizes.
- Screenshots include the active Notifications panel on both sizes and its phone action row. The full `go test -race ./...` runs on SQLite and Postgres 16 in tmpfs pass every package except the known local `TestInstallScriptShellcheck` mise/temp-HOME failure, with no race reports. `go test ./scripts -skip '^TestInstallScriptShellcheck$'` passes. Lint reports zero issues. `go test -tags browser ./internal/integration/browser/` passes the full browser suite. Hygiene runs after the commit before pushing.

## Not done

No API, migration, delivery policy, destination, or credential changes are needed.

## Review fixes

V12a replaces the single layout snapshot with condition polling and a one-CSS-pixel tolerance for phone navigation edges and horizontal containment. Fractional chip widths no longer fail a correctly contained layout. Desktop column, panel, help, and independent-save checks remain in the same assertion.

Console review verification: the project-notification browser regression passes twice on both desktop and phone, using condition polling and no timing sleeps.
