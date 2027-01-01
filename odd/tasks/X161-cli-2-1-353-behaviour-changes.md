# X161 Follow up the behaviour changes of Claude Code 2.1.353 and Codex 0.180.0

Branch `fix/x161-cli-behaviour-changes`, stacked on `fix/x156-certify-cli-versions`. Specs: session-discovery.md ("Claude Code sources", "Claude Code derivation", "Codex sources"), terminal.md ("Launch command").

## Scope

X156 certified both CLI versions and listed what the captures showed differently. This task checks each item against the code and the installed CLIs. The result is that no discovery or launch code needs to change: every item is either already handled or has no effect on what `atcd` reads. What changes is the specs, which now say so, and three tests that hold the behaviour.

1. **Permission prompt record order (Claude Code 2.1.353).** The assistant `tool_use` record that raises a permission prompt is written only after the prompt is answered, so the transcript of an open prompt ends at the turn's `user` record. Discovery takes the state from the registry, which is right. Without a registry (rejected, or its status unknown) the transcript reads `working`, and it cannot do better: a turn that is still thinking ends at the same record, so "unknown" would be wrong for every such turn. The visible prompt fallback already reads the prompt from the pane's screen for any session in a tmux pane, whatever decided its state, so the session reads `waiting_for_input` with `awaiting_permission` from `process`. A session with no pane has no screen and stays `working` from the transcript. Both outcomes are now in the spec and in tests.
2. **`sessionSince` and `formerNames` after `/clear`.** Not used. The process key already links the two session IDs (a new `sessionId` under the same key raises the generation), and the lane's last reported provider session in `lanes.json` carries that across a restart of `atcd`. `formerNames` holds nothing those two lack, and is lost with the registry file at exit. The peer feature `stops_memory_move` is reported with the other features and no code branches on any of them.
3. **Claude Code UI.** The modes `atcd` passes are the ones `claude --help` of 2.1.353 lists for `--permission-mode` (`acceptEdits`, `auto`, `bypassPermissions`, `manual`, `dontAsk`, `plan`; `default` passes nothing). The trust dialog that starts on "No, exit" is answered with `Down Enter` for the launch's own directory, by the first-run dialog code that the 2.1.353 captures in `internal/tmux/testdata/first-run` drive. The "make auto mode default" dialog is X162's.
4. **Codex 0.180.0.** `codex --help` takes `-a` with `on-request` and `never` only. `atcd` never passed `untrusted`, and a pair that names it is refused as a permission mode. `world_state`, `additional_tools` and `thread_settings_applied` are skipped or quiet, and every 0.180.0 rollout in the fixtures parses without drift. `collaboration_mode` was never read. The "Back to Agent Command Center" trust dialog is not reached: `atcd` trusts the folder with an argument.
5. **Codex daemon cases.** Still synthetic. No shared daemon ran on either capture machine, and none could be started here without a Codex login. The spec says so.

## Decisions

- The transcript fallback keeps `working` for a turn that ends at a `user` record. "Unknown" would keep the session's previous state, which is `idle` after a finished turn, and make every new turn read idle until its first assistant record. The screen is the evidence that tells the two apart, and it is already read.
- No change to `formerNames` handling; see item 2.

## Tests

- New, and passing on the base, because nothing needed fixing: `TestClaudePermissionPromptWithoutRegistryIsReadFromTheScreen` and `TestClaudePermissionPromptWithoutRegistryOrScreenReadsAsWorkingFromTheTranscript` (the 2.1.353 waiting-permission capture with its registry rejected, with a real permission dialog on the screen and with no screen), and `TestCodexApprovalPoliciesAreTheOnesTheCLITakes` (every sandbox with `on-request`, `never`, `untrusted` and `on-failure`).
- `go test -race` of `./internal/discovery/...`, `./internal/protocol/`, `./internal/daemon/terminal/` and `./internal/integration/`.
- `golangci-lint` 2.15.0 and `make hygiene`.

## Not done

- A real Codex shared-daemon capture (item 5).
- Whether Codex 0.180.0 still honors the folder trust argument and the notice hook hash was not re-verified: a session needs a login, and the first screen without one is the sign-in menu. Codex 0.179.0 was verified (terminal.md), and the next launch on 0.180.0 shows it.
