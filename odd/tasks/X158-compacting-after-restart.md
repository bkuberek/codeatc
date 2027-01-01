# X158 Compaction end after a restart, and hook records

Branch `fix/x158-compacting-after-restart`, stacked on `feat/g43-radar-legend-states`. Specs: session-discovery.md ("Claude Code derivation", rule 3; "Visible prompt fallback"), worker-protocol.md ("Heartbeat" row rules, "Event upload", snapshots).

## Scope

Follow-ups to the review of G43, which made a compaction its own state reason (`working` with `compacting`).

- **A restart in the middle of a compaction.** `atcd` restarts while an auto-compaction runs inside a long turn; by its first cycle the spinner is gone. Discovery dates a first-sight state at its source, the start of the turn, older than the `state_at` the console stored for the start of the compaction. The console applied a row's state change only when the row was newer, so it skipped the end and `compacting` (the radar's dashed rings, the badge) lasted until the turn ended. The console now applies the end of a compaction whatever the row's date (same live state, stored reason `compacting`, the row's reason is not), dated one millisecond after the start it ends when the row's date is not newer. A start that is not newer still moves nothing. The worst case is a compaction that ends early until the next capture shows the spinner again.
- **Hook records start no turn.** A user record with `rowSource` `hook` (`isMeta`, for example a session-start hook's output) after an `end_turn` read as the start of a turn in the transcript fallback, the same class of bug G43 fixed for `/compact`. With no assistant record yet it read `working` too. It is now skipped like the `local` and `harness` records. A typed prompt carries no `rowSource` or `recorded`, so none is hidden (G43's review counted the combinations in 30 days of transcripts: no typed prompt carried `hook`).
- **The interrupt record.** The specs now say that the `harness` record `[Request interrupted by user for tool use]` is skipped too, and that the fallback reads `working` from the `tool_use` block before it, as it did from the record: the outcome is the same and both are wrong until the registry or the screen decides.

## Decisions

- The fix is in the console rather than in discovery's dating of a first-sight row: the console is where the stored and the reported dates meet, and it also covers a row that is late or reordered for another reason. Discovery keeps dating first sight at the state's source.
- The end is dated `stored state_at + 1 ms`, which is what the store's ordering rule needs (`state_at` must grow) and what discovery already does for its own compaction ends.
- Snapshots apply the same exception, because they share the row path; the worker-protocol snapshot rule says so.

## Tests

- `TestRowCompactionEndOlderThanItsStartStillApplies` (`internal/console`): a restart row dated before the stored compacting start ends the compaction, dated after the start; an older start still moves nothing. It fails on the base (`reason="compacting"` after the row) and passes with the fix.
- `TestTailStateDerivation` (`internal/discovery/claude`): three new cases (a hook record after the turn keeps it finished, a hook record alone decides nothing, a prompt after a hook record starts a turn). The first two fail on the base.

## Not done

- The G43 screenshots were retaken from this branch's head, because G43 is not on `main` yet.
