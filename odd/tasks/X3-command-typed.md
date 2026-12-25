# X3 Type slash commands without pasting

Branch `fix/command-typed`. Specs: terminal.md ("Slash command input"), coordinators.md ("Commands", "Commands when idle"), worker-protocol.md ("Desired state", pane relay input).

## Scope

Give `atc command` a dedicated command input path for immediate worker commands, commands queued for the coordinator's own lane, and worker commands requested with `--when-idle`. Preserve long instructions and submit Enter separately.

The generic pane sender could send text as one burst and the console adapter could switch long text to a bracketed paste. Commands had no check for existing unsent input. Enter was already requested separately after a delay; this change retains that ordering and verifies the bytes received by a fake CLI rather than assuming a successful tmux call means the CLI submitted the command.

## Decisions

- Mark coordinator command frames explicitly. Ordinary owner input and coordinator answers retain their existing behavior.
- Read the current pane before typing. Require a recognizable empty Claude Code or Codex prompt; refuse nonempty or unknown input with `busy` and an instruction to clear it. Preserve the draft. A pending command stays pending until input is empty or its existing timeout expires. Ignore dim provider placeholders.
- Type the slash-command name one character at a time with a short pause, preventing a CLI from classifying the command name as a pasted burst. Type instructions in UTF-8-safe chunks below the console paste threshold and the observer command limit. Send a separate named Enter after the existing delay.
- Use the same sender for relay and desired-state commands, keeping their existing permission, generation, expiry, and delivery-order checks.
- Cover real styled Claude Code 2.1.353 and Codex CLI 0.172.0 input regions with redacted fixtures. Recognize Codex's two-line agents/shortcuts footer without accepting multiline drafts before it. Parse extended SGR colors without treating their RGB mode or palette values as dim attributes. Background-shell, monitor, vim-mode and queued-message variants remain explicitly synthetic, with unknown input layouts refused.

## Tests

- Real tmux and a raw-input fake CLI distinguish bracketed-paste markers from typed bytes and record a line only after a real carriage return. The old long-text console path reproduces bracketed paste; both adapters deliver long commands through the new sender without paste markers. Draft refusal preserves unsent text.
- A real-tmux pending-command regression checks draft refusal and delivery after input is cleared. Existing queue ordering and renamed-session tests remain in place.
- Capture-derived input fixtures cover Claude's busy empty input between borders, named upper rule, custom status and permission footer, and Codex's empty placeholder composer and nondim footer. Mutations reject plain, colored and multiline drafts. Separate synthetic cases cover background-task, monitor, vim-mode and queued-message text outside and inside input boundaries.
- Coordinator tests verify immediate and own-lane commands carry the command marker and Enter. Daemon tests verify command frames take the guarded sender. Protocol tests reject command frames without exactly one Enter.
- `go test -race` for protocol, tmux, delivery, daemon terminal, coordinator, and console terminal packages passed. The final literal sender and delivery regressions also passed with the race detector after the multiline guard update.
- `node --test web/app/*.test.js`: 265 passed.
- Browser integration suite with the required Chromium path and `ATC_BROWSER_TESTS=1`: passed.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: passed, zero issues.
- `go test -race ./...`: all packages passed except the known local `TestInstallScriptShellcheck` failure, caused by an invalid shellcheck shim. Store tests passed; no database changes require a Postgres run.

## Not done

No store or migration changes. No real provider sessions were controlled; the regression uses isolated tmux servers and a fake CLI. Unknown prompt layouts are refused rather than guessed. No browser UI change or screenshots.

## Review fixes

V12b separates command-input refusals (`command_input`, HTTP 409) from a full pane queue (`busy`, HTTP 503 with Retry-After). The sender refuses unverifiable mode input before Enter, recognizes the inverse-cursor first cell of dim hints, checks the complete typed draft again before Enter, and clears a mismatched attempt with Escape and Ctrl-U. Initial drafts remain untouched; concurrent owner input during typing can be cleared. Unverifiable or truncated input fails closed. Command events remain downstream of successful Enter.

Regression coverage includes capture-derived hint text, space-only drafts, status lines starting with the prompt marker, real tmux concurrent-input cleanup, command frame codes, and queue backpressure.

Round-two review uses real default idle, typed, vim INSERT, vim NORMAL/search, and busy-turn layouts. Default inverse-space cursor cells are ignored; a mode-less NORMAL screen cannot be identified before typing, but its search overlay fails the second check. Cleanup sends Escape only for that overlay and Ctrl-U only for known nonempty input, with separate calls, a pause, and a capture after each. It never sends cleanup keys to a working turn or an unreadable/unknown layout, and reports an uncleared draft. Cursor fixture provenance is recorded in the fixture README. Real tmux regression helpers exercise both plain-draft clearing and history-search dismissal without Enter.

Round-three review adds real post-dialog cursor, draft, inline no-match, and empty-query search captures. Footer prefixes `search prompts:` and `no matching prompt:` refuse input even when the visible history match equals the command. Search dismissal uses Escape alone, polls up to 500 milliseconds for the prompt to return, and reports a restored draft or persistent search for manual clearing. The interrupt hint is read only below the lower rule. Unit and real tmux regressions cover history equality, stale matches, delayed redraw, and conversations quoting footer hints.
