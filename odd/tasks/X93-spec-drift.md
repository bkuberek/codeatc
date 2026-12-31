# X93 Spec drift

Branch `docs/x93-spec-drift`. Specs: roles.md, work.md, worker-protocol.md, console-api.md, terminal.md.

## Scope

Five specs described behaviour the code no longer has. The code was right each time, so only the specs change. No code change.

- roles.md ("Home"): a home the project lacks, and a folder in `folders` it lacks, are `404 not_found`, not `400 invalid` (`internal/console/coordinators/roles.go`, `internal/store/roles.go`; tests `roles_test.go` in both packages).
- work.md ("Deferred"): the Linear and Jira entry is removed, since both trackers are built and have their own sections. Only "Editing items from the console" stays.
- worker-protocol.md (features table): a row for `idle_worker_stops` (`internal/protocol/machine.go`), which "Conditional idle stops" already describes.
- console-api.md (clone route): `409 clone_in_progress` also answers a machine's third concurrent clone (`internal/console/checkouts/checkouts.go`, `MaxPerMachine = 2`), as worker-protocol.md already says.
- terminal.md ("Clear input"): `console.ClearInputEnabled` is a compiled-in `true`, so `409 feature_disabled` applies only to a build that changes it.

## Decisions

For `feature_disabled` the sentence stays, now saying the switch is compiled in, because the guard in `internal/console/terminal/pane.go` still exists.

## Tests

None new. Each change cites the code and tests that already prove it. `make hygiene` result below.

## Not done

Nothing.
