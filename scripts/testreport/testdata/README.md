# Timeout streams

Captured with Go 1.26.12 using `go test -json -timeout 1s .` in module `example.com/tr`.
Timestamps were removed, home/source paths replaced with `/home/user/`, and the fixture source directory replaced with `/home/user/fixture`.
The timeout is the behavior under test, not a delay used to synchronize a test. Unit tests replay the captured streams without starting a hung process.

`paused-timeout.jsonl` used this `timeout_test.go`:

```go
package tr
import "testing"
func TestP1(t *testing.T) { t.Parallel() }
func TestP2(t *testing.T) { t.Parallel() }
func TestHang(t *testing.T) { t.Run("paused", func(t *testing.T) { t.Parallel() }); select {} }
```

`resumed-timeout.jsonl` used:

```go
package tr
import "testing"
func TestP1(t *testing.T) { t.Parallel() }
func TestHang(t *testing.T) { t.Parallel(); select {} }
```

`parallel-timeout.jsonl` (CI10) used, in one package: a failing test, a parallel test that passes, and two parallel tests that hang, so the timeout panic lists two running tests beside a test that failed on its own:

```go
package tr
import ("testing"; "time")
func TestFails(t *testing.T) { t.Error("failed on purpose") }
func TestP1(t *testing.T)    { t.Parallel() }
func TestHangA(t *testing.T) { t.Parallel(); time.Sleep(10 * time.Millisecond); select {} }
func TestHangB(t *testing.T) { t.Parallel(); select {} }
```
