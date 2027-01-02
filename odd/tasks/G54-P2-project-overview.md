# G54-P2 Project Overview

Branch `feat/0017-p2-overview`, on slice P1's frame. Proposal 0017, slice P2. Specs: console-api.md ("The project page"), work.md ("Owner routes", "Database cost"), roles.md ("UI"), demo.md ("Scenario", "Live story").

## Scope

A project's Overview tab replaces today's panels with the proposal's page: Needs you (a missing coordinator, the project's requests at the owner, its launch approvals, the threads of its inbox messages that need the owner's answer, its held launches), Work (the summary's stacked bar, and a row per stream with its own bar and its workers against its cap), Crew (the coordinator first, each role with its sessions or a ghost row, the workers, the free worker places), and a side column of Capacity, Spend (the week by day and provider, today against the budget guard's daily cap), Rules and Recent. It is `web/app/project-overview.js` (`LabProjectOverview`), with its logic under node tests.

The work summary counts each stream apart (`streams` in `project_work`), so the Overview draws a bar per stream without a tracker read. A read of its own (Refresh work, Test connection) reads the project's streams once to count them.

The Sessions tab gains the Sessions page's List and Radar switch; a project's radar offers the Machines and Streams sector modes, not Projects.

The demo's Harbor has three label streams with worker caps and the budget guard on with a daily cap of $500; the live story launches its two workers into the Orders stream.

Requests and threads use today's routes (`GET /v1/requests`, `GET /v1/inbox`); proposal 0016's queue and conversation rows replace these rows when its slices S1 and S2 land.

## Decisions

- **Roles move to Setup.** The Roles panel, with the coordinator's card and every action it has, is the first section of the Setup tab, the project's configuration; Crew's Roles link opens it. Crew keeps the actions the owner needs from the Overview: Start (or Restart) on a missing coordinator and Message on the coordinator's row. Settings has no roles editor, so moving the panel there would have lost its actions.
- **Threads that wait are the inbox's.** A thread's `awaiting` in `GET /v1/threads` also counts instructions waiting on a coordinator, so Needs you and the Inbox tab's count take the project's inbox messages with `needs_answer`, one row per thread.
- **Requests open the Approvals page.** The project's Approvals tab shows launch approvals and held launches until 0016's S4, so a request's row and the head's Requests link open `#/approvals`, and the Approvals link counts only what the tab shows.
- **Today is the console's day.** Spend buckets the 7-day stats by day in the console's `time_zone`, as the budget guard counts its daily cap.
- **Streams' counts come with the summary.** A per-stream count stored with the summary costs no read on the Overview and follows the Work view's own assignment: an item counts in the first stream whose scope claims it.

## Tests

- `go test -race ./internal/console/work/` on SQLite and on Postgres 16 (tmpfs): `TestASummaryCountsEachStream`, `TestTheStoredSummaryCountsTheStreams` (both fail to build on the base, where the summary takes no streams).
- `go test -race ./internal/demo/`; `TestTheDemoStartsAndStopsCleanly` asserts Harbor’s streams and daily cap. The demo recorder (`scripts/demo-record`) takes its queued launch from the Approvals tab and its Roles from the Setup tab.
- `node --test web/app/*.test.js`: `project-overview.test.js` (10 tests; the module is new).
- `go test -tags browser`: `TestTheProjectOverview` at 1440×900 and 390×844 in both schemes (fails on the base, which has no Overview sections), and the frame, project-by-slug, roles, review sizing, stream coordinator, effort and launch queue tests, moved to the tab that now holds what they check.

## Not done

- Proposal 0016's queue and conversation rows in Needs you, and the request count on the Approvals tab: with 0016's S1, S2 and S4.
- A scheduled read of the work summaries, so the Overview never says the tracker has not been read: slice P4.
- `show_project_spend` on Spend: slice P3.

## Review corrections

The Overview follows all cursors of project-scoped owner requests and inbox messages before sorting requests by expiry and counting waiting threads. Attention read failures, including approvals and held launches, show the project error state; a successful refresh restores the page. Spend enumerates seven local calendar dates, including the spring and autumn daylight-saving transitions.

Retained tracker snapshots are summarized after automatic stream creation and successful stream-set reads, so scope, order and deletion edits update stream counts without changed tracker data. Existing tracker errors survive recomputation, identical summaries still write nothing, and failed one-shot stream reads retain the stored summary.

The browser fixture holds the supervisor through a browser-only hook. It checks every attention kind, counts, four-row truncation and navigation, plus failed request and inbox refreshes and recovery. The slug regression checks the exact coordinator lane identity.

### Review verification

- `node --test web/app/*.test.js`: 635 pass, including complete attention pagination and spend buckets across both New York daylight-saving changes.
- `go test -race ./internal/console/work/ ./internal/demo/ ./internal/console/coordinators/`: pass on SQLite and Postgres 16 with disposable storage. The retained-snapshot regression covers automatic creation, scope edits, ordering, deletion and preserved tracker errors.
- Headless Chromium and Chrome stable: Overview, project-by-slug, frame, Roles, stream coordinator, launch queue and radar blip tests pass. The expanded Overview desk subtest takes about two seconds in the normal browser run.
- `mise x golangci-lint@2.15.0 -- make lint`: pass.
- Loaded stress: 20 consecutive race-instrumented runs per test on SQLite and Postgres, with six busy loops and the tests pinned to two CPUs. Both the changed stream regression and existing snapshot-publication test pass; Overview and project-by-slug browser tests pass all repetitions.

### Inactive tab review fix

A retained Sessions panel used the radar context read on live events even while Files was selected. That read reached the owner-only hands-off route during the HTML sandbox security test. Retained Inbox and Activity panels also continued their background reads.

The project now supplies an active-tab predicate to Sessions, Inbox and Activity. Sessions checks it before reading context, before starting a follow-up session read and before applying an answer; Inbox guards its initial read, polling and event refreshes; Activity includes it in its range scheduler's visibility check. Leaving Sessions also suspends a pinned radar conversation, and hidden context updates do not redraw the radar. Selecting a retained tab resumes its reads. Overview attention reads run only on Overview and Inbox. The security test and its checks are unchanged.

Node regressions cover a hidden Sessions panel, switching away during a pending context read, and an Inbox panel's pause, resume and disposal. Verification includes the unchanged HTML sandbox security test and Overview on both database backends, the project frame and slug tests, radar and Stats browser coverage, the Go web package, Node tests, lint and hygiene.

Inactive-tab verification: all 637 Node tests pass, and the two lifecycle regressions pass 20 consecutive runs. The unchanged HTML sandbox security test, Overview, project frame, slug navigation and Stats browser tests pass with the race detector on SQLite and Postgres 16 with tmpfs storage. The existing radar and Stats browser selection passes. The Go web package, lint and hygiene with the private denylist pass. The security and Overview tests each pass 20 consecutive race-instrumented runs pinned to one loaded CPU on both backends (40 top-level executions per backend).
