# X7 Shared macOS environment reader

Branch `fix/x7-procargs`. Spec: session-discovery.md ("Nested sessions", "Test process isolation").

## Scope

Use the same exact kernel argument/environment boundaries for macOS test-process filtering and nested-session attribution. Remove the three per-process `ps` calls and whitespace-based environment parsing from lane discovery.

## Decisions

Read the effective UID with `kern.proc.pid` before reading `kern.procargs2`, preserving the previous ownership check without a child process. A shared parser skips the executable path, padding, and exactly the kernel's argument count before returning the NUL-separated environment. Assignment-like arguments, empty arguments, embedded spaces, and newlines cannot become lane metadata or test markers. Truncated layouts fail without reporting their contents.

The production filter's existing identity cache now holds the marker decision and the three allowlisted lane fields together. One successful kernel environment read supplies both callers. Its key still includes PID, start time, executable, and command name; exited identities are pruned, and failed reads are retried. Allowlisted values are cloned so their substrings cannot keep the original environment buffer alive. Raw arguments and environment bytes are never cached, logged, or persisted. Lane lookups use the same mutex as table updates rather than copying the mutex in a value receiver.

## Tests

- Targeted race tests of process environment readers, exact argument boundaries, production filtering, and nested discovery pass.
- Byte-layout fixtures cover lane assignments in argv, embedded marker-like text, empty arguments, real environment assignments, and malformed/truncated layouts.
- Shared-cache tests cover one read for both consumers, concurrent table/lane calls, PID reuse, executable changes, pruning, read failures, and test-provider descendant exclusion.
- Darwin process-reader tests cross-compile for arm64 and amd64. Darwin-specific tests inject kernel responses to check ownership, cancellation, syscall failures, malformed layouts, and absence of child processes.
- Full `go test ./...` under a temporary home: all packages pass except the documented local `TestInstallScriptShellcheck` shim failure.
- `golangci-lint run` with version 2.15.0: passes for the full Linux tree and the Darwin process-reader package.

## Not done

Native macOS execution requires a macOS host; this change was validated with portable byte-layout tests and Darwin cross-compilation on Linux.
