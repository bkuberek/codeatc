# P8 Every provider permission mode

Branch `feat/all-permission-modes`. Specs: terminal.md (Launch command, Permission order, Launch options), console-api.md (settings), coordinators.md (Tools, Relaunch, Launch options), folders.md (Who writes), security.md (guardrails), roles.md (atc_launch {role}), worker-protocol.md (features).

## Scope

Support every permission mode listed by the installed Claude Code and Codex CLIs. Launch dialogs and project settings describe each choice. Workers and coordinators continue to share their project's provider defaults. CLI and MCP launches can select a mode explicitly.

A coordinator may name only the project's mode or a narrower one, on every path it launches by; the owner's launches take any mode. Machines whose `atcd` predates the new modes are refused them visibly instead of dropping the launch. A supervised approval names the mode it asks for.

## Decisions

Keep one permission-mode string and all existing values and defaults unchanged. Codex sandbox and approval pairs use `<sandbox>:<approval>`; existing `default`, `full_auto` and `bypass` retain their exact flags. No migration is needed. Claude adds `auto`, `manual` and `dontAsk` beside existing modes.

A real Codex invocation in a disposable tmux session with an empty home rejected combining `--approve-for-me` with `--sandbox`. Therefore `approve_for_me` stands alone. Its UI description explains that it cannot be narrowed to read-only; folder restrictions remain in the opening brief, as for bypass. Unsupported flags fail through the provider instead of falling back.

One protocol helper decides which Codex modes a read folder narrows to the read-only sandbox (`default`, `full_auto`, the `read-only` and `workspace-write` pairs), and `atcd` uses it for the flags of a launch in a read folder. Its sibling says which modes run the workspace-write sandbox, for the `-c sandbox_workspace_write.*` arguments that keep writable roots off read folders: `approve_for_me` keeps them, since `codex --help` says automatic review uses the workspace-write sandbox, while `danger-full-access` pairs, `bypass` and `read-only` pairs no longer get arguments that do nothing.

A per-launch mode from a coordinator could otherwise give its workers more than the project allows. The console now compares the mode a coordinator names with the project's mode for the provider, on `atc_launch`, its queue, the launch an approval makes and `atc_relaunch`, and refuses a wider one with `403 forbidden` naming both modes, before the limits and before an approval exists. The comparison is one helper, `protocol.PermissionModeWithin`, with the order written once in terminal.md:

- Claude Code: `dontAsk` < `manual` = `default` < `acceptEdits` < `auto` < `bypassPermissions`. Claude Code's permission-modes documentation says the CLI takes `manual` as an alias for `default`, and that `dontAsk` denies every call that would otherwise prompt, so it runs no more than `manual`. `plan` is within only `plan`, `auto` and `bypassPermissions`, and nothing but `plan` is within `plan`: the documentation says plan mode can run shell commands that the auto-mode classifier approves where auto mode is available, so it is comparable with none of `dontAsk`, `manual`, `default` and `acceptEdits`.
- Codex: a partial order on the sandbox (`read-only` < `workspace-write` < `danger-full-access`) and the approval policy (`on-request` < automatic review < `never`). `default` ranks as `workspace-write:on-request`: Codex's approvals and security documentation gives the Auto preset (workspace-write with on-request approvals) to version-controlled folders, and `atcd` trusts every launch's working directory. `full_auto` is `workspace-write:never`, `approve_for_me` is `workspace-write` with automatic review, and `bypass` is above everything. A mode wider in either part, or within neither, is refused.
- In a read folder both modes are compared as `atcd` runs them there, so `approve_for_me` and `danger-full-access` pairs cannot widen a `workspace-write` project inside a read folder.

A relaunch compares the lane's mode with the project's as it is then, as it already rechecks `add_dirs` against the current registry, so narrowing a project also holds the workers its coordinators relaunch. A role's session runs with the project's mode, so `permission_mode` beside `role` is now `400 invalid` instead of being ignored.

An older `atcd` checks a launch item's mode against its own list and drops the item, so the launch would wait until it expired with no reason shown. `atcd` now names `all_permission_modes`, and the console refuses any mode outside the original seven, named or the project's, for a machine without it (`409 permission_mode_unsupported`), at every entry point and after the launch's other checks so it hides no `403`. A schedule checks it when it fires. The launch dialogs had no code-specific handling for the effort refusal either: they show this refusal under the form like any other.

The supervised approval message adds "permission mode X (project default Y)" when the coordinator names a mode. The permission field's label now names its mode menu through a `labelFor` control of custom fields; the sandbox and approval menus keep their own accessible names.

## Tests

Unit and integration coverage:

- `TestPermissionModeWithin` compares every pair of modes of each provider, outside a read folder and in one, against a table of the modes each project mode holds; `TestPermissionModesByProvider`, `TestCodexSandboxOfAMode` and `TestPermissionModeNeedsFeature` pin validity (empty, `workspace-write:`, `:never`, case variants, the other provider's modes), the two sandbox helpers and the feature gate; `TestLabLaunchPermissionMode` pins the shape refusals, `permission_mode` beside `role` among them.
- `TestExplicitPermissionModes` compares exact argument lists for every Claude and Codex mode, outside a folder, in a writable folder and in a read folder (Claude `default` gives no flag); `TestPermissionModesRefused` refuses the malformed modes in `launchArguments`; `TestCodexWritableRootsFollowTheMode` launches a fake Codex in real tmux and checks that only workspace-write modes get the writable-roots argument.
- `TestCoordinatorPermissionModeNarrowsOnly` refuses each wider and incomparable case with `403` naming both modes (Claude `bypassPermissions`, `auto`, `acceptEdits` and `plan` over `manual`, and `dontAsk` and `manual` over `plan`; Codex `bypass` and `danger-full-access:never` over `default`, `workspace-write:never`, `approve_for_me`, `read-only:never` and others over `workspace-write:on-request`, and `approve_for_me` and `danger-full-access` pairs in a read folder on a `workspace-write:never` project), accepts equal and narrower modes, refuses a queued launch, and lets the owner launch with `bypass` at a shell and `bypassPermissions` from the browser route.
- `TestSupervisedApprovalShowsPermissionMode`, `TestCoordinatorRelaunchKeepsWithinThePermissionMode`, `TestOlderAtcdRefusesNewPermissionModes` and `TestRoleLaunchTakesNoPermissionMode` cover the approval text and the refusals before an approval, the relaunch check, `409 permission_mode_unsupported` on a machine without the feature for the owner and coordinators (named and project modes) while the first seven still launch there, and the role refusal. `TestLaunchesTakeFolders` now runs `approve_for_me` on a project set to it and keeps checking that the read folder's rule is in the brief.
- `web/app/permission-modes.test.js` runs the real `util.js`, `ui.js`, `launch.js` and `sessions.js` in a small document: the provider switch, the `<sandbox>:<approval>` serialization, a stored pair shown in the settings field, the label pointing at the mode menu, and the Launch dialog's request.

Passed on Linux, with a temporary home:

- `go test -race` of `./internal/protocol/`, `./cmd/atc/`, `./internal/console/`, `./internal/console/checkouts/`, `./internal/console/coordinators/`, `./internal/console/messaging/`, `./internal/console/terminal/`, `./internal/console/schedules/`, `./internal/daemon/` and `./internal/daemon/terminal/` on SQLite, and the coordinators, terminal, schedules and console packages again on PostgreSQL 16.
- `node --test web/app/*.test.js`: 408 tests.
- The browser tests of every Settings panel, the permission-mode settings, launch effort, the launch queue and the override dialog, with Playwright's headless Chromium, desk and phone.
- `make stress` (20 runs each with `-race` on two loaded CPUs) for every test this branch adds or changes, the browser test `TestProjectPermissionModeSettings` included; the coordinator tests passed the same gate on PostgreSQL 16.
- `golangci-lint` 2.15.0 (`make lint`): no issues. `make hygiene` after the commit.

## Not done

`default` ranks as each CLI's built-in default. An owner whose own CLI configuration changes that default (Claude's `defaultMode`, Codex's `sandbox_mode` or `approval_policy`) gives `default` that meaning instead; the console cannot read those files.
