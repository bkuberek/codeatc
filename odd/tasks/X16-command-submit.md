# X16 Confirm slash-command submission

Branch `fix/command-submit`. Specs: terminal.md ("Slash-command input"), coordinators.md ("Commands", "Commands when idle"), worker-protocol.md (desired state and pane errors), data-model.md (event catalog).

## Scope

Confirm that slash commands leave the input after Enter. A successful tmux key write previously counted as success even when the CLI retained the entire command. Immediate commands, own-lane queued commands, and desired-state commands now report unconfirmed submission instead of recording success.

## Decisions

After the initial typing delay, poll every 50 milliseconds for up to two seconds and require the exact input in two consecutive captures before sending a single Enter. A recognizable partial prefix may continue settling; other mismatches retain the existing refusal and cleanup behavior. After Enter, observe for up to three seconds for an empty recognized prompt or recognized working screen, sending no further keys. Unconfirmed submission asks the requester to inspect with `atc screen` and use `atc answer -key Enter` deliberately if appropriate. Preserve pre-typing refusals and history-search cleanup.

An unconfirmed desired-state submission emits `session.command_failed`, journals its outcome across daemon restarts, removes only that pending command, and sends the requester a notice. An own-lane submission failure drops the queued command and notifies the requester. Immediate failures retain HTTP 409 with a submission-specific message. Notices and events contain no instructions.

The own-lane queue treats a WebSocket write attempt as possible dispatch. A lost reply, write failure, relay closure, timeout, or command refusal after possible typing drops the request and notifies the requester to check the screen; only known pre-dispatch failures and explicit queue-full refusals can retry. This uses an error marker rather than matching error-message text. A real console/WebSocket regression closes the relay after receiving the command and reconnects for a separate request, verifying the original command has only one input frame.

Post-dispatch failures now carry HTTP 409 `command_unconfirmed`. The warning and recovery instructions live in the protocol error detail itself, so the router's nested-error extraction cannot hide them: the command may already have been submitted; inspect with `atc screen`, then use `atc answer -key Enter` only if the command text is still there. The response has no retry hint and retains the own-lane error marker. Regressions cover a lost reply over a real immediate console/WebSocket route, serialized write/timeout/cancellation errors, and `atc command` printing the distinct code and complete message without retrying.

Desired-state delivery writes intent to the existing journal before the first typing call. Failure to persist intent prevents any typing. Recovery interprets an intent without an outcome as unconfirmed and never retypes it. Final outcome writes and reports use a cancellation-independent context bounded to five seconds; journal failures retry only the journal work. A failed intent write is re-read before retry in case it committed before returning an error. Tests use the real journal to cancel immediately after Enter, fail outcome writes, fail intent writes, and lose the reply to a committed intent write. No migration is needed: intent is another field in the existing journal outcome JSON.

The missing post-Enter check is verified in the old implementation. Paste timing, command completion, and insufficient settling time remain possible explanations for the first ignored Enter, not verified provider causes. Claude Code 2.1.353 and Codex both started in a disposable tmux server with a temporary HOME, but stopped at onboarding/sign-in. No credentials were accessed. Existing captured fixtures establish idle, typed, search, and running layouts. The review reproduced the retry hazard: a CLI accepted Enter but retained the old composer for 800 milliseconds before showing a permission dialog, which a retry could answer. A stale screen gives no positive evidence that Enter was ignored, so automatic Enter retries were removed. Real tmux regressions cover that delayed-dialog case, slow instruction absorption, and an ignored Enter; capture-transition tests cover search or unknown screens returning to the original command without additional keys.

## Tests

`go test -race ./internal/tmux ./internal/daemon/... ./internal/console/... ./internal/protocol ./cmd/...` passed under a temporary HOME on SQLite and again against a disposable Postgres 16 container with its data on tmpfs, with `ATC_TEST_DATABASE_URL` and `ATC_TEST_REQUIRE_DATABASE=1`. Coverage includes real tmux slow instruction absorption, the accepted-Enter/800-millisecond-delayed-dialog regression, ignored Enter failure, search/unknown-to-original-command transitions, existing prompt refusals, daemon failure journaling across restart, HTTP error propagation, requester notices for both queue paths, lost relay replies, shutdown during observation, and journal intent/outcome recovery.

`node --test web/app/*.test.js` passed all 296 tests. `mise x golangci-lint@2.15.0 -- make lint` passed with zero issues. No schema migration or browser flow changed.

`make hygiene` checks both the generic rules and the configured private denylist and is repeated after the follow-up commit.

## Not done

Authenticated provider submission could not be reproduced without signing in. No UI changes or browser screenshots are needed for this terminal-delivery fix.
