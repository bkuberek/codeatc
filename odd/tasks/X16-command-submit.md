# X16 Confirm slash-command submission

Branch `fix/command-submit`. Specs: terminal.md ("Slash-command input"), coordinators.md ("Commands", "Commands when idle"), worker-protocol.md (desired state and pane errors), data-model.md (event catalog).

## Scope

Confirm that slash commands leave the input after Enter. A successful tmux key write previously counted as success even when the CLI retained the entire command. Immediate commands, own-lane queued commands, and desired-state commands now report unconfirmed submission instead of recording success.

## Decisions

Poll every 50 milliseconds for up to 500 milliseconds after each Enter. An empty recognized prompt or recognized working screen confirms submission. Retry at most three Enters, only while the recognized input exactly equals the original command. Changed input and unknown layouts never receive another key. Preserve pre-typing refusals and history-search cleanup; submission verification sends neither Escape nor cleanup keys.

An unconfirmed desired-state submission emits `session.command_failed`, journals its outcome across daemon restarts, removes only that pending command, and sends the requester a notice. An own-lane submission failure drops the queued command and notifies the requester. Immediate failures retain HTTP 409 with a submission-specific message. Notices and events contain no instructions.

The missing post-Enter check is verified in the old implementation. Paste timing, command completion, and insufficient settling time remain possible explanations for the first ignored Enter, not verified provider causes. Claude Code 2.1.353 and Codex both started in a disposable tmux server with a temporary HOME, but stopped at onboarding/sign-in. No credentials were accessed. Existing captured fixtures establish idle, typed, search, and running layouts; real tmux tests reproduce a CLI ignoring its first Enter and a CLI ignoring every Enter.

## Tests

`go test -race ./internal/tmux ./internal/daemon/delivery ./internal/daemon/terminal ./internal/console/... ./internal/protocol` passed under a temporary HOME. A final race run also covered `./internal/daemon`. This includes real tmux command typing, ignored-first-Enter recovery, bounded failure, existing prompt refusals, daemon failure journaling across restart, HTTP error propagation, and requester notices for both queue paths.

`node --test web/app/*.test.js` passed all 296 tests. `mise x golangci-lint@2.15.0 -- make lint` passed with zero issues. Postgres binaries and a browser were unavailable; the affected console tests used SQLite. No schema migration or browser flow changed.

`make hygiene` passed with both the generic rules and the configured private denylist. It is repeated after the single task commit.

## Not done

Authenticated provider submission could not be reproduced without signing in. No UI changes or browser screenshots are needed for this terminal-delivery fix.
