# Proposal 0017: projects

- **Status:** proposed on 2027-01-01; a prototype runs on the branch `design/projects`
- **Date:** 2027-01-01
- **Builds on:** projects and coordinators ([coordinators.md](../specs/coordinators.md)), roles ([roles.md](../specs/roles.md)), the Work page and streams ([work.md](../specs/work.md)), the economy settings and the budget guard ([coordinators.md](../specs/coordinators.md)), the file browser ([files.md](../specs/files.md)), the stats panels ([metrics.md](../specs/metrics.md#stats-panels)), the brand's tokens ([console-api.md, "Web UI"](../specs/console-api.md#web-ui)), and proposals [0010](0010-command-center.md) (the radar's marks), [0011](0011-economy.md) (economy), [0012](0012-workstreams.md) (workstreams) and [0016](0016-messaging-and-approvals.md) (messaging and approvals, whose slice S4 adds a project's Inbox, Approvals and Artifacts tabs)
- **Affects:** [console-api.md](../specs/console-api.md) ("Web UI", "Tests of the UI"), [coordinators.md](../specs/coordinators.md) (the project page), [work.md](../specs/work.md) (the list's Work column), [demo.md](../specs/demo.md)
- **Keeps compatible with:** the settings page and its sections (`#/projects/<id>/settings?section=`), the Work page as a page of its own, the Files tab's addresses (`?tab=files`, a path), the project page opened by ID or slug

**Recommendation in one paragraph.** Make the Projects list a wall of project cards that each answer "is it healthy, does it need me, is work moving, what does it cost", and make a project's page a header with the project's state in one line, a tab bar at the top, and an **Overview** tab that reads in the owner's order: what needs you, the work, the crew, then capacity, spend, rules and the latest events in a side column. Everything the long page stacks today moves to a tab of its own: Sessions, proposal 0016's Inbox, Approvals and Artifacts, Files, Work (the page, as today), Activity (stats and history) and Setup (every setting as a card, checkouts as a matrix). Nothing changes in the API for the first three slices; the project's Inbox, Approvals and Artifacts tabs come with 0016's S4.

## Why

The Projects list is a table of five columns, one of which reads "not read yet" for every project until the owner presses Refresh work, and none of which says whether a project needs the owner. A project's page grew one panel at a time: roles, then tabs for sessions and files, then stats, then messages, then repositories, folders, a settings summary and a history. It is 5,700 pixels long on a desk. The Approvals panel, when there is one, is at the top; the project's messages are under four screens of stats; the coordinator's health is one card among the roles; the economy (proposal 0011) and the streams (proposal 0012) have no place on it at all. Proposal 0016 adds Inbox, Approvals and Artifacts tabs, which need the tab bar at the top. The owner asked for the Projects pages to be redesigned on purpose, in the visual language of 0016, on desk and phone.

## Audit of today's pages

Screenshots of `atc-tower demo` at 1440×900 and 390×844, light and dark, are kept with the review material outside this repository.

| Element | What it is for | What is wrong |
|---|---|---|
| Projects table (Project, Autonomy, Coordinator, Workers, Approvals, Work) | See every project | A table of facts, not of state: nothing says a project needs the owner, or that its coordinator is down. The Approvals column counts launch approvals only, not requests or waiting messages |
| Work column | Progress | "not read yet" until Refresh work, then a line of text; no sense of proportion (3 ready of 40) |
| Phone list | The same | Each project is a card of five label-value rows, 360 px tall; three fit on a phone's screen. New project floats over the fourth |
| Project head | Identify and act | Title, autonomy badge, and four buttons (Launch a worker, Pause, Stop workers, Settings) of nearly equal weight; Stop workers is one tap from Launch |
| Waiting for your approval | Answer | A panel at the top when there is a launch approval; a request or a message that waits is not on the page |
| Roles | The team | The coordinator is a card the same size as the planner and the reviewer, with its machine, provider, state and address as a facts list. Whether it is working, and on what, is not said |
| Sessions and Files tabs | The live sessions, the files | Tabs in the middle of the page, under Roles: the owner scrolls to reach them, and 0016's three tabs would sit in the middle too |
| Stats | Cost and activity | Twelve tiles, two charts and four tables, always open, between the sessions and the messages |
| Messages | Conversations | A table of 24 threads, most of them the same console sentence, at the fifth screen |
| Repositories, Folders | Where the code is | A path per machine per repository as lines of text; which machines lack a checkout is not visible |
| Settings summary | What is configured | Thirteen facts, some of them sentences; the economy (tiers, budget guard) and streams are missing |
| History | What changed | The last 20 events as a table of raw types (`project.updated`) |
| Economy, streams (I15) | Cost control, parts of the work | Only in Settings; the page shows neither what the project spends today against its cap nor how its streams are doing |

The pattern: the page shows every record the console keeps about a project, one panel each, in the order they were built. The owner comes to a project to find out whether it is on track and whether it needs them.

## Purpose and the owner's jobs

In order of how often:

1. **Check the fleet of projects.** Which one needs me, which is stuck, which is idle, which spends.
2. **Answer what a project waits on.** Its decisions, its questions, a held launch, a missing coordinator.
3. **See the crew at work.** Who runs, on which item, how far, how full their context is; the coordinator first.
4. **See the work move.** How much is in progress, ready, blocked; by stream when there are streams.
5. **Keep the project within its means.** Workers against the cap, spend against the daily cap, the machines it may use.
6. **Open what the sessions made.** Files, artifacts, the Work page.
7. **Change how it runs.** Autonomy, limits, the coordinator, tiers, tracker, streams: rarely, and in Settings.

## Principles

1. **Say the state, then the facts.** The list's card and the page's header each say in one line whether the project runs, what it waits on and what it costs. Details are one click away.
2. **What needs you comes first.** The Overview opens on "Needs you": 0016's queue rows and conversation rows for the project, a held launch, a missing coordinator. When nothing waits it says so in one calm line.
3. **One page, many tabs; tabs at the top.** The tab bar sits under the header and stays in view while the page scrolls. Every panel of today's page has a tab; none is longer than a screen of its own job.
4. **The coordinator leads the crew.** A crew is the coordinator, then each role with its sessions or its empty place, then the workers, then the free places under the cap.
5. **Proportions, not only numbers.** Work as one stacked bar in the Work page's order; workers and spend as meters against their caps; a week of spend as seven bars.
6. **One set of parts.** 0016's marks (the role's shape in the project's colour), rows, counts, segmented controls and tags; the radar's state colours (working green, waiting amber, stalled red).
7. **Settings stay in Settings.** The page summarises them (Setup) and links to each section; it edits nothing but pause, resume and launch.

## Information architecture

| Place | Address | Holds |
|---|---|---|
| Projects | `#/projects` | The cards, filtered by All, Needs you, Working, Paused, with search and New project |
| A project | `#/projects/<id>` | The header and the tabs; Overview by default, or the tab the browser last showed for that project |
| A tab | `#/projects/<id>?tab=<tab>` | `sessions`, `inbox`, `approvals`, `artifacts`, `files` (with today's path parameters), `activity`, `setup` |
| Work | `#/projects/<id>/work` | Unchanged: a page of its own, its tab a link |
| Settings | `#/projects/<id>/settings?section=` | Unchanged; Setup's cards and the header's menu link to it |

The tabs, in order: **Overview, Sessions, Inbox, Approvals, Artifacts, Files, Work ↗, Activity, Setup**. This keeps 0016's order (Sessions, Inbox, Approvals, Artifacts, Files, Work) and adds Overview before it and Activity and Setup after it. Sessions counts the live sessions; Inbox and Approvals count what waits for the owner, in amber; Artifacts counts the files. The navigation does not change.

## The Projects list

**Desk.** The head holds the title, one line ("5 projects · 6 sessions working · 8 wait for you", the last in amber), a search, Refresh work as an icon and New project. Under it one segmented control: All, Needs you, Working, Paused, each with its count; the choice is kept in the browser. Then the cards, three to a row at 1440 px (at least 380 px each).

**A project's card**, from the top:

- the project's colour as a 4 px edge, its dot, its name in the display face and its slug in mono; at the right, in amber, "2 wait for you" (requests at the owner and conversations waiting on the owner), which opens the project's Approvals or Inbox tab, or else "1 launch queued" or "No coordinator";
- the autonomy as a tag (Autonomous amber, Supervised blue, Manual grey), Paused in red, the count of streams, and "active now" or "active 12m ago";
- the crew: the coordinator's mark with its state and machine ("Coordinator · idle on orion"), or "No coordinator" or "You drive it" for a manual project; at the right every other live session as a small mark with a dot of its state's colour, then an empty dashed place for each free worker place, and "4 / 6 workers";
- Work: the tracker's counts as a stacked bar (in progress green, ready blue, to do, backlog, blocked red, done) and its line ("2 in progress · 3 ready · 1 blocked"), a link to the Work page;
- the last 7 days of API-equivalent spend as seven bars split by provider, and the total.

The whole card opens the project; the chips and links on it keep their own targets. A paused project's card is on a muted ground; a card that waits on the owner has an amber border.

**Phone.** One card per row, the same parts, the segmented control at full width. New project stays in the head (no floating button over the cards).

## A project's page

**The header.** The crumbs; the dot, the name (28 px), the autonomy tag and Paused; one line of state: "Coordinator idle on orion · 4 of 6 workers, 3 working · 2 in progress · 3 ready · $1.8k this week". At the right, Pause (or Resume), **Launch a worker** (primary), and a menu (Settings, Open in Usage, Stop workers in red). Stop workers leaves the header's row, so it is never one tap from Launch.

**The tab bar** sits under the header, sticky under the top bar, scrolling sideways on a phone with the chosen tab kept in view.

### Overview

Two columns on a desk (the main column and a 360 px side column), one on a phone.

**Needs you.** 0016's queue rows (the project's requests at the owner, soonest expiry first) and conversation rows (threads waiting on the owner), then a held launch ("A launch waits: Add the versioned docs switcher · the owner paused quill", with Resume project), and, first of all, a missing coordinator on a supervised or autonomous project ("The project has no coordinator · Nothing is launched or reviewed until one runs", with Start coordinator). At most four rows, then "+ 3 more"; the head links to Approvals (n) and Inbox (n). Empty: a check and "Nothing waits for you". The section carries an amber wash only when something waits.

**Work.** The stacked bar at 14 px with a legend of counts that open the Work page, then, when the project has streams, one row per stream: its name, its scope and paths in mono, its lead (project coordinator, lead on demand, own coordinator), its own stacked bar, and its workers against its cap as a meter. A project with no stream shows none of this.

**Crew.** The coordinator first, on a tinted row: its mark, "Coordinator", its handle, its current item as 0016's item chip, what it is doing (its `atc_progress` note, else its title), provider, tier and machine, and at the right its state, its step ("2 of 4" with a meter), its context ("ctx 9%", amber from 60%, red from 80%) and its last activity. Then each role: its live sessions as the same rows, or a ghost row ("Reviewer · On demand · no session · Codex on atlas"). Then "Workers": every other live session, then the free worker places as dashed marks ("2 free worker places of 6", and "paused: nothing launches" on a paused project). A row opens its session. The head links to All sessions (the Sessions tab) and Roles (Settings).

**Side column.** Four compact sections:

- **Capacity:** "4 of 6 workers" with a meter, launches an hour, when idle workers stop, the subscription ceiling, and the allowed machines as chips with their health dot and the count of the project's sessions on each. Links to Limits.
- **Spend:** the week's API-equivalent total with seven bars by provider and a legend; today against the daily cap as a meter (amber from 70%, red from 90%) when the budget guard has a cap, else "No daily cap. The budget guard is off."; the coordinator's model and effort, the workers' default tier and who chooses it, and the order of work (bugs first). Links to Usage.
- **Rules:** autonomy, merging, reviews, tracker. Links to Settings' Autonomy section.
- **Recent:** the last six events as a timeline in the owner's words ("You changed the settings · 3m ago"). Links to Activity.

### Sessions

Today's session list for the project (the Sessions page's filters, order and rows), in a panel. *Open question:* offer the radar (0010) here with the streams sector mode.

### Inbox, Approvals, Artifacts

Proposal 0016's tabs, unchanged: the list beside the conversation, the queue beside the decision, the gallery of the project's files. Today's "Waiting for your approval" panel and Messages panel leave the page for these tabs.

### Files

Today's file browser, unchanged, with its addresses.

### Activity

Today's stats panel (range, tiles, charts, tables), then the history as a timeline of the last 40 events in the owner's words with their time.

### Setup

Every setting of the project, read-only, in the order of the settings page:

- **Repositories and checkouts:** a matrix of the project's repositories against the machines, a green check where a checkout is, a dash where it is missing, the home repository tagged; the folders as chips with their access and number of machines. Edit opens Settings' Repositories section.
- **A card per section** (General, Autonomy and merging, Limits and machines, Coordinator, Models and tiers, Workers, Tracker, Streams, Work, Memory, Notifications), each with two to four facts and the whole card a link to its section.

## Phone

The header loses its crumbs (the top bar's back button goes up); Pause and the menu become icon buttons and Launch fills the rest of the row. The tab bar runs edge to edge and scrolls. The Overview is one column: Needs you, Work, Crew, Capacity, Spend, Rules, Recent. A crew row puts its state, step and context on a second line. The Inbox, Approvals and Artifacts tabs behave as 0016 says on a phone (a row opens a page).

## Fit with the radar and the Work page

The marks are the radar's and 0016's: a coordinator's station, a worker's dot, a reviewer's filled hexagon, a planner's outlined hexagon, in the project's colour, with the radar's state colours as a dot. The Work page stays a page of its own, reached from the tab bar, the card's Work line, the Overview's Work section and every item chip. The stacked bar uses the Work page's columns in its order.

## Data and API changes

None for slices P1 to P3: the pages read `GET /v1/projects`, `/v1/sessions?live=1`, `/v1/approvals`, `/v1/requests`, `/v1/inbox`, `/v1/work/summaries`, `/v1/launch-queue`, `/v1/stats/projects/{id}?range=7d` and the project's events, as today's pages and 0016's do. Two reads would help, in later slices:

| Change | Slice | Rule |
|---|---|---|
| `GET /v1/projects?with=summary` | P4 | Each project with its live session counts by role and state, its owner-waiting counts (requests, threads, launch approvals, held launches) and its spend today and in 7 days, so the list makes one read instead of one per project; cached as the stats routes are (60 s) |
| Work summaries read on a schedule | P4 | The console reads each project's tracker summary every 10 minutes while a browser is connected, so the list never says "not read yet" after the first minute |

## Migration in slices

Each slice is one pull request that changes its specs with its code, and a browser test at desk and phone width, light and dark.

| Slice | Ships | Specs |
|---|---|---|
| **P1 Page frame** | The header with its state line and menu, the tab bar at the top and sticky, `?tab=`, Activity (stats and history timeline) and Setup (cards, checkouts matrix); today's panels move into tabs | console-api.md ("Web UI"), coordinators.md |
| **P2 Overview** | Needs you (launch approvals, held launches, a missing coordinator; requests and threads when 0016's S1 and S2 are in), Work with streams, Crew, Capacity, Spend, Rules, Recent | console-api.md, work.md (streams on the page) |
| **P3 List** | The cards, the filters, search, the phone layout | console-api.md, work.md (the list's Work line) |
| **P4 Summary read** | `?with=summary`, scheduled work summaries | console-api.md ("Projects"), work.md |
| **0016 S4** | The Inbox, Approvals and Artifacts tabs, in the frame P1 builds | as 0016 says |

P1 can ship before or after 0016's S4; whichever lands second adds its tabs to the other's bar. The demo ([demo.md](../specs/demo.md)) gains a project with streams and a daily cap so the Overview's Work and Spend show them.

## The prototype

The branch `design/projects` runs the design in the real app, on `atc-tower demo`, behind a design flag: open the console with `#/projects?design=0017` (and `?design=off` to leave it). It carries proposal 0016's prototype (the flag `0017` turns both on, so a project's Inbox, Approvals and Artifacts tabs and the console's Inbox and Approvals are 0016's) and adds `web/app/design-projects.js` and `design-projects.css`. It reads the demo console's projects, sessions, approvals, requests, messages, work summaries, launch queue, stats and events; the streams of Harbor and the daily caps of three projects are invented, because the demo's projects have none, and the page says so where it shows them. Pause, Resume, Launch a worker, Start coordinator and Stop workers call the real routes. It is never merged: the slices above rebuild it with tests.

## Open questions

1. **Overview or Sessions first.** 0016 approved Sessions as the first tab. *Recommendation:* Overview first and the default, because it is the only tab that answers "does this project need me and is it on track"; Sessions second.
2. **Nine tabs.** *Recommendation:* keep all nine on a desk (they fit at 1024 px); on a phone the bar scrolls. If the owner wants fewer, fold Activity into Setup as "About".
3. **The radar on a project.** *Recommendation:* add the radar view to the Sessions tab (the Sessions page's list and radar switch, with Streams as a sector mode) in P2, since the component exists.
4. **Cards or a table for many projects.** Cards read best up to about twenty projects. *Recommendation:* cards now; past 20 projects, a compact density toggle that draws each card as one row with the same parts.
5. **Grouping projects.** *Recommendation:* not now: the filters (Needs you, Working, Paused) cover the jobs; a project label for grouping waits for an owner with more projects than fit a screen.
6. **Spend on the card.** The card shows API-equivalent spend, an estimate, not billing. *Recommendation:* keep it, labelled in the tooltip and on the Overview, since it is the one number that compares projects; hide it with a setting for owners on flat subscriptions.
7. **Stop workers in a menu.** *Recommendation:* yes: it is rare and destructive, and it keeps its confirmation.
8. **One read for the list.** *Recommendation:* P4's `?with=summary`, because the list makes one stats read per project today, which does not scale past a dozen projects.
