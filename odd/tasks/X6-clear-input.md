# X6 Clear a worker's input box

Branch `fix/terminal-clear`. Specs: [terminal.md](../../docs/specs/terminal.md#clear-input), [coordinators.md](../../docs/specs/coordinators.md#clearing-a-workers-input).

## Scope

Add an idle-only clear action to the session and session-terminal pages, `atc command <worker> --clear`, and `atc_command` with `clear: true`. Reuse the guarded command prompt reader and single-key cleanup through the existing pane relay. This recovers unsent drafts that otherwise block slash commands.

## Decisions

Clear is separate from the `/clear` conversation command and never sends Enter. Working and unrecognized screens refuse. Recognized search receives Escape alone and fresh captures. Ctrl+U receives a fresh capture before success. Coordinator permissions and owner confirmation for observed sessions remain the same as command and pane input. Return at most 200 Unicode characters of the discarded input, without persisting it in events or logs. Machine shells have no clear action.

## Tests

The affected tmux, protocol, daemon terminal, console terminal, coordinator, and CLI package tests pass. Captured Claude Code and Codex layouts cover draft clearing, spaces, search, busy and unknown layouts, ignored cleanup, and truncation. Real disposable tmux tests verify clearing through both adapters without Enter. All 270 Node tests pass. The browser terminal/session tests pass with Chromium.
