# G54 Projects: design and prototype

Branch `design/projects`. Proposal: [0017-projects.md](../../docs/proposals/0017-projects.md). Specs read: coordinators.md, roles.md, work.md ("The Work page", "Streams"), files.md, metrics.md ("Stats panels"), console-api.md ("Web UI"), demo.md; proposals 0010, 0011, 0012 and 0016.

## Scope

The owner asked for the Projects list and a project's page to be redesigned on purpose, in the visual language of proposal 0016 (messaging and approvals), on desk and phone, light and dark, with 0016's Inbox, Approvals and Artifacts tabs first-class and the tab bar at the top, and fitting the radar and the Work page.

This task audits today's pages, writes the design as proposal 0017, and prototypes it in the real app behind a design flag (`#/projects?design=0017`) on `atc-tower demo`: the list of project cards, and a project's header, tab bar, Overview, Activity and Setup tabs, with the app's Sessions and Files panels and 0016's Inbox, Approvals and Artifacts tabs mounted in the frame. The branch carries 0016's prototype, whose flag now also answers to `0017`; the prototype's Harbor streams and three daily caps are invented, because the demo's projects have none. It is design work for the owner's decision: the branch is not meant to merge, and the specs change slice by slice once the design is accepted.

## Decisions

- **Say the state, then the facts.** A project's card and its page's header each say in one line who runs it, what waits, how the work moves and what it costs.
- **An Overview tab first,** in the owner's order: Needs you, Work, Crew, then Capacity, Spend, Rules and Recent in a side column.
- **Every panel of today's page gets a tab;** the tab bar sits at the top and stays in view. 0016's order (Sessions, Inbox, Approvals, Artifacts, Files, Work) is kept, with Overview before it and Activity and Setup after it.
- **The coordinator leads the crew,** then each role with its sessions or its empty place, then the workers and the free places under the cap.
- **Proportions, not only numbers:** work as a stacked bar, workers and spend as meters against their caps, a week of spend as seven bars.
- **Setup summarises Settings** (one card per section, checkouts as a repository × machine matrix) and edits nothing; Stop workers moves to the header's menu.
- **No API change for the first three slices;** a summary read for the list and scheduled tracker reads are slice P4.

## Tests

- `node --test web/app/*.test.js`: pass.
- `go test -race ./internal/console/webui/` under a temporary home: pass (it serves the embedded files, the prototype's among them).
- golangci-lint 2.15.0 on `./web/...` and `./internal/console/webui/...`: no issue. `make hygiene`: no match.
- Screenshots of today's pages and of the prototype at 1440×900 and 390×844, light and dark, from `atc-tower demo` under a temporary home, with contact sheets, kept with the review material outside this repository. No Go or browser test changed, so the stress gate has nothing to run.

## Not done

- The specs, the tests and the demo's streams and daily cap: slice by slice (proposal 0017, "Migration in slices") after the owner's decision.
- The radar on a project's Sessions tab, a compact density for many projects, project grouping: open questions of the proposal.
