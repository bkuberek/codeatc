# V11 Review fixes

Branch `fix/v0.11.0-review`. Specs: coordinators.md, roles.md, terminal.md, session-discovery.md, console-api.md, and data-model.md.

## Scope

Correct the release review findings for launch queueing, branch reviews, launch effort, managed process ownership, and radar layout. Both queue migration 0025 and effort migration 0026 are already present; no migration is added.

## Decisions

- Dequeue events encode reasons as a JSON array. Queue holds follow their cause: machine safety holds a machine, while project limits and coordinator policy hold a project. Owner requests bypass coordinator policy and project holds, including on retry. An unapproved coordinator entry holds if the project changes to supervised. Hub notifications debounce queue processing without rerunning approval expiry and standing-session supervision.
- Coordinator and reviewer briefs support pull requests or an explicitly authorized branch workflow. The project's instructions, goal, or owner authorize the latter. Branch approvals identify `<branch>@<sha>`; the coordinator verifies the assigned reviewer's identity and provider and the unchanged head before merging. Authorized branch merges fast-forward the default branch to the approved SHA, with a new review required after changes. The plain-worker reviewer prompt supplies the reply format and coordinator address. The owner-merges path continues to leave the merge to the owner. UI templates and CLI descriptions accept both review targets.
- Resume here carries effort through to the launch. Codex effort is a bounded identifier matching `^[a-z][a-z0-9_-]{0,31}$` and is passed as a quoted TOML string. Forbidden paths and coordinator scope are checked before feature gates. Unknown valid Codex effort values remain selectable. Coordinator directory suggestions are placeholders, so untouched starts retain checkout mode and can clone. Suggestions prefer the previous launch directory over discovered cwd and skip revoked machines in deterministic fallback order. Specs describe static model suggestions and provider overrides accurately; role relaunches retain the previous generation's model and effort.
- A live launch wrapper qualifies for handoff only along a shell-free path: a direct child or intervening Codex/Node launchers. A tool shell separates a nested agent from the managed worker even when the worker has never bound its own conversation. Both wrapper omission and handoff use that rule. A non-Codex launcher's direct child can attest its handoff before binding. The store rechecks state timestamps under the session lock so a stale snapshot cannot overwrite a newer upload.
- Radar reserves the controls, gap, and at least 160 pixels for a panel below the scope. Otherwise it chooses a side panel or drawer. Short windows retain a scope of at least `min(240px, width)` and can scroll. The first measured layout decides whether details start open. Filter labels read “Filters, 2 active”; icon and media-query access are guarded. The Work browser test checks its evaluation error.
- Failed queue reads leave the rest of project and machine pages available. Start notices say “queued session” for workers and roles alike.

## Tests

Regression tests cover event decoding into the protocol type, project holds across shared machines, owner policy bypass through browser and CLI, owner retries behind coordinator holds, autonomy changes on existing entries, and queue-only hub wakes. Brief tests cover branch approval identity, exact commits, landing instructions, and the owner-merges path. Launch tests cover Resume here effort, invalid Codex identifiers, quoted arguments, path refusal precedence, preserved effort options, checkout mode in the browser, and directory fallback.

The Codex lane-split probe remains an engine regression. It and the unbound direct-child handoff test fail against the previous implementation and pass with the fix. The queue-only hub regression likewise fails against the previous supervisor. Store tests cover stale and equal state timestamps on both database engines.

Browser coverage includes a nearly square 900×920 window, a short 756×210 landscape window, and a 900×600 drawer window, in both themes, plus coordinator effort and checkout mode. Assertions wait for observable conditions. The short-window case checks minimum canvas geometry and full-screen scrolling directly.

Validation: all 261 Node tests pass. SQLite store, console, coordinator, terminal, discovery, protocol, and CLI checks pass. Postgres store, console, and coordinator checks pass; the focused Postgres race suite also passes across store, console, coordinators, terminal, discovery, and protocol. The targeted radar/effort browser tests, a separate Work browser rerun, and the full browser suite pass. golangci-lint reports zero issues, and post-commit `make hygiene` passes the generic rules and private denylist. A repository-wide race attempt was terminated by SIGTERM without a diagnostic; the focused race suite completed. The full Go run passes all packages except the documented local `TestInstallScriptShellcheck` failure caused by a mise shim under the temporary home.

## Not done

- Live launch limit checks remain outside the creation transaction. Moving every caller's machine, project, role, approval, relaunch, and schedule checks behind a shared transactional boundary is a separate change; a queue-only adjustment would not close the race between live launches. This is the review's explicitly permitted follow-up.
- The optional expired-approval queue rollback nit remains: the periodic expiry pass still settles that approval. Changing approval transaction error semantics is outside the required corrections.
- A repository request on a newly enrolled machine without a reported home can still fail preparation before it can queue. Safe deferred path resolution needs a separate validation contract.
- Automatic restarts after a daemon loses effort support still need a dedicated owner-notice policy. The existing permanent-failure predicate only handles failures reported by a daemon, whereas this refusal occurs at console preparation.
- Managed wrapper replacement across different discovery cycles is not joined; the spec now states this limitation. Mixed-version daemons without handoff attestations need upgrading for non-Codex forking launchers; terminal.md documents that constraint.
- The optional zombie/start-time refinement of stop's process-existence helper and a new real-tmux Codex fixture are deferred. The ownership probe exercises discovery directly, while the existing real-tmux suite remains part of validation.

The inherited release task history is left intact; these review corrections use the five requested commits rather than rewriting the release bundle's earlier task records.
