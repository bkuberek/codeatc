# X75 TestAMachineHoldsAtMostSixteenRelays hit a nil dereference once

Branch `fix/x75-relay-test-nil`. Specs: terminal.md ("Attach relay"), worker-protocol.md ("On-demand relay WebSocket"). No spec change: the product behaves as the specs say, and the fault was in the test.

## Scope

`TestAMachineHoldsAtMostSixteenRelays` in `internal/console/terminal` failed once in eight runs under load with a nil pointer dereference at `relay_test.go:151`. This task finds the cause, fixes the test, and makes the same failure report itself instead of panicking.

## Cause

The test runs against a machine with no atcd, so none of its relays is ever opened. A relay that atcd does not open within the console's open wait is released: `bridge` closes the browser's socket when its timer fires, and `finish` deletes the relay from the module's map, so it no longer counts towards the 16-relay limit. The test set that wait to 10 seconds, and it reported a session and dialed an attach 16 times before the seventeenth dial. When that loop took longer than 10 seconds (under `-race`, with the whole console tree running in parallel on a loaded machine), the first relay had already been released, the seventeenth attach was admitted, and `dial` returned a socket and an empty reply. The failure message then read `refused.StatusCode` through the reply's nil `*http.Response`, and the test panicked instead of failing.

Shown on the unchanged test by shortening the wait to 150 ms: the seventeenth attach is admitted and the test panics at `relay_test.go:151` every time. The run takes about 1.6 seconds when the machine is idle, which is why 40 loaded runs on a quiet machine did not reproduce it.

`TestASessionHoldsAtMostFourAttachRelays` had the same dependency, with a 5-second wait over five dials.

## Decisions

- The two limit tests give a relay an hour to open (`relayCapWait`). They test the limits, not the open wait, so the outcome no longer depends on how fast the machine runs. The relay tests that do test the wait (the unreachable machine, the relay route) keep their short waits. Closing the console at cleanup ends the waiting relays, so the long wait does not hold the test open.
- A new helper, `browser.dialRefused`, dials an attach the test expects to be refused. If the console admits the socket, or the dial fails without an answer, the test fails with a message that says which ("the seventeenth relay was admitted, not refused") and does not read the empty reply. The four places in the package that expected a refusal and read `refused.StatusCode` after a possible admission now use it.

## Tests

- With the wait shortened to 150 ms, the fixed test fails with `relay_test.go:154: the seventeenth relay was admitted, not refused` and does not panic.
- `go test -race ./internal/console/terminal/`: PASS.
- `scripts/stress.sh -n 40` on the four changed tests: 160 runs passed under `-race` on two CPUs with two busy loops.
- `golangci-lint run`, `make hygiene`: PASS.

## Not done

Nothing.
