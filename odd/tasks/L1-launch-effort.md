# L1 Launch provider, model and effort

Branch `feat/launch-effort`. Specs: terminal.md, coordinators.md, roles.md, schedules.md, console-api.md, worker-protocol.md and data-model.md.

## Scope

Launches carry a typed effort beside model through the console, daemon protocol, CLI, MCP, coordinator starts, roles and schedule launches. Claude Code receives `--effort`; Codex receives `-c model_reasoning_effort=<value>`. Invalid values name the provider's accepted values. Nonempty effort requires the daemon's `launch_effort` feature, including before a supervised launch requests approval. Empty effort works with older daemons, and `codex_config` cannot bypass the effort field.

Migration 0026 adds project coordinator effort and role effort without rebuilding tables. Project and role settings, summaries and events expose them. Relaunch and coordinator restart retain launch effort and model unless replaced; explicit empty coordinator values restore the CLI default.

Project settings and coordinator dialogs offer provider, suggested models and provider-specific effort. Dialog changes affect that start; the optional save checkbox also updates project defaults. Resuming fixes provider. Launch forms, role dialogs and schedule launch fields share effort controls.

The coordinator directory now prefills the home checkout on the project's coordinator machine, the console default, or the first machine with a checkout. A restart shows its last directory, including when the prior launch failed before discovery. Both prefilled and blank new starts and restarts are accepted. The input was already optional: the confirmed cause of the empty field was that `confirmStart` never assigned a value. Browser tests found no required-field rejection.

## Decisions

- Claude's five effort values come from installed `claude --help`. Codex 0.172.0's generated app-server JSON schema defines `ReasoningEffort` as a nonempty string; the initial model-cache snapshot advertised `low`, `medium`, `high`, `xhigh`, `max`, `ultra`, and `persistent`. Selects use that advertised union; the console accepts any nonempty Codex effort, matching its string schema; individual models may support a subset. Codex model suggestions are a snapshot of that same advertised model cache. `ultra` and `persistent` were separate entries in that snapshot; a later cache refresh omitted `persistent`, so these suggestions are not a permanent CLI enum.
- Roles with `other` or `random` store effort values shared by both providers. Launch validation checks again after provider resolution.
- Managed session views expose `launch_model`, `launch_effort` and `launch_directory`, separate from discovery's current values. This preserves intentional CLI defaults and directory prefills for a generation that never started.
- When neither project nor console settings select a machine and several machines are enrolled, coordinator start also uses the first live machine with an explicit home checkout. The form and route therefore agree about the directory's machine.
- Migration 0025 belongs to the launch-queue change. That migration must land before this change: the existing migration loader requires contiguous versions. Validation temporarily included that branch's migration and its table/copy-order expectations; none of those dependency files are part of this task's commit.

## Tests

- `node --test web/app/*.test.js`: 257 tests passed.
- `go test ./...` with a temporary home on SQLite and PostgreSQL 16: application tests passed; the known local `TestInstallScriptShellcheck` failed because the shellcheck mise shim has no active, trusted configuration under the temporary home.
- `go test ./... -skip '^TestInstallScriptShellcheck$'`: passed on SQLite and PostgreSQL 16 in tmpfs.
- Additional coordinator tests cover settings, invalid values, provider changes, effort feature gates before approval, last-generation preservation, explicit clearing, role launch binding, CLI/MCP forwarding and checkout-machine fallback. Schedule coverage checks stored effort, its launch item and event.
- Protocol and daemon argument tests cover default and explicit effort, Claude refusals, arbitrary Codex strings and the Codex configuration allowlist.
- `go test -tags browser ./internal/integration/browser/` with browser tests enabled: passed. Desktop and phone tests exercise settings, model suggestions, provider-specific effort, per-start overrides, save-as-settings, resume's fixed provider, directory prefills, blank submissions, shared launch controls and role editing. Screenshots were captured for the coordinator start dialog and Coordinator settings section at both sizes.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: passed.
- `make hygiene`: run after the task commit with the configured private denylist.

## Not done

The existing shellcheck shim configuration is outside this task. No provider conversation was started to validate a model's individual reasoning capabilities; provider launch flags and advertised values were checked locally.
