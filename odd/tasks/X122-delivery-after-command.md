# X122: delivery after a typed command uses the old snapshot; a busy wait counts toward the 2-minute refusal

Branch `fix/x122-delivery-after-command`. Specs: messaging.md ("Delivery by provider"), coordinators.md ("Commands when idle").

## Scope

Two delivery bugs in `atcd` (`internal/daemon/delivery`), found by a hunt of the messaging and coordinator code.

## Cause

1. **Delivery after a typed command.** `step` read discovery's snapshot once, typed the lane's pending command with `typeCommands`, and then delivered the lane's held messages with the same rows. The command changes the session: `/clear` begins the next generation, and `/compact` starts a turn. From the old rows, a message for generation 1 went into generation 2 through the socket instead of being refused with `generation_ended`. On the tmux route, a message was typed into the turn the command had just started, which the idle rule exists to prevent.
2. **A busy wait counted as failing.** `failed` set `firstFailure` at the first failed try, and a later try that found the session busy (`errBusy`, including input that is not empty) never cleared it. A failure after a long wait for an idle session then measured the whole wait against the 2 minutes and refused the message as `undeliverable` at once. The spec says a message that waits for an idle session is not refused for waiting.

## Decisions

- After a typed command, the lane's messages wait until discovery shows a row observed after the command's Enter, with a bound; see "Review fix", which replaced a first fix that read the snapshot again.
- A try that ends in `errBusy` clears `firstFailure`, so only an unbroken run of failed tries counts toward the 2 minutes. A message still expires with its own time.
- No locks were added; behaviour outside these two cases is unchanged.

## Tests

- `TestAMessageHeldForAClearNeverReachesTheNextGeneration`, `TestAMessageAfterACommandIsNotTypedIntoTheTurnTheCommandStarted` (`after_command_test.go`) and `TestAWaitForAnIdleSessionDoesNotCountTowardsTheRefusal` (`give_up_test.go`): all three fail on the code before this change and pass after.
- Stress gate (`make stress`, `-race`, 20 runs each, two loaded CPUs): the three new tests, 60 runs passed; the existing command tests in `commands_test.go`, whose code path changed, 120 runs passed.
- `go test -race ./internal/daemon/delivery/`; `golangci-lint run ./internal/daemon/delivery/...`: 0 issues; `make hygiene`. The package does not touch the store, so there is no Postgres run.

## Review fix

A review (CHANGES, 1 MUST, 2 SHOULD) found the first fix of item 1 did not fix it in production.

- **MUST: the second snapshot was still the one from before the command.** The first fix read discovery's snapshot again once `typeCommands` returned. But `submitCommand` returns on the first 50 ms poll after the Enter that shows a running turn or an empty prompt, and discovery updates its snapshot only at the end of a cycle (every 500 ms or more, longer under load), after the provider wrote its files. The re-read returned the same rows; the tests passed only because the fake changed the source inside the Enter keypress. Now `atcd` stamps the moment just before the Enter (`typeCommand`'s `entered`), and `holdAfterCommands` (`after_command.go`) holds the lane's messages until discovery's snapshot has a row for the lane with a `state_at` after that moment or another generation. Discovery dates a state by its source and always after the state it replaces, so a row from before the command never passes. The wait is bounded by `commandSettle` (30 s): a `/compact` with nothing to compact can end before discovery's next cycle and leave the row as it was. Held messages are not tried, so the wait never counts toward `giveUp`. The re-read and the `(waits, typed)` results are gone. messaging.md, coordinators.md and worker-protocol.md say the real rule.
- **SHOULD 1: the restart case.** The outcome record of a command now keeps `typed_at`, the time of the Enter. `resumeCommands` holds the lane's messages from it under the same rule, for a reported command too; an intent with no outcome (the Enter may have gone) counts from the intent's journal time. A record from before this change has no `typed_at` and counts from its journal time, which is later than the Enter, so it can only hold longer, never less; the bound ends it.
- **SHOULD 2:** the claim that typing "takes seconds" is gone from this record and from `step`. The 700 ms come before the Enter, and the watch after it ends at the first matching poll, about 50 ms.
- Item 12 (`errBusy` clears `firstFailure`) is kept as approved.

Tests (`after_command_test.go`), with a fake source that shows a change only some reads after it was made (`changeAfter`), and a frozen clock so the bound never ends by itself:

- `TestAMessageHeldForAClearWaitsForDiscoveryToSeeTheClear`: discovery shows generation 2 five passes after the `/clear`; the message is refused with `generation_ended` and never reaches the socket. Failed on `6630b649` (`states [at_worker handed_off]`, through the socket).
- `TestAMessageAfterACommandWaitsForDiscoveryToSeeTheTurn`: the tmux route; the `/compact` turn shows five passes late; nothing is typed into it, and the message goes once the turn ends. Failed on `6630b649` (typed right after the Enter).
- `TestAMessageAfterACommandTypedBeforeARestartWaitsForDiscovery`: typed, restart, stale rows; the message waits, then is refused once generation 2 shows. Failed on `6630b649`.
- `TestAMessageAfterACommandThatChangesNothingGoesAfterTheBound`: rows never change; the message waits, then goes after the bound and is not refused. Failed on `6630b649` (delivered at once).
- The two zero-lag tests above stay.
- Stress gate (`scripts/stress.sh`, `-race`, 20 runs each on two CPUs beside two busy loops): the five tests above, the zero-lag ones, the `give_up_test.go` test and every test of `commands_test.go`, 260 runs passed. A first run caught a test that read the socket's lines right after the `handed_off` report; it now waits for the line.
- `go test -race ./internal/daemon/...`; `golangci-lint run ./internal/daemon/delivery/...`: 0 issues; `make hygiene`.
