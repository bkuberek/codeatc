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
