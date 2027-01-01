# G43 Radar legend, compaction and moons by default

Branch `feat/g43-radar-legend-states`, stacked on `feat/g38-curved-sector-labels`. Specs: session-discovery.md ("Claude Code sources", "Claude Code derivation", "State machine", "Visible prompt fallback"), worker-protocol.md (row rules), data-model.md (`session.state_changed`), console-api.md ("Display controls", "A blip", "Session roles", the radar's tests).

## What the owner saw

A coordinator's station usually shows its beacon, four arcs, but sometimes the arcs stood still and an amber ring blinked round it, while it was compacting. The legend did not explain either.

The arcs never disappear: a station always draws its beacon, which turns only while the session is `working` and stands still in every other state. The blinking ring was the ping of `waiting_for_input`. Discovery had reported the compacting coordinator as waiting for the owner:

- A `/compact` typed at Claude Code's prompt (2.1.353, reproduced on Linux in a scratch session) keeps the registry at `busy` while it runs, about five seconds for a short conversation, and shows `✻ Compacting conversation… (4s · ↓ 641 tokens)` as its busy status row. Nothing goes to the transcript until it ends.
- When it ends, the transcript gets a `compact_boundary` record and four `user` records after the turn's `end_turn`: the summary (`isCompactSummary`), a caveat (`rowSource` `harness`), the command and its output (`rowSource` `local`).
- The transcript tail took the newest `user` record as a prompt, so the turn looked unfinished. A coordinator with a background agent has a registry that says `waiting` (`permission prompt`) while its own prompt is free. Rule 2 reads that as background work only when the turn has finished, so the coordinator showed as `waiting_for_input`, pinging with a still beacon, until its next turn. A background shell (`shell`) kept it `working` the same way.

## Scope

- Discovery: a `user` record whose `rowSource` is `local` or `harness`, or that has `isCompactSummary`, starts no turn, so a compaction after a finished turn leaves it finished (`claude.Line.Local`). A typed prompt and a task notification carry no `rowSource` or `recorded`, so they still start one.
- Discovery reports compaction: when the provider says `working` and Claude Code's busy status row is the compaction spinner (`tmux.Compacting`, on the shared status-row parser), the session is `working` with the reason `compacting`. Starting and ending a compaction date the state anew.
- The console keeps a reason that starts or ends `compacting` within the same live state as a state change (`store.CompactionMove`), so it reaches the radar at once and shows in the session's state history.
- The radar draws compaction as its own mark: two dashed rings of the working colour close in on the ring every 1.6 s, the reverse of a ping. The sub-line ends with `compacting`, the option says "working, compacting", and the card and the Sessions list show a Compacting badge.
- The Sessions legend draws every mark in four groups (Who, How it is doing, Whose, Your marks): the shapes, every state with compacting and ended, the turning and the still beacon, the context ring, the provider's dot, the pause bars, the reticle and the chosen ring. Each group is a disclosure, open at the desk and closed on a phone. `LabRadar.glyph` takes `lit` and `marked` to draw the owner's marks.
- Subagents (moons) is on by default, as the owner asked during the task. A stored choice counts only once the owner has pressed the control.

## Decisions

- Compaction is a reason, not a new lane state: it is work, and `working` keeps every rule that depends on it (stalled, the idle safeguard, `atc command`). A seventh stored state would have touched every consumer of the state set.
- The console stores the reason through `SetSessionState` and writes `session.state_changed` from `working` to `working`. A state-reason-only patch would have needed its own event for the page to refresh at once.
- Codex is not covered: 0.180.0 prints `Context compacted` only after compaction, its status row stays its ordinary working status, and its rollout writes `compacted` once done. A compacting Codex session stays `working` with its usual reason, as the spec now says.
- Subagents on by default with `subagentsChosen`: every display control is stored whenever one changes, and older pages stored Subagents off, its old default. Without the marker, an owner who only ever touched Sweep would never see the moons.
- The compaction fixture `claude-2.1.353-compacting.ansi` is derived from the busy capture with the spinner row the scratch session showed. A raw capture of the scratch pane carried the machine's status line.

## Tests

- `go test -race` of `internal/discovery/...`, `internal/tmux`, `internal/store`, `internal/console`, `internal/protocol`, `internal/integration` and `internal/fixtures/...` on SQLite; `internal/store` and `internal/console` on Postgres 16 too. All passed.
- These tests fail on the base: `TestTailStateDerivation` (a compaction after the turn keeps it finished), `TestClaudeWaitingAfterTheMainTurnEndedIsWorking` (waiting and shell after a `/compact`), `TestCompactingReadsClaudeCodesCompactionSpinner`, `TestClaudeCompactionSpinnerIsCompacting`, `TestSetSessionStateRules` (the compaction move), `TestRowCompactionIsKeptAsAStateChange`, and the node tests for the compaction's rings and a glyph with the owner's marks.
- `node --test web/app/*.test.js`: 501 passed.
- Browser, with the headless shell: every `TestRadar*` test, `TestTheSessionsRadarInABrowser` and `TestTheWorkViewInABrowser`, with the new `TestRadarCompactingAndTheLegend` and the updated `TestRadarSubagents` and `TestRadarBlipSystem`.
- Stress: `TestRadarCompactingAndTheLegend`, `TestRadarSubagents` and `TestRadarBlipSystem`, 20 runs each under `taskset -c 0` with a CPU loader and `-race`, all passing. A first run found a race in the new step of `TestRadarSubagents` that checks off survives a reload: with reduced motion the scope draws once, which can be before the probe is installed. The test now pins a blip to get a fresh frame. `TestClaudeCompactionSpinnerIsCompacting`: 20 runs with `-race`.
- `golangci-lint` 2.15.0: no issues. `make hygiene` passed.

## Not done

- The Work radar's legend keeps its own key. It has no coordinators, compaction or moons.
- No Chrome stable on the build host. CI runs the browser tests on it.
