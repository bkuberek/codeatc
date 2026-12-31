# X122: delivery after a typed command uses the old snapshot; a busy wait counts toward the 2-minute refusal

Branch `fix/x122-delivery-after-command`. Specs: messaging.md ("Delivery by provider"), coordinators.md ("Commands when idle").

## Scope

Two delivery bugs in `atcd` (`internal/daemon/delivery`), found by a hunt of the messaging and coordinator code.

## Cause

1. **Delivery after a typed command.** `step` read discovery's snapshot once, typed the lane's pending command with `typeCommands`, and then delivered the lane's held messages with the same rows. Typing a command takes seconds (the text, the Enter 700 ms later, then the watch of the screen), and the command changes the session: `/clear` begins the next generation, and `/compact` starts a turn. From the old rows, a message for generation 1 went into generation 2 through the socket instead of being refused with `generation_ended`. On the tmux route, a message was typed into the turn the command had just started, which the idle rule exists to prevent.
2. **A busy wait counted as failing.** `failed` set `firstFailure` at the first failed try, and a later try that found the session busy (`errBusy`, including input that is not empty) never cleared it. A failure after a long wait for an idle session then measured the whole wait against the 2 minutes and refused the message as `undeliverable` at once. The spec says a message that waits for an idle session is not refused for waiting.

## Decisions

- When a pass typed a command, `step` reads discovery's snapshot again, and the clock, before it delivers or watches anything. The messages are delivered from the state after the command, as the spec's "read from discovery's snapshot at the moment of typing" asks, without holding them for a whole pass. `typeCommands` reports whether it typed, and `stepCommand` returns `(waits, typed)`. A command found typed in the journal after a restart does not count: nothing went to the pane in that pass.
- A try that ends in `errBusy` clears `firstFailure`, so only an unbroken run of failed tries counts toward the 2 minutes. A message still expires with its own time.
- No locks were added; behaviour outside these two cases is unchanged.

## Tests

- `TestAMessageHeldForAClearNeverReachesTheNextGeneration`, `TestAMessageAfterACommandIsNotTypedIntoTheTurnTheCommandStarted` (`after_command_test.go`) and `TestAWaitForAnIdleSessionDoesNotCountTowardsTheRefusal` (`give_up_test.go`): all three fail on the code before this change and pass after.
- Stress gate (`make stress`, `-race`, 20 runs each, two loaded CPUs): the three new tests, 60 runs passed; the existing command tests in `commands_test.go`, whose code path changed, 120 runs passed.
- `go test -race ./internal/daemon/delivery/`; `golangci-lint run ./internal/daemon/delivery/...`: 0 issues; `make hygiene`. The package does not touch the store, so there is no Postgres run.
