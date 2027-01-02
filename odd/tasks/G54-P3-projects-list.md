# G54-P3 Projects list

Branch `feat/0017-p3-list`. Specs: console-api.md ("The Projects list", "Settings", "Web UI"), work.md ("On the project list", "The Work page"), data-model.md ("Settings"), demo.md. Proposal 0017, slice P3.

## Scope

This task replaces the Projects list's table with project cards, as proposal 0017 and its prototype (branch `design/projects`, not merged) draw them.

- **A card per project.** It shows the name and slug and, on the right, a chip of what waits for the owner (requests at the owner, launch approvals and unanswered coordinator instructions; "n launches queued" or "No coordinator" otherwise). Below that: the autonomy, Paused and stream tags with the time of the last activity; the crew (the coordinator's line, a mark for each other live session, a dashed place for each free worker place, "4 / 6 workers"); the Work line with a stacked bar of the tracker's counts; and seven bars of the week's API-equivalent spend by provider with the week's total, labelled as an estimate.
- **The head.** A line ("5 projects · 6 sessions working · 8 wait for you"), a search, Refresh work as an icon and New project. Under it are the filters All, Needs you, Working and Paused with their counts, and the choice is kept in `localStorage`. On a phone the head stacks, New project is an icon button in the head, and the cards are one column.
- **A console setting, `show_project_spend`.** It is a boolean, on by default ("Show spend on project cards" in Settings → Console), and it takes the spend off the cards.
- **One data source.** `read()` in `web/app/project-list.js` uses `GET /v1/projects?with=summary`'s per-project `summary` (slice P4: `waiting`, `spend`, `work`) when every project has one. There is no fallback: P4's summary counts exactly, where a page of the inbox or the approvals list (100 at most) could not, so `read()` is one projects read and one sessions read. A project without a summary shows no waits, spend or work.

Every control of today's list remains: each project opens, Refresh work (with its toast and its reads after 3 and 10 seconds), New project, the Work link with the summary's age and error mark, and the launch approvals count (now part of the chip).

The project page (P1, P2), the summary read (P4) and the project's Inbox, Approvals and Artifacts tabs (proposal 0016's S4) are not part of this task. Until those tabs exist, the chip opens the console's Approvals page (no project filter) for requests and launch approvals, else the Inbox filtered to the project; P1 and S4 retarget it.

## Decisions

- **Cards sorted by name**, not by urgency. A card keeps its place as its state changes, as the prototype's target screenshots show. The Needs you filter and the amber border say what needs the owner.
- **"Waits for you" counts launch approvals** with requests and conversations. Today's list had an Approvals column for them, and P4's summary counts them as `launch_approvals`. Held launches get a chip of their own and count under Needs you.
- **The spend label reads "API-equivalent (estimate)"** under "Last 7 days" on the card itself, not only in a tooltip. metrics.md says the words "cost" and "spend" never stand alone.
- **No estimate versus nothing.** A day with usage that no estimator priced draws a hatched bar. A week with usage and no estimate at all reads "no estimate". A week with no usage reads $0.
- **The list uses the wide route**, as the target does, to fit three 380 px cards in a row at 1440 px.
- **Marks are drawn with the DOM's SVG API** in `project-list.js`, with the shapes of the radar and of proposal 0016, not copied from the prototype's `innerHTML`.
- **The provider of the coordinator** is no longer on the list (the crew line names its state and machine). console-api.md's list of provider labels drops the projects list.

- **Review fixes (Codex review, CHANGES).** (1) A page of the inbox or the approvals list cannot count what waits: a manual project's one unanswered instruction behind 100 notices was missed. The fallback is gone; the card takes the waits, the work and the spend from P4's exact summary, and `read()` makes two reads (projects with summaries, live sessions). (2) The chip's `?tab=` addresses opened the project page without the answer controls. Until the project page's tabs exist it opens `#/approvals` (which has no project filter) for requests and launch approvals, else `#/inbox?project=<slug>`; a browser test clicks it and answers a request.

## Tests

- `node --test web/app/*.test.js`: 609 pass. `web/app/project-list.test.js` is new and covers state tones, money, work counts, spend from a summary (null kept as no estimate, a quiet week at $0), what waits and the chip's target, the filters, search and order, lede, crew and activity.
- `go test -race ./internal/store/ ./internal/console/ ./internal/console/webui/`: `TestShowProjectSpendSetting` and `TestShowProjectSpendRoute` are new. They fail to compile on the base, which has no `show_project_spend`.
- Browser: `TestTheProjectsListInABrowser` (new) at 1440×900 and 390×844, light and dark, fails on the base, which has no cards. The Projects, Settings and Work browser tests also ran (`TestTheWorkViewInABrowser`, `TestSmallWebFixesInBrowser`, `TestTheWorkerCapCeilingSetting`, `TestWorkArchivedItems`, `TestTheProjectPageBySlugInABrowser`, `TestCommandWait*`, `TestTheUnreadCountShowsOnTheTabAndIcon`, `TestModelsAndTiersPresets`). The stress gate ran the new test 20 times under `-race` with one CPU and a loader.
- Review fixes: `read()` is tested against a summary with a waiting instruction behind 100 notices and records that no other route is read; the chip's two targets are tested; `TestTheProjectsListInABrowser` clicks the chip, lands on the Approvals page, sees the request's answer controls and answers it.
- Lint and `make hygiene`.
