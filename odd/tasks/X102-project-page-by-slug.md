# X102 A project page opened by its slug shows the project's sessions, coordinator and approvals

Branch `fix/x102-project-page-by-slug`. Spec: console-api.md ("The web UI").

## Scope

The project page took its route's `id` as given and used it to filter every list it shows: `GET /v1/sessions?project=`, the pending approvals (`a.project_id === id`), the project's events, the messages panel (which already took a slug) and the launch queue. `GET /v1/projects/{project}` accepts a slug, but `GET /v1/sessions?project=` takes only an ID (console-api.md), so a page opened by its slug drew the project with none of its sessions or approvals. The coordinator's card found no current session, said the project had no coordinator, and offered **Start a new coordinator** as the primary button, which would start a second one.

The page is opened by its slug whenever the Files tab writes its place into the address (`browse.js`, `keep()`, so a reload or a phone coming back from the background reopens it by slug), and from a Work item's file link and Open in Files, which use the slug.

`projectView` now reads the project first and builds the page (`projectPage`) on the project's ID, so every query, the sessions list, the messages panel and the Work link use the ID whichever form the address holds. An unknown project still shows "This project is not known to the console."

## Decisions

- The page resolves the slug, rather than `GET /v1/sessions` learning to take one: the page's lists come from several routes (sessions, approvals, events, threads, launch queue), and one lookup at the page fixes all of them. The addresses the Files tab and the links write keep the slug, which is readable and which files.md promises a reload keeps.
- The page reads the project once to resolve the address and reuses that read for its first draw; refreshes read it again.

## Tests

- `TestTheProjectPageBySlugInABrowser` (browser, desk and phone): a project with a live coordinator, three other sessions and a pending approval, opened as `#/projects/<slug>` and as the Files tab's `#/projects/<slug>?tab=files` after a reload. The coordinator's card shows its Address fact, the approval is listed, the sessions list is not empty, and no **Start a new coordinator** button shows. On `origin/main` both sizes fail: the start button is offered, the sessions list is empty and the approval is missing.
- The browser tests of the project page and its panels (Roles, Folders, Files, Checkouts, Stats, Launch queue, project notifications, goal and brief, icons, Work) and `node --test web/app/*.test.js` pass.
- Stress gate: the new test passed 20 runs in a row with `-race` on two CPUs beside two busy loops (`scripts/stress.sh`).

## Not done

- The Work page (`#/projects/{id}/work`) and the Settings page only read the project by the route's value, which `GET /v1/projects/{project}` takes as an ID or a slug, and act on the project they read; they were not changed.
- The new test ran in Chromium headless shell only; CI runs it in Chrome stable.

## Review fix

- The first read of the project (which resolves the address) is retried: `projectView` reads under `Live.watch` (project events, the feed's reconnect, every 30 s) until the read resolves, so a 502 while atc-tower restarts, or a phone reloading before its network is up, recovers without navigating. A 404 stays final ("This project is not known to the console."), and the watch stops once the project resolves. The logic is `projectResolver` (one read at a time, 404 final), tested in node (`web/app/projects.test.js`): a 502 twice and then success, a resolved project not read again, a 404 not retried, reads not overlapping. The wiring under `Live.watch` has no browser test.
- The page reuses the first read for its first draw, so opening costs one read of the project, not two; refreshes read it again.
- Correction: the messages panel was not broken by a slug. `GET /v1/threads?project=` already took a slug; the page now gives it the ID like the other lists, which is consistent, not a fix. The record above said otherwise.
