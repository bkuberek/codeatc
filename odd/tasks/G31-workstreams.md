# G31 Workstreams

Branch `design/workstreams`. Specs read: coordinators.md, roles.md, work.md ("Trackers", "Linear", "The work item", "The Work page"), messaging.md ("Addressing", "Guards"), owner-requests.md ("Who asks, and where it goes"), session-discovery.md ("Nested sessions"), data-model.md ("Projects", "Sessions and generations", the migrations), console-api.md ("The radar"), alongside the PRD, the plan and proposals 0004 and 0010.

## Scope

Add [proposal 0012](../../docs/proposals/0012-workstreams.md) for the owner's decision. The owner runs one project for a monorepo whose work spans several Linear projects of one team. He asked how one project can follow that work by Linear project, with one coordinator, a coordinator per Linear project, or a coordinator that hands each Linear project to a lead that starts its own workers, without breaking what works and without more machinery than that needs. The proposal defines one optional concept, the workstream, and leaves every spec unchanged; the owner accepted it on 2026-12-28, as the proposal's Decision records.

## Decisions

- A stream is selected by a tracker project (a Linear project first), a label, or paths, and has an optional notes file, worker cap and lead (`none`, `standing`, `on_demand`). The three shapes are the three lead values. A stream with no lead is the project coordinator's.
- One table and one nullable `sessions.stream_id`, in one migration with the next free number when W1 is built (tasks P7 and E6 take 0045 and 0046). `atcd` learns nothing new, and a project with no streams renders, routes and draws as today.
- Each item's stream is computed in memory while the console builds the snapshot event; nothing about items is stored. Linear projects without a stream are proposed on the Work page, or created when the project's setting says so.
- The work item gains an optional `project` (`{"id", "name"}`) from the Linear reader, unless E6 already carries that fact.
- `coordinator:<project>/<stream>` and `project:<project>/<stream>` extend existing address forms. Both already pass the address-form check in `internal/protocol/messaging.go`, so only the console's resolver changes. A stream address falls back to the project's coordinator.
- Delegation is through on-demand leads: a managed session with coordinator rights over one stream, launched by the project's coordinator, under the project's settings for leads, their depth, their caps and standing coordinators. Workers still never launch. Nested sessions stay observed. Lead launches pass proposal 0011's budget guard when the project has it on.
- Path ownership and clashes are rules in the briefs and the reviewer's check, because the console sees no diff. The console enforces which sessions and streams a stream's coordinator may act on, and the stream's worker cap.
- The cost section estimates a day of coordinators for each shape in input-equivalent tokens, using Anthropic's published cache multipliers as a proxy. On those estimates, one coordinator with notes files is the cheapest shape.

## Tests

Docs only. A relative-link and anchor check over the proposal passed. `make hygiene` passed after the commit.

## Not done

- No spec, code, migration or UI changes. The specs change slice by slice, W1 to W4.
- E6's Linear scope was not in any branch available when this was written, so the proposal names only what streams need from it.
- Proposal 0011's details are not assumed beyond its budget guard.
- The cost figures are estimates. Subscription windows do not publish how they weight cached tokens, and Claude Code's cache lifetime for subscription sessions was not verified.
