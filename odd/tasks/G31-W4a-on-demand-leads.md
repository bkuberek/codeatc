# G31-W4a On-demand leads: launch, caps and depth

Branch `feat/workstreams-w4a`, on slice W3a (`feat/workstreams-w3a`). Proposal [0012](../../docs/proposals/0012-workstreams.md), first half of slice W4 ("Delegation", "Settings"). Specs: coordinators.md ("Tools", "Streams", "Leads", "Limits", "The brief"), roles.md ("Who may do what"), data-model.md ("Sessions", "Workstreams", event catalog), console-api.md (session JSON), messaging.md (the directory).

## Scope

The project's coordinator can hand a stream's batch to an on-demand lead, under the owner's settings:

- **A stream's `lead` takes `on_demand`** (W1 took `none` only; `standing` is W3b's).
- **`atc_launch {stream, lead: true}`** (CLI `atc launch --stream <slug> --lead`, and the MCP tool's `lead`) launches a session with the role `coordinator`, the stream, the caller as its coordinator lane and `sessions.lead` 1. Only the project's coordinator launches one; at `lead_depth` 3 a lead launches a sub-lead (lead 2) into its own stream. Every other caller is `403 forbidden`, as is a sub-lead's role launch. `leads_allowed` off and a stream whose lead is not `on_demand` are `403 forbidden`; `max_leads` and `max_leads_per_stream`, sub-leads included, are `429 limit_reached`.
- **Where the checks run.** The caller and depth before anything else; the lead settings, the stream's lead and both caps inside the serialized launch transaction, and before a supervised approval is made. A supervised launch's approval asks for `a <provider> lead of the stream <name> (<slug>)`, its card shows `<slug> (a lead of the stream)`, and the owner's approval starts a lead (a sub-lead when the asking lane is a lead).
- **What binds a lead.** It counts on its machine's cap and in the project's launch rate (`role NOT IN ('coordinator', 'driven') OR lead > 0` in both queries), not against `max_workers` or the stream's cap. Its workers count as any worker does.
- **The lead block** opens a lead's prompt: its stream, what it may launch at the project's depth, whom it reports to (`coordinator:<project>`, or the lead's handle for a sub-lead), when it is done, and the stream's notes and paths. One helper, `terminal.LeadBlock`, so W3b's stream coordinator brief can hold it.
- **The project's coordinator brief** gains a Leads part in Streams, the `lead: true` argument and a rule to stop a lead once its batch is merged, only when a stream has the lead `on_demand`; with leads off it says to handle those streams itself. Template data gains `.Leads`.
- **`atc_stop`** stops a lead: the project's coordinator any lead of its project, a lead the sub-leads it launched.
- **Views.** Session JSON and the directory carry `lead`; `atc_project`'s limits carry the four settings and `live_leads`.
- **Settings.** The Streams section shows `leads_allowed`, `lead_depth`, `max_leads` and `max_leads_per_stream`; a stream's dialog offers its lead; an `on_demand` stream shows `lead on demand`, and `Leads are off` while the project does not allow them.

## Decisions

- **A session column marks a lead**: `sessions.lead` (0, 1 or 2), migration `0054_session_lead.sql`, a local number renumbered at merge. A lead holds the role `coordinator`, which the cap and launch-rate queries skip, and its parentage alone cannot tell it from an adopted coordinator that had a coordinator lane.
- **A stream whose lead is not `on_demand` refuses `lead: true` with `403 forbidden`**: the owner grants it in Settings, like `leads_allowed`.
- **`lead` with `queue`, `role` or `for_lane` is `400 invalid`.** Queueing a lead is left for later; a lead is launched now or not at all.
- **The owner's `atc launch --lead` is `400 invalid`**: a lead is the coordinator's delegation.
- **A sub-lead launches workers only**: its role launch is `403 forbidden`, as the proposal's depth rule says.
- **The lead settings and the stream's lead are read again in the launch transaction**, so an approval granted after the owner turned leads off, or set the stream's lead to `none`, starts nothing.
- **A lead's prompt omits the project's worker prompt**, which is written for workers.
- **A lead's default handle names it `lead`** (`<project>[-<machine>]-lead-<n>`), so it is told from the project's coordinator.
- **The project's coordinator stops any lead of its project**, not only the ones its lane launched, so a coordinator restarted on a new lane can still stop the leads of the one before.

## Tests

- `go test -race` of `internal/store`, `internal/protocol/...`, `internal/console/...` and `cmd/atc` on SQLite; `node --test web/app/*.test.js`; `golangci-lint` 2.15.0; `make hygiene`. No Docker on the machine that built it: CI covers Postgres.
- New: `TestALeadCountsOnTheMachineCapAndTheLaunchRate` (store), `TestTheProjectsCoordinatorLaunchesALead` (allowed, the lead block, not against `max_workers`, the lead's workers and role session, refused for a lead at depth 2, a standing stream coordinator, a worker, no stream, a stream without `on_demand`, a second lead of a stream, `max_leads`, leads off, the owner and a queued lead; `atc_stop` of a lead), `TestALeadLaunchesASubLeadAtDepthThree`, `TestALeadCountsOnTheMachineCapAndInTheLaunchRate`, `TestASupervisedLeadLaunchAsksForApproval`, `TestConcurrentLeadLaunchesAtMaxLeadsAdmitOne` (8 concurrent launches at `max_leads` 1), `TestTheBriefTellsWhenToLaunchALead`, node tests for a stream's lead and the leads-off note, and the browser test `TestStreamSettingsShowLeads` (desk and phone).
- Each fails on the base, where the lead does not exist; with the `lead > 0` clause taken out of the cap and launch-rate queries the two counting tests fail, and with the lead caps taken out of the transaction the launch, sub-lead, supervised and concurrency tests fail.
- The stress gate for the new tests: 20 runs under CPU load with `-race`.

The branch's migrations stop at 0050, then 0053 and 0054; the tests ran with local no-op placeholders for 0051 and 0052, which are not committed.

## Not done

- W4b: a lead's end, the idle-worker safeguard, unrequested ends and the kill switches for leads, and the radar's lead plate.
- When proposal 0011's budget guard (E4) is merged and on, every launch by or of a lead passes it: a spec note until then.
- The process of a lead the console adopts again after its lane ended (lineage) does not keep `lead`, as discovery makes no coordinator; W4b's ends cover it.
