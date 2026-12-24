# R1 Role provider choice

Branch `feat/role-provider-choice`. Specs: roles.md, coordinators.md, console-api.md, data-model.md.

## Scope

Add a uniformly random provider choice for project roles and let owners delegate provider and model selection to coordinators for on-demand roles. Carry the settings through storage, events, API, briefs, CLI, and the role dialog.

## Decisions

A standing role refuses `coordinator_chooses: true`, including lifecycle changes unless the same patch clears it. This keeps edits explicit. Random standing roles retain their resolved provider when restarting an ended lane. New launches resolve random once before limits and approval, and approvals keep that choice. With coordinator choice disabled, a coordinator naming a provider on a random role is refused before drawing, regardless of which provider would be drawn; only an approval’s already-resolved provider is accepted. SQLite table rebuilds temporarily disable foreign-key enforcement outside the migration transaction, check references before committing, and restore enforcement afterward; this preserves folder-manager references when replacing the role table.

## Tests

- `make build`: all three binaries build.
- `go test -race ./...`: passes on SQLite and Postgres, 51 packages each, with a temporary home and the pinned Go toolchain. The initial parallel runs encountered a setup port collision and a shellcheck shim trust error; separate reruns with the installed shellcheck binary pass.
- `node --test web/app/*.test.js`: all 249 tests pass.
- `go test -tags browser ./internal/integration/browser/`: passes with required Chromium; the Roles flow checks desktop and phone layouts, random provider selection, saving coordinator choice, and clearing it when switching to standing. Screenshots cover both sizes.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- Delivery validation runs `make hygiene` after the commit, including the configured private denylist.

Review follow-up: `go test -race ./internal/console/coordinators` passes, including both injected draws with each named provider refused before drawing, successful omitted-provider launches, and the existing approval regression. Lint reports zero issues.

Migration coverage starts at schema 0023 with existing roles and a folder manager, then checks preserved data, default false, widened provider validation, reviewer uniqueness, and foreign-key behavior. Launch coverage injects both random outcomes, verifies provider-preserving restarts and approvals without another draw, and checks coordinator binding, overrides, fallbacks, and unchanged owner overrides.
