# X131 Guard every supervisor tick stage against panics

Branch `fix/x131-tick-panics`. Specs: coordinators.md ("Launch queue").

## Scope

Each stage of the coordinators supervisor's tick now runs inside its own guard: idle workers, the launch queue, self commands, loading pending commands, expiring approvals, settling notices, each project's supervision, and the expiry of pending commands that the loop runs when its timer fires. A panic is logged with its stack (once until the message changes) and the loop goes on. Before, a panic in any of these stages, for example from one bad stored row, crashed the console at every start.

`console.Guard` is the exported form of the console's own job guard (`Console.guard` now calls it); a panic comes back as a `*console.PanicError` that carries the stack.

## Decisions

- One shared guard rather than a second recover helper. Stage names are internal; only the tests see them, through a hook.
- A panic that happens while the module's mutex is held would still leave it locked. The stages hold it only around map reads and writes, so this is left as it is.

## Tests

- `TestAPanicInOneStageOfATickDoesNotStopTheTick` makes each stage of `superviseAll` panic in turn (two projects) and checks that every later stage still begins. It covers `superviseAll`, which had no test. Run against the same code with the guards removed, it fails with the panic reaching the test.
- `TestAPanicInTheExpireCommandsStageDoesNotEndTheLoop` panics twice in the loop's expiry stage and checks that the loop still runs it.

## Not done

The stages' own panics while holding the module mutex (see Decisions).
