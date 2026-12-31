# X113 A queued when_idle command outlives its target's adoption

Branch `fix/x113-when-idle-after-adoption`. Specs: coordinators.md ("Commands when idle"), data-model.md ("Pending commands", `session.command_expired`), roles.md, security.md (the `atc_command` row).

## Scope

A coordinator's `atc_command` with `when_idle` was authorized once, when it was queued: the target had to be a managed worker that coordinators launched for the coordinator's project, never a coordinator or a standing role's session. Desired state re-checked only hands-off, pause, `manual`, a live lane and the generation. So when the owner adopted that worker as a standing role's session, or as the project's coordinator after the old one ended, the coordinator's queued `/clear` stayed in the machine's desired state and its `atcd` typed it into a session the coordinator may no longer command, for up to the command's 24-hour timeout.

The fix:

- `SetSessionRole`, which every adoption and release goes through, deletes the lane's pending command in the same transaction when the role changes, writes `session.command_expired` with the new reason `role_changed`, and moves the lane's machine to a new revision, so desired state drops the command at once and `atcd` drops it as a command the snapshot no longer lists.
- `QueueCommand` takes the role the console's checks saw and refuses, under the session's row lock, a session whose role has changed since. An adoption that commits between `atc_command`'s checks and the write therefore cannot leave a command behind; the console answers `403 forbidden`.

## Decisions

- Drop the command at the role change rather than filter it in `DesiredCommands` by role. The role change is the one event that ends the authorization, it happens only in the console, and deleting the row there keeps the table's invariant (a row is a command `atcd` may type) and tells the owner why through the event. A release drops it too: the session it was checked for is gone either way.
- The coordinators module's in-memory expiry for a dropped command stays until its timer fires, then finds nothing and is forgotten, as for a command that left the table some other way. It costs one read.

## Tests

- `internal/console/coordinators/pendingcommand_role_test.go`: the Q6 hunt's two tests (adoption into a standing role, adoption as coordinator), failing on `origin/main` and passing now, plus a check of the deleted row and its `role_changed` event.
- `internal/store/pendingcommands_test.go`: `TestSetSessionRoleDropsTheLanesPendingCommand` and `TestQueueCommandRefusesASessionWhoseRoleChanged`.
- `go test -race` of `internal/store`, `internal/console/coordinators`, `internal/console` and `internal/protocol`, on SQLite and on Postgres; `golangci-lint`; `make hygiene`.

## Not done

Nothing.
