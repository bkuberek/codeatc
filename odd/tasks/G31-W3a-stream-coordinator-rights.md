# G31-W3a A stream coordinator's rights, launches and limits

Branch `feat/workstreams-w3a`, on slice W2 (`feat/workstreams-w2`). Proposal [0012](../../docs/proposals/0012-workstreams.md), first half of slice W3 ("Coordinators on one repository", "Limits, switches and autonomy"). Specs: coordinators.md ("Streams", "Who may call a tool", "Limits"), messaging.md ("Addressing"), owner-requests.md ("Who asks, and where it goes").

## Scope

The console checks that make a second coordinator on one project safe, before W3b can start or adopt one:

- **A stream's coordinator** is a live session with the role `coordinator` and a stream, other than the session the project names as its coordinator. One helper, `Session.CoordinatedStream(project)`, says which stream a coordinator is scoped to, and every check below reads it.
- **Reach.** It stops, relaunches, commands, reads the screen of and answers only sessions of its stream (`403 forbidden` otherwise, a session without a stream included), in one check that the five tools share after their own rules. The project's coordinator keeps its reach over every worker, those of a stream's coordinator included.
- **Launches.** Its `atc_launch` without `stream` goes into its own stream, a role session's and a queued launch's included; naming another stream is `403 forbidden`, a stream the project lacks stays `404 not_found`, before the limits, an approval or the queue.
- **The stream's `max_workers`** binds beside the project's cap wherever that cap binds: the pre-checks of a supervised launch and relaunch, the queue's blocks, the schedule's resume of a worker, and the serialized launch transaction of every path (live launch, relaunch, approval, queue runner). The refusal is `429 limit_reached` naming the stream.
- **Ask routing.** A worker of a stream asks its stream's live coordinator when it can receive, else the project's, else the owner; the answer names `coordinator:<project>/<stream>`. A stream's coordinator is never the project's, so a worker without a stream never asks it.
- **Addresses.** `coordinator:<project>/<stream>` resolves to the stream's live coordinator (the one the stream names when several are live), else the project's; `coordinator:<project>` passes stream coordinators over. The directory gives a stream's only live coordinator `coordinator:<project>/<stream>` as its first address, and a stream's JSON names it as its live coordinator.

## Decisions

- **The project's coordinator is the one `projects.coordinator_lane_id` names, whatever stream it carries**, so an adopted worker that had a stream does not turn the project's coordinator into a stream's. A coordinator-role session with no stream stays a project coordinator, as today.
- **The rights read the launch's stream**, as the other rules read the launch: an observed session that a launch became keeps the launch's stream.
- **Relaunch** already allowed only a coordinator's own launches; the stream check runs there too, so the five tools share one helper.
- **The stream cap counts live managed workers of the stream**; role sessions are bound by their role's `max_sessions`, not the stream's cap, as they are not by the project's.
- **The directory reads only the streams of live stream coordinators** outside `atc_sessions`, for their addresses: a project without one reads no stream on a send.
- **A stream's coordinator sending to its own stream's address reaches the project's**, as a coordinator never messages itself.
- **No migration.** The columns are W1's.

## Tests

- `go test -race` of `internal/store`, `internal/protocol/...`, `internal/console`, `internal/console/coordinators`, `internal/console/messaging`, `internal/console/requests`, `internal/console/schedules` and `internal/console/terminal` on SQLite, and of the store-touching ones on Postgres 16 in tmpfs.
- New: `TestAStreamCoordinatorReachesOnlyItsStream` (table: `atc_command`, `atc_screen`, `atc_answer` by the stream's and the project's coordinator on its own worker, the project's worker in its stream, another stream's and a worker without a stream; then `atc_stop` and `atc_relaunch`), `TestAStreamCoordinatorLaunchesIntoItsOwnStream` (default stream for a worker, a role session and a queued launch; another stream and an unknown one refused with nothing stored), `TestAStreamsCapBindsBesideTheProjects` (stream and project caps, a relaunch refused in its transaction, a supervised launch refused before its approval), `TestConcurrentLaunchesIntoAStreamAdmitOne` (8 concurrent launches into a stream at cap 1), a `stream` case in `TestPreparedLaunchesSerializeLimits` (two prepared launches race the transaction), `TestAStreamsCoordinatorAnswersItsStreamsAddress` (messaging) and `TestAStreamsWorkerAsksItsStreamsCoordinator` (requests).
- The stress gate for the new and changed tests: 20 runs under CPU load with `-race`.
- `make lint`, `make hygiene`.

The branch's migrations stop at 0050 and then 0053; the tests ran with local no-op placeholders for 0051 and 0052, which are not committed.

## Not done

- W3b: starting, adopting and releasing a stream's coordinator, its brief, `standing_leads_allowed`, and the path and clash rules in the briefs.

## Review fix

A security review of the slice asked for one required and three suggested changes. The branch first took W2's review fixes; `resolveCoordinator` keeps W2's `scoped` result, so `coordinator:<project>/` with an empty stream does not fall back to the project's coordinator.

- **`atc_queue` follows the stream (required).** A stream's coordinator could cancel a launch queued into another stream, because the cancel checked only the project. It now lists, and cancels, only the queued launches whose stored request names its own stream (by ID or slug); another stream's, or one without a stream, is not listed, and canceling it is `403 forbidden` and leaves it queued. The project's coordinator and the owner are unchanged. Narrowing the listing as well was decided by the coordinator. Spec: coordinators.md ("Launch queue", "Streams"). Test: `TestAStreamCoordinatorSeesOnlyItsStreamsQueue`.
- **`for_lane` is checked for reach.** A role launch serving another stream's lane was refused as `400 invalid` (naming "no other stream", which the caller had not named), and one serving a lane without a stream was accepted. A stream's coordinator's `for_lane` now passes the same reach check as the other tools, before the role and the limits: `403 forbidden` outside its stream. Spec: coordinators.md ("Streams"). Test: two cases and an allowed one in `TestAStreamCoordinatorLaunchesIntoItsOwnStream`.
- **The schedule resume's stream cap has a test**: `TestResumeIsBoundByItsStreamsCap` (schedules) fails when the resume passes no stream to the limits.
- **The supervised cap check counts approvals.** `TestAStreamsCapBindsBesideTheProjects` checked for a notice text that could never appear; it now counts the project's approvals in the store, and matches W2's approval text (`for the stream Billing (billing)`).

Each new check was confirmed to fail with its fix reverted. Tests ran as above, with the same local placeholders for 0051 and 0052.
