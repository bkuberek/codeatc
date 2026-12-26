# X18: a demo script read an actor's hello without the director's lock

Main CI's Postgres job failed `TestTheDemoStartsAndStopsCleanly` with a data race after v0.15.2 merged: `(*director).next` (internal/demo/director.go) replaces a lane's `hello` under `d.mu` when an actor says hello again after reconnecting, while the `workerAsksOwner` script (internal/demo/scripts.go) and `play.describe` (internal/demo/play.go) read `p.l.hello` without the lock.

## Change

`play.cwd()` reads the hello's working directory under the director's lock; both readers use it. Neither caller holds the lock (`describe` runs after `maybePlay` unlocks, scripts run in their own goroutine), so it cannot deadlock.

## Tests

`go test -race -count=1 ./internal/demo/...` passed. The race was timing-dependent and seen once in CI.
