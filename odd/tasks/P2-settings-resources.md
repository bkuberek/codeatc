# P2 Repositories and folders in project Settings

Branch `feat/settings-icons`. Specs: console-api.md (Project settings page), folders.md (UI).

## Scope

Move repository and folder management after General on project Settings. Keep the existing APIs, dialogs, checkout paths, home selection, folder checks, and removal confirmations. The project overview shows compact read-only resource lists and links to the corresponding Settings sections.

## Decisions

Repositories and Folders participate in the same section navigation and deep links as Tracker. Resource dialogs save independently; refreshing their panels retains unsaved project fields. Browse still opens the project's Files view.

## Tests

- `node --test web/app/*.test.js`: 263 passed.
- Browser tests `TestTheFoldersPanelInABrowser` and `TestTheWorkViewInABrowser`: passed at desktop and phone sizes, including section order, deep links, folder actions, read-only overview links, and draft preservation.
- Screenshots use the browser suite's optional screenshot output for both sizes.

## Not done

No API or schema changes are needed. The full Go, browser, lint, and hygiene checks follow with the icon task on the same branch.
