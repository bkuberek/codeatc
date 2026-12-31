# W5 Demo re-record from today's product

Branch `chore/demo-rerecord`. Spec: [demo.md](../../docs/specs/demo.md) ("Machines", "Recorder").

## Scope

Re-record the website's demo media from `main`, which has since gained the Work board's multi-select filters and Hide done, trust of a project's own worktrees, a coordinator lighting its whole project, the redesigned Machines page, archived done items and the radar's taps on a phone. The storyboard already visits each screen that changed (`machines`, `machine`, `work`, `fleet-overview`, `work-board`, `work-radar`, `phone-radar-side`), so it is unchanged.

The Machines page compares each machine's atcd with the console's version, and the demo's machines reported a fixed `0.3.0`, so every row carried an "update available" badge. The demo's machines now report the console's own version.

## Decisions

- The demo has no project with more done items than the archive limit, so the "N archived · Show" line is not on a still; adding one would grow the Harbor tracker for a single line.
- The machines' provider column reads "Unattributed" because the demo invents no provider subscriptions; left as it is.

## Tests

- `go test -race ./internal/demo/`; `make hygiene`.
- The whole storyboard recorded in both schemes; every still and clip checked by eye on a contact sheet.
