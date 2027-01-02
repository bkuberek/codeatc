# G31-W3b Standing stream coordinators

Branch `feat/workstreams-w3b`, on slice W3a (`feat/workstreams-w3a`). Proposal [0012](../../docs/proposals/0012-workstreams.md), second half of slice W3 ("Briefs", "Delegation", "Coordinators on one repository"). Specs: coordinators.md ("Coordinator sessions", "Streams", "Rules in the coordinator brief", "The brief"), roles.md ("The brief", "UI"), data-model.md ("Workstreams", event catalog), work.md ("Owner routes"), owner-requests.md ("Escalation"), console-api.md (the stream's `state`), PRD R13.

## Scope

With W3a's rights in place, a stream can have a standing coordinator of its own:

- **`lead: standing`** is taken, on a create or a change to it, only while the project's `standing_leads_allowed` is on (`400 invalid` otherwise); `on_demand` stays refused until W4. With the setting off, a stream keeps the coordinator it has, but Start and Adopt refuse, and the supervisor restarts none.
- **Start, adopt and release** through the `standing` interface: `streamSpec` is a third implementation beside the project's coordinator and the standing roles, and the supervisor reads the streams that name a coordinator in one query beside the roles. Routes: `POST .../streams/{stream}/start` (the project coordinator's start body), `PUT` and `DELETE .../streams/{stream}/session`, `GET .../streams/{stream}/brief?lane=`. A started one is a lane with the role `coordinator` and the stream, recorded as the stream's `coordinator_lane_id` in the launch's transaction; an adopted one gets the role and the stream in one write (`SetSessionStreamCoordinator`). A restart is the lane's next generation, so it keeps the stream. Removing the project releases an adopted one and stops a launched one.
- **The stream coordinator's brief**: the core (or the project's `brief_template`) with `.Stream` and `.Address`: a "Your stream" section first (scope, paths, notes to read first and keep, cap, reports to the owner), the Linear fragment restricted to the stream's project UUID, a label stream's earlier labels, its address in the work cycle and the review step, the other streams' paths and addresses, and the rule "work only on this stream's items and paths; agree with the owning coordinator before touching another stream's paths". The project coordinator's Streams section names each standing stream's own coordinator, and both briefs gain the path and clash rules. The reviewer's brief lists the streams' paths and answers `[review changes]` for files outside the work's stream with no agreement named.
- **Roles panel**: a card for each standing stream after the project's coordinator, with Start (Restart), Adopt, Release and Message; Settings' stream dialog gains a Lead field.
- **PRD R13**: "one per project, and one per stream the owner gives its own".

## Decisions

- **A stream's coordinator runs where the project's does**: the project's coordinator machine, home checkout, provider, model and effort, unless the start names others. The proposal's "machine" in the start body is not added, as the project coordinator's start has none either.
- **The project's `coordinator_prompt` is not sent to a stream's coordinator**, on a start or a fresh restart: it is the project coordinator's. A fresh restart repeats the lane's last opening prompt; a resume follows the project's `coordinator_restart_resume`.
- **Default handle** `<project>-<stream>-coordinator-<n>`, so it is told apart from the project's.
- **Adoption** takes a live `worker` or `driven` session of the project with no stream or this one; another stream's session, a role's and any coordinator are refused. Release keeps the session's stream: it goes on as a worker or driven session of the stream.
- **A stream that names a coordinator, live or ended, is `409 stream_in_use` for a delete and a lead change.** This closes W3a's review residual: an ended stream coordinator whose stream was deleted lost its `stream_id` and, relaunched, came back as a coordinator of the whole project.
- **Requests**: a change of the project's coordinator no longer escalates the requests that wait on a stream's recorded coordinator (before, adopting or releasing the project's coordinator sent them to the owner); releasing, replacing or letting go of a stream's coordinator escalates its own (`coordinator_changed`). Going to `manual` escalates every request, as before.
- **The project's coordinator is not adopted from a stream's coordinator** (`400 invalid`), so one session is never both.
- **`stream.updated` takes the system actor** for the supervisor's let-go and the manual release, as `role.updated` does.
- **The stream's JSON gains `state`** only; its launch failure is not shown on the card (the owner sees it on the session).
- **No migration.** The columns are W1's.

## Tests

- `go test -race` of `internal/store`, `internal/protocol/...`, `internal/console`, `internal/console/coordinators`, `internal/console/messaging`, `internal/console/requests`, `internal/console/schedules` and `internal/daemon/work/linear` on SQLite; the store and coordinators packages on Postgres 17 too.
- New: `TestAStreamCoordinatorStartsRestartsAndIsReleased`, `TestTheSettingKeepsALiveStreamCoordinatorAndStartsNone`, `TestAdoptAndReleaseAStreamCoordinator` (coordinators); `TestAStandingLeadNeedsTheSetting`, `TestAStreamThatNamesACoordinatorIsInUse`, `TestAStreamCoordinatorKeepsItsRequests`, `TestSetSessionStreamCoordinator` (store); brief goldens `stream_linear`, `stream_label`, `streams_led` and `role_reviewer_streams` (`TestTheStreamCoordinatorsBrief`, `TestTheReviewersBriefChecksStreamPaths`); the goldens without streams are unchanged, and `streams.golden` gains the new intro sentence and rules. `TestAStreamCoordinatorKeepsItsRequests` fails with `escalateForProject` back in `SetProjectCoordinator`.
- Node: `roles.test.js` (stream cards' actions and adoption candidates), `streams.test.js` (the Lead field).
- Browser: `TestTheStreamCoordinatorCardInABrowser` (Start and Release at a desk's and a phone's size) in the headless shell and Chrome stable, on SQLite and Postgres. The stress gate: 20 runs under CPU load with `-race`.
- `golangci-lint run` 2.15.0, `make hygiene`.

The branch's migrations stop at 0050 and then 0053; the tests ran with local no-op placeholders for 0051 and 0052, which are not committed.

## Not done

- The project Settings checkbox for `standing_leads_allowed`: the setting is in the API (W1), on by default.
- On-demand leads (W4).
