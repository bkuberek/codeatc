# M2 macOS CPU without top

Branch `fix/macos-cpu`. Specs: metrics.md ("Readings", "Tests of machine health"), worker-protocol.md ("Heartbeat").

## Scope

`atcd` on macOS reads CPU use from Mach's `host_statistics` with `HOST_CPU_LOAD_INFO` instead of running `/usr/bin/top -l 2 -n 0 -s 1`, so each measurement no longer starts a process for CPU and no longer ends with "the machine could not be measured in full" and `cpu: top: signal: killed`.

What killed `top` was `atcd` itself. `readCPU` ran `top` under its own 5-second `context.WithTimeout` through `exec.CommandContext`, which sends SIGKILL when the deadline passes. The log's warnings came 5.0 seconds after each measurement tick, and nothing else in the path has a deadline: `measureOnce` passes the epoch's context, which has none, to `Machine.Measure` and on to the sampler. `top` walks every process in each of its two samples even with `-n 0`. On a worker machine with about 550 processes, that cost 0.2 s of user and 1.2 to 1.6 s of system CPU besides the 1-second wait between the samples. A launchd agent with `ProcessType` `Background` runs in the darwin background band, at scheduling priority 4 with throttled I/O. Measured on that machine with a copy of `readCPU`, run with `env -i` and stdin from `/dev/null`:

| Policy | Ambient load (8 logical cores) | `top` took |
|---|---|---|
| Application (`taskpolicy -a`) | about 7 | 1.8 to 1.9 s |
| Background (`taskpolicy -b` or `-c background`) | about 7 | 3.1 to 3.9 s |
| Inherited background band (priority 4, as the agent's) | about 7 | 4.3 to 4.9 s |
| Background, 60-second timeout | about 5 | 2.6 s, exit 0 |
| Background, with eight application-class busy loops | above 100 | killed at 5 s every time; not done in 60 s |

So `top` ran close to 5 seconds on a busy machine and went past it when anything else ran. With a long timeout it always exited 0, so no other process killed it. While the busy loops ran, the running `atcd` logged the warning at every tick, and `vm_stat`, the other process a measurement starts, missed its deadline twice.

- `internal/daemon/mach_darwin.go` and `mach_darwin.s`: `hostCPUTicks` calls `mach_host_self` (once) and `host_statistics` through libSystem without cgo, the way `golang.org/x/sys/unix` calls libc on macOS: `//go:cgo_import_dynamic`, a `JMP` trampoline in assembly that assembles for amd64 and arm64, and the runtime's `syscall.syscall6` by `//go:linkname`, declared `//go:uintptrescapes`.
- `internal/daemon/resources_darwin.go`: `readCPU` reads the ticks and answers the busy share since the previous measurement, absent on the first, like Linux's `/proc/stat` path.
- `internal/daemon/resources.go`: `machCPUTicks` (user, system, idle, nice) gives busy (`user + system + nice`) and total (busy plus idle); `cpuState.stepMach` reads the ticks under the state's lock, so concurrent readings are stored in the order they were taken, and carries the 32-bit counters on to 64 bits, so a wrap between two measurements still counts. `parseTopCPU` and its fixtures are gone.
- metrics.md gives the new macOS source and its tests. worker-protocol.md says the first report after `atcd` starts has no `cpu_used_pct` on either system.

## Decisions

- Mach through libSystem, not a cheaper `top`. Any process started by a throttled background daemon can miss a deadline on a busy machine, and `top` costs most of its time walking processes whatever its flags. `host_statistics` answers in microseconds and needs no new dependency. The release builds with `CGO_ENABLED=0`, so cgo was not an option.
- The share covers the time since the previous measurement, a heartbeat interval, as on Linux, instead of `top`'s one second. The first report after `atcd` starts has no CPU on macOS too.
- `host_cpu_load_info`'s counters are `natural_t`, 32 bits, and wrap. The idle counter of an 8-core machine wraps about every 62 days. Each counter is carried on modulo 2^32 from the previous reading, so the share stays right across a wrap.
- `mach_host_self` is asked once: each call adds a reference to the host port's send right.
- `host_statistics` gets the addresses of the ticks and of their count as integers. `//go:uintptrescapes` on the bodyless `syscall6` declaration puts both on the heap, which never moves, so a stack that grows during the call cannot leave an address stale. Go 1.26 honours the directive there: `-gcflags=-m` reports both moved to the heap because of it. It costs two small allocations per measurement.
- The ticks are read and stored under one lock. An older reading stored after a newer one would look like a wrap of every counter and give a share near 100%.
- macOS counts an idle core's ticks when the core wakes, so the total can stand still for up to a second. Tests that compare two readings wait until the total moves, at most 5 seconds.

## Tests

On macOS 12.7 on Intel (darwin/amd64), with Go 1.26.12:

- `TestMachCPUTicksAndTheShare`, on every system: the share between two readings, none from the first, none when nothing moved, and the right share when a counter, or a sum of counters, wrapped at 2^32 between them. `TestAFailedMachReadingStoresNothing`: a failed reading leaves the previous one in place. `TestMachTicksAreReadUnderTheStatesLock` and `TestConcurrentMachReadingsAreStoredInTheOrderTaken` (32 goroutines, a tick source that yields between taking and returning a reading, the counters wrapping halfway): every share is 50%; with the read moved out of the lock both fail, the second with 1684 of 6399 shares at 100%.
- On macOS, `TestHostCPUTicksMoveForward`, `TestReadCPUGivesAShareFromTheSecondCall` and `TestReadCPUIsCheap` call `host_statistics` on the machine. `TestHostStatisticsWritesIntoHeapMemory` finds the two heap allocations of `hostCPUTicks`; without the directive it finds none and fails. `TestConcurrentReadsOfTheCPUStayInRange` reads the machine's CPU from 16 goroutines at once. `TestSystemSamplerReadsThisMachine` checks the first sample has no CPU and a later one has a share from 0 to 100, on macOS and Linux.
- Stress gate: those tests, `TestParseProcStatAndTheCPUShare` and the sampler test with `-race -count=20`, 20 of 20 each, with eight busy loops in the tests' own scheduling class and a load average of 8 to 9.5.
- `go test -race ./...` on SQLite, on this branch and on `main` under the same load: 14 packages failed on each, 12 of them the same. On `main`, `internal/daemon` failed with `sample: cpu: top: signal: killed` in the two sampler tests; on this branch it passes. The other failures are tests with wall-clock bounds on a loaded host, the Linux-only `atcd setup` tests that look for a systemd unit, and tools behind version-manager shims that a temporary `HOME` breaks (`jq`, `node`). `internal/daemon/usage` and `web` pass when the real `jq` and `node` come first on `PATH`.
- `go test -race ./...` on Postgres 16, with the real tools first on `PATH`: 55 packages pass, `internal/daemon` and `internal/store` among them; the 9 that fail are among the 12 that failed on both branches on SQLite. Each failing test failed on `main` too, except one integration test with a wall-clock wait and the tests that were running when a package reached the 10-minute timeout.
- `GOOS=linux go vet ./...`, `go vet` of `internal/daemon` for darwin/amd64 and darwin/arm64, and `CGO_ENABLED=0` builds of `atcd` for both. The binary imports `_host_statistics` and `_mach_host_self` from libSystem.
- `golangci-lint` 2.15 (`make lint`) with `GOOS=linux`: 0 issues. On macOS it reports one issue, on `main` too: the `//nolint:unconvert` of `systemProbe.Device`, which only Linux needs.
- `node --test web/app/*.test.js`: 324 of 324 in three runs of four; in the fourth, run while the Go suite loaded the host, `markdown.test.js`'s 2-second bound on reading pathological text failed.
- End to end: `atc-tower serve` and `atcd join` and `atcd run` under a temporary `HOME`, `atcd` under `taskpolicy -b` (scheduling priority 4). In 45 seconds without the busy loops and in 60 seconds with them, `atcd` logged no "could not be measured" warning. The console's machine view showed `cpu_used_pct` (19.6, then 63.8 under the loops), with memory, swap, uptime and load. In the same 60 seconds, the installed release of `atcd`, which still ran `top`, logged the warning 6 times.

## Not done

- `vm_stat` still runs as a process for `memory_available_bytes`, under the same 5-second deadline, and it missed it twice under heavy load. `host_statistics64` with `HOST_VM_INFO64`, through the same trampolines, would replace it.
