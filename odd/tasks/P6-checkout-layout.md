# P6 Checkout layout

Branch `feat/checkout-layout`. Specs: data-model.md ("Checkout paths", "Migrations"), console-api.md ("Machines", "Projects, approvals and switches", "Launch, stop and worktrees", "Checkouts in the UI"), worker-protocol.md ("Open a session and negotiate", "Heartbeat", "Desired state", "On-demand relay WebSocket"), terminal.md ("Worktrees"), coordinators.md (`atc_project`), security.md (guardrails).

## Scope

The owner asked that every machine either follow one layout of workspaces and checkouts, or the coordinator's. Before this task a machine with no path of its own took `~/development/<owner>/<repo>` from the repository URL, so a project whose coordinator machine kept its checkouts elsewhere (a workspace at `~/development/acme` with its other repositories inside it, say) had a different layout on every other machine unless the owner set a path per machine.

- **One resolution** of a repository's path on a machine: the machine's own row, else the owner's path for every machine (`repositories.checkout_path`, migration 0040, `~/…` or absolute), else the coordinator machine's own row made home-relative, else the URL's default. Every place that needs the path (the registry of desired state, launches and their clone, the session views, launch options, the brief, files and the tracker read) uses it. A machine expands `~/` with its own home, so Linux and macOS homes get the same layout.
- **What is there**: `atcd` reports, for each repository of its registry, whether the path is `ready`, `missing`, `not_repository` or `different_remote` (by the remote's owner and name, never sending a URL), or `unknown`. The project's Settings page shows each repository on each machine with that state, and a machine's page lists its checkouts.
- **Clone here**: the owner clones a missing checkout from either page through a new `clone` relay. The relay names only the project and repository; `atcd` takes the URL and path from its registry, never clones into a path that holds anything, never with credentials in an HTTP URL, and reports Git's progress and the outcome. A launch still clones a missing checkout itself, into the resolved path, and the two share a per-path lock.

Not in scope: folders keep their per-machine paths ([folders.md](../../docs/specs/folders.md) gives them no default).

## Decisions

- **The launch-time clone stays.** The task first proposed refusing a launch whose checkout is missing; the specs already clone it at launch, which is what lets a new machine work with no setup. The coordinator chose to keep it: a launch is refused only when its clone fails, and the failure names the path and Git's reason. Clone here is an extra, never automatic.
- **The URL's default is the last step.** A repository added before any machine reports, or whose coordinator machine has no row, still has a path.
- **The coordinator machine is stable.** It is the project's `coordinator_machine_id`, else the `default_coordinator_machine` setting, else the first machine by name with a row for the home repository, as for the tracker machine. The console's own fallback for starting a coordinator (the only live machine) is not used, because a second machine joining would change every path.
- **No machine switches paths silently.** Migration 0040 pins every pair of a machine and a repository that was used and has no row: a launch item, a session's working directory or a projects volume of the machine's report shows the repository's URL default below the machine's home, and the migration writes that path as the machine's own row. A directory that is not today's URL default (the path of a row removed since) is no evidence. A machine with a row keeps it; a pair never used, like a new machine, follows the coordinator's layout. The coordinator asked for this after review, since machines with long builds already use URL-default checkouts.
- **Desired revisions move when a resolution input does**: a change of the `default_coordinator_machine` setting, a revoked machine, and a heartbeat that names a new home (written at once, not at the next checkpoint) now bump every machine. A machine's first report therefore moves the revision once more than before.
- **An empty directory is `missing`**, and both Clone here and a launch clone into it, so a missing checkout is there after the next launch.
- **Clones live in memory**, like sign-ins, kept 10 minutes after they end; at most 2 a machine and one a repository. No event is written: the machine's next report shows the result.
- **Git runs in the agents' environment** for Clone here (atcd's own when the env file is refused), so it uses the machine's credential helper and SSH agent as agents do; the checks run in atcd's own environment and only read.

## Tests

- `go test ./internal/store` on SQLite and Postgres: validation, home-relative paths on Linux and macOS homes, absolute paths outside the home, each resolution step, the layout machine's order and a revoked one, the revision bumps, and migration 0040 keeping a machine's row, pinning the pairs used by a launch, a session's working directory and a report's volume, and leaving an unused pair and an old non-default path to the coordinator's layout (`TestMigration0040PinsTheCheckoutsInUse`).
- `go test ./internal/checkout` against real Git with a local bare remote: every state, the clone into a new path and an empty directory, refusals (an existing checkout, a file, credentials in the URL, a busy path), cleanup after a failed clone, message scrubbing, and the lock.
- `go test ./internal/console/checkouts`: Clone here end to end with `atcd`'s real clone handler (`internal/daemon/clone/clonehost`), the second clone refused, the report's state on the repository and the machine views, owner-only routes, an older `atcd`, an unreachable machine, credentials refused by `atcd`, and `PATCH checkout_path`.
- `go test ./internal/console/terminal -run TestALaunchFollowsTheCoordinatorsCheckoutLayout`, `./internal/daemon -run TestTheReportCarriesTheRegistrysCheckouts`, the launch failure's detail and a launch that fills an empty checkout directory (`TestACloneFillsAnEmptyCheckoutDirectory`) in `./internal/daemon/terminal`.
- `node --test web/app/*.test.js`: `checkouts.test.js` and the projects placeholder.
- `TestTheCheckoutsInABrowser` at 1440×1000 and 390×844 in both schemes, on the Playwright headless shell and on Chrome stable (headless shell 159).
- `go test -race ./...` on SQLite and Postgres, `golangci-lint run`, and `make hygiene`.

## Not done

- A `different_remote` or `not_repository` checkout has no action in the console: the owner moves it or sets another path.
