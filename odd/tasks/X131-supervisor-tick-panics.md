# X131 Guard every supervisor tick stage against panics

Branch `fix/x131-tick-panics`. Specs: coordinators.md ("Launch queue").

## Scope

Each stage of the coordinators supervisor's tick now runs inside its own guard: idle workers, the launch queue, self commands, loading pending commands, expiring approvals, settling notices, each project's supervision, and the expiry of pending commands that the loop runs when its timer fires. A panic is logged with its stack (once until the message changes) and the loop goes on. Before, a panic in any of these stages, for example from one bad stored row, crashed the console at every start.

`console.Guard` is the exported form of the console's own job guard (`Console.guard` now calls it); a panic comes back as a `*console.PanicError` that carries the stack.

The stage that expires pending commands runs when the one-shot command timer has fired, and only it, queueing and typing re-arm that timer. A panic there now re-arms the timer to try again in a tick's time (`retryCommandTimer`, also used by the store-error path), so a waiting command still expires (review fix). A project's panic is logged with its stack as a stage's is, by the project loop (review fix; merged with X117, whose `recovered` and `supervisePanic` give way to `console.Guard` and `*console.PanicError`).

## Decisions

- One shared guard rather than a second recover helper. Stage names are internal; only the tests see them, through a hook.
- A panic that happens while the module's mutex is held would still leave it locked. The stages hold it only around map reads and writes, so this is left as it is.

## Tests

- `TestAPanicInOneStageOfATickDoesNotStopTheTick` makes each stage of `superviseAll` panic in turn (two projects) and checks that every later stage still begins. It covers `superviseAll`, which had no test. Run against the same code with the guards removed, it fails with the panic reaching the test.
- `TestAPanicInTheExpireCommandsStageDoesNotEndTheLoop` panics twice in the loop's expiry stage and checks that the loop still runs it.

- `TestAPanicInTheExpireCommandsStageStillExpiresTheWaitingCommand` panics once in the expiry stage after the timer fired by itself (no hand firing) and checks the waiting command still expires. It fails without the re-arm.

## Not done

The stages' own panics while holding the module mutex (see Decisions).
