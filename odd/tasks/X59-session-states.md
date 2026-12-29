# X59 Session state from visible prompts

Branch `fix/x59-session-states`. Specs: `session-discovery.md` ("Visible prompt fallback") and `terminal.md` ("Pane view").

## Scope

Correct a lane that stays working after a provider stops emitting turn-completion records, and expose a permission dialog raised by background work while the lane otherwise appears working or idle. Both Claude Code and Codex use their verified tmux pane's visible screen as supplementary evidence.

## Decisions

Explicit provider completion remains the primary signal. A final assistant message alone does not finish a turn. A recognized empty idle composer and idle footer, without a busy indicator, must remain visible across consecutive successful captures for at least 30 seconds before a working lane becomes idle with reason `idle_by_screen`. New provider records, registry updates, conversation generations, and pane changes reset the debounce. Capture errors and unrecognized or busy screens break idle evidence. A restart begins a fresh debounce.

A recognized confirmation question with numbered choices immediately reports `waiting_for_input` with `awaiting_permission`, including when the main conversation has already ended. This existing reason preserves the guard that keeps queued slash commands from answering a permission prompt. The existing answer authorization and relay apply. A later composer makes an older menu conversation history rather than an active dialog.

Screen observations use the existing `process` source and discovery clock, with no schema change. Discovery retains derived evidence and times in memory; it does not persist or report screen contents. Headless sessions and sessions without their own verified pane retain provider-only derivation.

## Tests

The initial regression tests failed with Codex still working after the idle debounce and a Claude confirmation dialog still reported idle. The original incident's rollout was unavailable; its mid-turn message and missing completion sequence is a synthetic reproduction, not a claim to have recovered the original cause.

Recognition tests reuse the repository's captured Codex idle and folder-trust screens and Claude idle and busy screens. The background confirmation menu is synthetic. A fake provider in disposable real tmux panes exercises screen capture, the debounce, dialog appearance and dismissal, and a busy screen for both providers. No real provider CLI is started.

Validation uses Go 1.26 with `-race` under temporary homes:

- `go test -race ./internal/discovery/... ./internal/daemon/discover ./internal/integration ./internal/console/coordinators` covers the changed packages and callers, including existing coordinator answer checks.
- `go test -race ./internal/integration ./internal/console/coordinators` also runs against a disposable Postgres 16 cluster in tmpfs.
- `make stress` with the five new test names runs each 20 times under CPU load with `-race`.
- `node --test web/app/*.test.js`: 407 passed.
- `make lint`: no issues.
- `make hygiene`: no generic or private-denylist matches.

The five new tests passed all 100 stress runs. The whole discovery package encountered the unchanged `TestRealTmuxOneWorkerExitEndsOnlyItsLane` failure while waiting for a killed PID to disappear. A pristine `origin/main` archive reproduced the identical failure in 13 of 20 repetitions, establishing a pre-existing failure; that unrelated process-exit test is unchanged. The discovery subpackages and daemon adapter passed.

No UI code changed, so browser tests were not needed. Exact commands and backend results are retained in validation artifacts.

## Review fixes

A false `idle` is the dangerous direction: a coordinator, or the idle-worker safeguard, may type into or stop a lane that still works. The review found two such cases and four gaps.

- A Codex turn running one long command drew `• Working (… esc to interrupt)` above an empty composer whose footer still read `? for shortcuts`, and the screen read as idle. The shared composer parser now reads up to eight status rows above the lowest input: Codex's working status, recognized by `Working` or its elapsed time (a narrow pane truncates the hint to `esc to …`), and a Claude Code spinner with a tip between it and the rule, whose footer a narrow pane cuts. `atc command` and input clearing use the same parser, so they now refuse these screens too. The parser also accepts Codex's idle footer with a right-aligned notice such as `⚠ 1 warning · f2 to view`; before, such an idle input read as text.
- The correction now waits for `last_activity_at` to stand still: descendant CPU time, a subagent append, or a record restarts the 30-second debounce, and CPU time is sampled for a lane idle by the screen, so later work turns it back to working.
- Coordinator decision: a Claude Code lane whose main turn finished while a background agent runs is not idle. A registry `busy` or `waiting` after the main turn finished (Claude Code derivation, rule 2) blocks the correction. `session-discovery.md` and the idle-worker safeguard in `coordinators.md` say so.
- Dialogs: the question may be any `Do you want to …?` or `Would you like to …?` (Claude Code's edit and create prompts, Codex's edits prompt), `Allow …?`, or a trust question, also inside a box. The menu must be the active input: only blank rows, borders and key hints below the last choice, choices counting down to 1 with at most one selection marker, and wrapped choices indented past their number. A transcript view quoting a dialog, a numbered answer, and a numbered draft under a quoted dialog no longer match.
- Each capture runs under a 2-second timeout, and one that times out skips the rest of its socket for the cycle. `Resource limits` lists the captures: one per pane per 5 seconds, 4 a second for 20 sessions, which `TestResourceLimits` counts.
- The debounce follows the pane ID and socket rather than the tmux session name, and the Codex rule 2 note names the fallback.

Real captures replace the synthetic busy and dialog screens: Codex 0.172.0 busy with an empty composer, a draft, a command, and a narrow pane; its idle screen after a turn; its command and edits approval menus; Claude Code 2.1.353's create, edit and Bash dialogs, a wrapped narrow dialog, busy screens with a tip under the spinner, and a main prompt free while a background agent runs (its registry said `busy`). Both CLIs ran in a disposable tmux server under temporary homes against a loopback fake model endpoint; the fixture README describes them. The real-tmux test now replays these captures. Against the previous code, the new busy-screen, activity, background-agent, and recognition tests fail.

Validation of this round, with Go 1.26.12 and `-race` under temporary homes: `internal/tmux/...`, `internal/discovery/...`, `internal/daemon/...`, `internal/console`, `internal/console/terminal`, `internal/console/coordinators` and `internal/integration/...` on SQLite, the store-backed packages on a disposable Postgres 16 in tmpfs, `make stress` for every new or changed test that touches real tmux or timers, `make lint`, and `make hygiene`.

## Not done

No plain-terminal screen inference. Codex 0.177 and later, and Claude Code background agents that raise their own permission prompts, were not captured; their layouts are assumed to match 0.172.0 and 2.1.353. The original missed-completion event sequence is unknown; this change corrects the observable state through the agreed screen fallback. The pre-existing process-exit test failure remains outside this task.
