# G54-P1 Project page frame

Branch `feat/0017-p1-frame`. Proposal 0017 (projects), slice P1. Specs: console-api.md ("Web UI": "The project page", the Work, Stats, Goal and Settings paragraphs), coordinators.md ("Kill switches"), files.md ("UI"), folders.md ("UI"), roles.md ("UI"), work.md ("The Work page"), metrics.md ("When the panels read"), notifications.md, demo.md ("Isolation").

## Scope

A project's page becomes a header, a sticky tab bar and the chosen tab, built in `web/app/project-page.js` (`LabProjectPage`) and used by `LabProjects.projectView`:

- The header: the project's dot, name, autonomy tag and Paused, one line of state (the coordinator, the workers against the cap, the Work summary, the week's API-equivalent estimate), Pause or Resume, Launch a worker, and a menu with Settings, Open in Usage and Stop workers (with its confirmation). On a phone Pause and the menu are icon buttons and Launch fills the row.
- The tab bar: Overview, Sessions, Inbox, Approvals, Files, Work ↗, Activity, Setup; sticky under the top bar, scrolling sideways on a phone with the chosen tab in view, arrow keys between tabs, `?tab=` in the address and the last tab kept per project.
- Today's panels move into tabs: the held launches, the launch approvals and the Roles panel on Overview (P2 replaces it); the session list on Sessions; the Messages panel on Inbox; the held launches and approvals on Approvals; the file browser on Files; the Stats panel and a History timeline on Activity; the settings summary, repositories and folders on Setup, as a repositories × machines checkouts matrix (each checkout a Browse into Files), the folders with a Browse per machine, and a card per Settings section.
- The demo's checkouts gain an `upstream` remote that names the repository's URL, so the matrix shows them checked out instead of "another remote".

Left to other slices: the Overview's own sections (P2), the project cards (P3), the summary read (P4), and the Inbox, Approvals and Artifacts tabs of proposal 0016 (S4).

## Decisions

- The Artifacts tab is not in the bar until 0016's S4 adds it; the tab list is one array, so S4 adds it with one entry.
- The last tab is kept per project (`lab-ui-project-tab:<project ID>`), not once for every project, so opening another project starts on its own last tab or Overview.
- The header reads the 7-day stats when the page opens and at most every 5 minutes, as the Stats panel reads its range; the console's 60-second cache answers it and the panel's 7-day read from one run of the queries.
- A Setup card is a link to its Settings section, so the notifications summary inside it is plain text (`LabNotifications.summary(id, true)`), not a second link.
- `not_repository` and `different_remote` show as an amber mark in the matrix, as the checkouts panel calls them bad; a cell with a checkout opens the Files tab on that machine.

## Tests

- `node --test web/app/*.test.js`: `project-page.test.js` covers the tabs, `?tab=` and the kept tab, the state line, the week's estimate, the events' words, the history, the checkouts matrix and the Setup cards; `leave.test.js` builds the Stats panel when Activity is the kept tab. A refresh that fails and the next one that succeeds bring the Sessions, Inbox and Files panels back and clear the error.
- `go test -tags browser ./internal/integration/browser/ -run TestTheProjectPageFrame`: the frame at 1440×900 and 390×844 in both schemes.
- The browser tests that open the project page follow the frame: `TestConsoleIconActions`, `TestTheFoldersPanelInABrowser`, `TestLaunchQueueInBrowser`, `TestTheWorkViewInABrowser`, `TestTheProjectPageBySlugInABrowser`, `TestTheStatsPanelsInABrowser`, `TestProjectNotificationsBelongToSettings`, `TestProjectGoalAndBriefSettings`, `TestProjectReviewPolicySettings`. Each waits for the header control it clicks, not only the tab bar, which is drawn before the header reads finish.
- `go test ./internal/demo/ -run TestSeededCheckoutsAreReady`: a seeded checkout reads `ready`; it read `different_remote` before the fix.

## Not done

The Overview's Needs you, Work, Crew, Capacity, Spend, Rules and Recent sections are P2; until then Overview shows the page's former top panels.
