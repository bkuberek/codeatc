# P8 Every provider permission mode

Branch `feat/all-permission-modes`. Specs: terminal.md (Launch command), console-api.md (settings), coordinators.md (Tools), folders.md (Who writes).

## Scope

Support every permission mode listed by the installed Claude Code and Codex CLIs. Launch dialogs and project settings describe each choice. Workers and coordinators continue to share their project's provider defaults. CLI and MCP launches can select a mode explicitly.

## Decisions

Keep one permission-mode string and all existing values and defaults unchanged. Codex sandbox and approval pairs use `<sandbox>:<approval>`; existing `default`, `full_auto` and `bypass` retain their exact flags. No migration is needed. Claude adds `auto`, `manual` and `dontAsk` beside existing modes.

A real Codex invocation in a disposable tmux session with an empty home rejected combining `--approve-for-me` with `--sandbox`. Therefore `approve_for_me` stands alone. Its UI description explains that it cannot be narrowed to read-only; folder restrictions remain in the opening brief, as for bypass. Explicit workspace-write pairs narrow to read-only for launches in a read folder while preserving approval. Full-access pairs retain the owner's choice. Unsupported flags fail through the provider instead of falling back.

## Tests

Validation and exact launch-argument tests cover all six sandbox/approval combinations, automatic review, Claude modes, folder narrowing and invalid combinations. Existing alias tests remain. The coordinator folder test verifies that automatic review retains the read-folder brief. CLI argument forwarding and desktop/phone settings persistence have coverage.

Passed: 404 web unit tests with Node’s test runner (one test file at a time); whole protocol and CLI packages with the race detector; exact permission argument tests with the race detector; the whole coordinator package on Postgres; CLI forwarding and coordinator folder-brief stress checks, each 20 runs with the race detector beside CPU loaders. Hygiene passed with the configured private denylist. golangci-lint passed with zero issues using a larger execution budget after the initial command timed out; no repository lint or test timeout was changed.

The broad macOS process packages failed existing launch, capture and checkout tests and reached the package timeout, including a sequential retry with a short temporary directory. The existing Codex roots test also disagrees with macOS temporary-path resolution. Several existing Settings browser tests and the new browser test timed out. The failed browser stress attempt was stopped; no timeout was increased. Linux verification of the daemon and console terminal packages, all Settings browser tests and the new 20-run browser gate is assigned to the coordinator. Logs belong to the private task artifacts, outside this repository.

The final desktop settings test passed and produced a screenshot; the phone case reached the final save before its deadline. All screenshots and host-specific logs are private task artifacts.
