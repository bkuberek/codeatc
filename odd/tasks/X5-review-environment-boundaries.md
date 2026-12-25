# X5 Read exact process environments and cache marker decisions

Branch `fix/v13-review`. Spec: [session-discovery.md](../../docs/specs/session-discovery.md#test-process-isolation).

## Scope

Prevent a real macOS worker's task argument from being mistaken for a fake-agent environment marker, avoid environment subprocesses on each scan, and preserve Linux environment-value boundaries.

## Decisions

macOS reads `KERN_PROCARGS2` directly through the existing system library. Parse its executable path, padding, and exactly `argc` NUL-terminated arguments before inspecting the environment. Argument text and words inside another environment value cannot act as marker names. Linux splits only on NUL, including values containing spaces or newlines.

Cache successful boolean decisions by PID, start time/key, executable, and process name. Prune exited identities on each successful process-table read, retry failed environment reads, and recalculate descendants so a cached fake parent's new children remain excluded. Retain no environment or argument contents.

## Tests

The discovery suites pass with race detection. Boundary fixtures include marker-like task arguments, another value containing marker text, actual empty markers and test sockets, and malformed argument layouts. Cache tests cover reuse, exec changes, new descendants, pruning, and read failures. The process-source test binary cross-compiles for macOS arm64; a macOS runtime was not available on this Linux worker.
