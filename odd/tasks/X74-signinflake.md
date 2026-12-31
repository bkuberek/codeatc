# X74 Sign-in relay watch test flake

Branch `fix/x74-signin-relay-flake`. Specs: [deployment.md](../../docs/specs/deployment.md) ("Reliable tests"), [worker-protocol.md](../../docs/specs/worker-protocol.md) ("Watch stream").

## Scope

`TestASignInRelayWakesTheMachineWithoutAHeartbeat` (`internal/console/logins`) failed once while the whole console tree and the store suite ran together with `-race` on SQLite, then passed alone. No log was kept. This task removes the test's dependence on elapsed time. No product code and no spec changes.

## Cause

The failure did not reproduce. Runs that all passed:

- `scripts/stress.sh -n 40` on the test: 40 of 40, on two CPUs beside two busy loops.
- The whole package 15 times on one CPU beside four busy loops.
- The test 40 times on one CPU beside eight busy loops. The sign-in path took 72 to 139 ms.
- The test 40 times with its SQLite files on a disk instead of tmpfs, with four writers calling fsync in a loop. The slowest run took 421 ms.
- The test 200 times beside the store suite, on four CPUs, with both test binaries writing to disk.

The product path has no lost wake-up. The watch takes the hub's wake channel before it reads the machine's revision (`Hub.Wait`). The sign-in bumps the revision before it pokes the hub (`Module.poke`). A poke between the read and the wait therefore closes a channel the stream already holds. The stream sends any revision above the reader's `Last-Event-ID`.

Without a lost hint, a slow run could fail only in two ways, and both measure elapsed time:

1. The test ran everything under a 5-second context: Desired, the watch, the wait for the hint, Desired again and the relay dial.
2. The rig's sign-in open wait was also 5 seconds. A login whose relay is not dialled in that time fails, and it leaves desired state. The test's Desired or dial then fails.

Under the original run's load, the store suite needed 1034 s and first hit its 10-minute timeout. A 5-second stall at that load is plausible, but this record does not prove it.

## Decisions

The test waits on conditions only. It uses the test's own context. Its open wait and limit are an hour, which matches the rig's watch poll, so no timer in the path can fire while the test runs. This removes deadlines rather than lengthening a wait. This test does not prove the open wait or the limit. `TestAMachineThatNeverOpensTheRelayFailsTheSignIn` and `TestASignInPastItsLimitTimesOut` prove them, and they keep their short timings.

A hint that is truly lost now leaves the test blocked until `go test -timeout` fails it, and the goroutine dump shows where the watch is waiting. When the test fails any other way, it logs the console's log, including the watch's debug line about a failed machine read.

Left as designed: the watch treats a failed machine read as a missed poke. Production recovers at the next 500 ms poll. In this rig, where the poll is an hour, only another poke recovers it.

## Tests

- `go test -race ./internal/console/logins/` passes on SQLite and on Postgres 16 (tmpfs).
- `scripts/stress.sh -c 0 -n 20` passes 20 of 20 on SQLite and 20 of 20 on Postgres, with `-race`, on one CPU beside a busy loop.
- `golangci-lint run ./internal/console/logins/...` reports 0 issues, and `make hygiene` passes.

## Not done

The original failure has no log, so its cause is not proven.

## Review fix

The review found one clock left: the machine's link client closes a watch stream after `protocol.WatchDeadAfter` (45 seconds) of silence, so a lost hint would close `hints` and fail the test then, not wait for `go test -timeout`. The test now watches through its own client with `link.WithWatchIdle(time.Hour)`, the same hour as the rig's poll and open wait.
