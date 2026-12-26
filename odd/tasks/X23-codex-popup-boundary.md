# X23 Codex slash popup under conversation output

Branch `fix/codex-popup-boundary`. Specs: terminal.md ("Slash-command input").

## Scope

In v0.16.0, `atc command --when-idle <codex worker> /compact` typed the command into a live Codex 0.172.0 session in a 200x50 pane, then refused it as not confirmed and cleared it. The idle prompt before typing was read correctly as empty.

## Cause

X21 read the Codex slash popup up from the composer and required a blank row above the popup's top row. The live session drew no such row: the highlighted `› /compact` row (SGR `0;1;7`) sat directly under the last line of the turn (`Worked for …`), with one blank row below it, then the composer `› /compact`, a blank row, the metadata line, and no footer. The reader met the output line while it walked up the popup, decided there was no popup, and the confirmation that needs the complete popup layout never came. A manual Enter on that same screen started `Compacting context`, so the layout was the one X21 meant to confirm. The derived `/compact` fixture X21 used had been built from a `/` capture cut at the popup's top, which is why the blank row was assumed.

## Decisions

The popup is anchored on what Codex draws below it, not above it: popup rows (`/name` rows indented two columns, the highlighted one after `›` in inverse video), exactly one blank row, the `›` composer, a blank row, and the metadata line. The reader starts at the blank row over the composer and walks up while rows are popup rows; the first other row ends the popup, whatever it holds. Every fail-closed case from X21's review stays: no highlighted row, a second highlighted row, a missing metadata line, a frame caught mid-redraw, and SGR `38;5;237` or `7;27` read as no inverse all get no Enter. Two new ones join them: a popup with no blank row or with two blank rows over the composer.

Conversation output that happens to start with two spaces and `/` right above the popup is read as more popup rows. It is not highlighted, so it cannot change which command Enter would run. An inverse `› /…` row in the output counts as a second highlight and refuses the command only when the real popup has its own highlight. Accepted residual (review of a6751aeb): when the popup has no highlight yet, or there is no popup at all, an inverse `› /<typed command>` row in the output directly above can stand in for the highlight and the command is confirmed. That needs inverse `› /` text naming the typed command in Codex's own output, which has not been seen. Follow-up (also on main since X21): the popup branch of commandInputEnd accepts the footer `← for agents · ? for shortcuts` as the metadata line.

The derived `/compact` fixture is removed: the real capture replaces it in every test that used it.

## Tests

- Two sanitized fixtures from the live captures, `codex-0.172.0-real-compact-popup-under-output.ansi` (after `/compact`) and `codex-0.172.0-real-slash-popup-under-output.ansi` (after `/`, with `/model` highlighted). The path and title are replaced with `~/example/repo` and `example`, and the output rows kept above the popup are reworded. The originals were not committed.
- `TestRealCodexPopupUnderOutput`: `/compact` on the real capture gets exactly one Enter; on the `/` capture, and on that capture with the composer changed to `/compact` while `/model` stays highlighted, it gets no Enter and one Ctrl-U. The first case fails on the previous commit with `[C-u]`, as reported.
- `TestIncompleteCodexPopupIsNeverConfirmed` now runs on the real capture, with four new cases: a second highlighted row above the popup, the popup removed so output sits above the blank row, no blank row over the composer, and two blank rows.
- `TestRealCodexPlaceholderAndSlashPopup` uses the real capture for its other-highlighted-command case.
- `go test -race ./internal/tmux/... ./internal/daemon/delivery/ ./internal/daemon/terminal/`, the full suite on SQLite and on Postgres, `golangci-lint`, and `make hygiene` passed. The three Codex popup tests passed 20 runs in a row with `-race`, pinned to one CPU with a CPU loader on it.

## Not done

Codex was not driven here; the captures come from a session the coordinator ran. Other popups, such as a status line drawn between the popup and the composer, still fail closed with no Enter.
