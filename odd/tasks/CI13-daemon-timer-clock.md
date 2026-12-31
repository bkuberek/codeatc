# CI13 atcd's timers take an injected clock

Branch `ci/ci13-daemon-timer-clock`. Specs: worker-protocol.md ("Retry, backoff and sleep"), work.md ("Tests"). Follows CI7's "Not done" list (`odd/tasks/CI7-nosleeps.md`): a product timer measured in real time needs an injected clock in the product code.

## Scope

Four test files slept for about 6 seconds a run between them, and the stress gate's load made the sleeps timing-sensitive: the link loop's backoff (`internal/daemon/loop_test.go`), the backoff reset on wake and a check that an unchanged revision reads nothing (`desired_test.go`), the stale-epoch window and the parked link after a refused credential (`epoch_test.go`), and the work relay's refresh limit (`internal/daemon/work/serve_test.go`). Each timer now takes a clock the test controls, the tests advance it and wait on what they can observe, and the four files leave the `forbidigo` allowlist in `.golangci.yml`. Production behaviour and defaults are unchanged.

- `daemon.Timing` holds an unexported timer factory (`makeTimer`, beside the existing `makeSettleTimer`). `waitOrWake` and a new `sleep` are now methods of `Timing` and use it: the backoff of each loop, the heartbeat interval, and the 10-second poll for a new credential. Unset, they use `time.NewTimer` as before. `export_test.go` exposes `Timing.WithTimer` to the tests of `daemon_test` only.
- The stale-epoch window already read `Config.Now`; its test now sets it.
- `work.Timing` gains `After`, the wait of a refresh inside `RefreshAtMost` of the last read. Its default is `time.After`.

The other sleeps of these files were checks that nothing happened. Each now waits on a pass of the loop it is about: an upload attempt while the console is away, five more heartbeats with no new revision, a valid event behind the refused ones, three passes of the credential poll.

## Decisions

- **An injected timer, not `testing/synctest`.** The daemon's loops talk to the fake console over a real HTTP server and listen on a Unix socket, and the work relay runs over a real WebSocket. A goroutine blocked on network I/O is not durably blocked, so a synctest bubble's clock would not advance. The repository's pattern of an injected clock or timer (`store.WithClock`, `requests.WithTimer`, `makeSettleTimer`) fits.
- **One timer for the link's waits, not one per loop.** A test that drives the timer drives every link wait, and it uses one only where that is what it measures: with the console away only `open` waits, and after a refused credential only the poll does. Where a test needs other loops running on real time, it leaves the timer unset.
- **The backoff test checks each wait, not the gaps between calls.** With the timer in the test's hands, each wait is read when it is made and checked against its step of the schedule (1 s doubling to the 60 s cap, ±20 %, scaled), and exactly one attempt follows each wait. The wake test now proves the reset itself: the wait after the wake is back to the first step, where the old test only measured how soon the session opened.
- **The refused-credential test counts calls where atcd makes them.** The console's own count can still rise after the epoch ends, when a call that was cut short reaches it late (one run in twenty on one loaded CPU). A link wrapper in the test counts each call atcd starts; once the epoch's goroutines have returned, that count is final.
- **The refresh-limit test reads its waits, and the burst case allows for a leftover refresh.** A burst of five can leave one refresh queued behind the first, depending on when the loop takes it. The test checks only what holds either way: the burst waits the whole window and reads once, and the next wait is again the whole window. A second test covers a refresh partway into the window (it waits only the rest) and one after the window (it reads at once).
- **The queue-while-away test still runs on real time.** It waits for an upload attempt after each batch, and the upload's retry backoff is real. It has no sleep and it passes the stress gate. Driving it with the fake timer would also stop the heartbeats it relies on.

## Tests

- `go test -race ./internal/daemon/ ./internal/daemon/work/`: pass. Package wall time with `-race`: `internal/daemon` 21.6 s before, 15.7 s after; `internal/daemon/work` 5.1 s before, 2.5 s after.
- The rewritten tests alone, without `-race`: 7.3 s before, 0.9 s after in `internal/daemon` (0.66 s of it is the queue-while-away test), and 2.5 s before, under 0.01 s after in `internal/daemon/work`.
- A mutation check: removing the backoff reset on wake from `open` fails `TestWakeResetsTheBackoffOfAnAbsentConsole` ("the wait after the wake is 714ms, want 8ms to 12ms").
- `make stress`: 900 runs in `internal/daemon` (the selected tests, 20 times each, `-race`, two loaded CPUs) and 160 in `internal/daemon/work`, all pass; `TestBeadsReadsARealDatabase` skips without `bd`. The seven changed daemon tests also passed 50 runs each on one loaded CPU, after the counting fix.
- `make lint` with golangci-lint 2.15.0: 0 issues. `go vet -tags browser` on `internal/integration/...`, `cmd/...` and `internal/daemon/...`: clean.

## Not done

The rest of CI7's list. `run.go`'s restart waits (`link.Sleep` of 5 s) and the sleep watcher's ticker keep real timers, because no test of those waits sleeps.
