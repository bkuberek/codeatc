# X102 A project page opened by its slug shows the project's sessions, coordinator and approvals

Branch `fix/x102-project-page-by-slug`. Spec: console-api.md ("The web UI").

## Scope

The project page took its route's `id` as given and used it to filter every list it shows: `GET /v1/sessions?project=`, the pending approvals (`a.project_id === id`), the project's events, the messages panel and the launch queue. `GET /v1/projects/{project}` accepts a slug, but `GET /v1/sessions?project=` takes only an ID (console-api.md), so a page opened by its slug drew the project with none of its sessions or approvals. The coordinator's card found no current session, said the project had no coordinator, and offered **Start a new coordinator** as the primary button, which would start a second one.

The page is opened by its slug whenever the Files tab writes its place into the address (`browse.js`, `keep()`, so a reload or a phone coming back from the background reopens it by slug), and from a Work item's file link and Open in Files, which use the slug.

`projectView` now reads the project first and builds the page (`projectPage`) on the project's ID, so every query, the sessions list, the messages panel and the Work link use the ID whichever form the address holds. An unknown project still shows "This project is not known to the console."

## Decisions

- The page resolves the slug, rather than `GET /v1/sessions` learning to take one: the page's lists come from several routes (sessions, approvals, events, threads, launch queue), and one lookup at the page fixes all of them. The addresses the Files tab and the links write keep the slug, which is readable and which files.md promises a reload keeps.
- The page costs one more read of the project on open; refreshes reuse the resolved ID.

## Tests

- `TestTheProjectPageBySlugInABrowser` (browser, desk and phone): a project with a live coordinator, three other sessions and a pending approval, opened as `#/projects/<slug>` and as the Files tab's `#/projects/<slug>?tab=files` after a reload. The coordinator's card shows its Address fact, the approval is listed, the sessions list is not empty, and no **Start a new coordinator** button shows. On `origin/main` both sizes fail: the start button is offered, the sessions list is empty and the approval is missing.
- The browser tests of the project page and its panels (Roles, Folders, Files, Checkouts, Stats, Launch queue, project notifications, goal and brief, icons, Work) and `node --test web/app/*.test.js` pass.
- Stress gate: the new test passed 20 runs in a row with `-race` on two CPUs beside two busy loops (`scripts/stress.sh`).

## Not done

- The Work page (`#/projects/{id}/work`) and the Settings page only read the project by the route's value, which `GET /v1/projects/{project}` takes as an ID or a slug, and act on the project they read; they were not changed.
- The new test ran in Chromium headless shell only; CI runs it in Chrome stable.
