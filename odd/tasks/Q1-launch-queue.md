# Q1 Launch queue

Branch `feat/launch-queue`. Specs: coordinators.md ("Launch queue"), terminal.md, roles.md, console-api.md, data-model.md, messaging.md, schedules.md, and demo.md.

## Scope

Launches can opt into a durable queue when machine capacity or a temporary limit prevents them from starting. The console checks the complete request, preserves its actor and launch ID, and retries in order through the existing launch preparation and pending-session path. Queueing works through the owner's launch form and on-demand role dialog, the launch API, the CLI, and MCP. Requests without queueing keep their previous behavior.

Migration 0025 adds the queue and its indexes on SQLite and Postgres. Listing and cancellation enforce project scope for coordinators. Terminal transitions, notices, and creation of a pending session commit together. An approved queued launch also links its resulting session back to its approval. Launch IDs remain reserved across queue states so another request cannot consume them. Database copying includes the new table.

The project and machine pages show queued launches, their expiry, blocking reasons, and cancellation. The queue checkbox uses the shared inline `field check` layout, and Maximum wait appears only when it is checked. Blocking reasons wrap beneath the launch label, with wrapping metadata cells, so desktop tables and phone cards remain within their panels. The launch refusal dialog offers queueing beside override when its causes can clear. The coordinator brief explains queueing instead of repeated retries. The supervised demo request retains its queue preference through approval.

## Decisions

- A queue entry stores the validated, resolved launch, including its machine and provider, and the original input for idempotency. JSON input comparison ignores object key order because Postgres JSONB can reorder keys. Random role providers resolve once.
- TTL starts on admission to the queue, after approval, and bounds waiting for room. The existing pending-launch timeout starts after dequeuing. Entries expire before any launch attempt at or after their deadline.
- Queue-enabled owner requests obey machine safeties and project limits. They never override a safety. Legacy owner launches remain unchanged.
- The runner uses the coordinator supervisor's five-second tick and hub notifications. A blocked entry holds younger entries sharing its machine or project, including dependencies through another held entry; unrelated machines and projects may proceed.
- An absent resource report is temporary. An explicitly missing CLI, signed-out provider, unsupported feature, forbidden machine, or invalid launch is permanent. A queue entry that encounters a permanent refusal fails and sends a notice; internal errors leave it queued for retry.
- Existing entries hold under pause, hands-off, and manual autonomy while TTL continues. An ended coordinator does not cancel its project's work. Notices fall back to the current live coordinator and then the owner. Owner requests notify the owner. Cancellation by the launcher sends no redundant notice.
- Listing returns active entries only, with a bounded display label instead of the stored prompt. Terminal entries remain as audit data. Queue events carry IDs and reasons, never prompts.
- Schedule launch actions retain their existing skip and pending-launch behavior and do not accept queue fields.

## Tests

- `go test -race ./...` on SQLite and Postgres 16, with a temporary home. The installed shellcheck executable is placed on PATH to avoid the known local mise shim failure.
- Store tests cover both queue bounds, stable FIFO ordering, idempotency at capacity, transaction rollback, terminal transitions, and event counts. The schema-equivalence and database-copy tests include the queue.
- Fake-clock coordinator tests cover classification, FIFO starts, expiry at the deadline, notices, validation before limits, approval before queueing, the resulting approval/session link, role limits and provider selection, paused entries, an ended coordinator's work, fallback notices, cancellation permissions, reserved launch IDs, and permanent failure.
- A real-tmux integration test invokes the actual CLI from a fake coordinator, queues against the machine cap, restarts the console, frees capacity, verifies the fake worker process starts through the real daemon terminal handler, and verifies expiry reaches the coordinator's message socket.
- `node --test web/app/*.test.js`: 255 tests, including choosing queueing instead of override and refusing to queue a missing tmux.
- `go test -tags browser ./internal/integration/browser/`: full browser suite. The queue test covers the launch option and TTL select, project and machine panels, cancellation, and the refusal dialog's queue action at desktop and phone widths. It also verifies the checkbox's inline alignment and normal size, the TTL field's hidden and visible states, and that reasons and tables stay inside their panels. The UI correction reruns this queue test and all 255 Node tests and refreshes the six queue screenshots. It waits on conditions. Screenshots are `queue-{desk,phone}-{form,project,machine}.png` in the browser screenshot output directory.
- `go build -o <temporary-directory>/ ./cmd/...`, `golangci-lint run` with version 2.15.0, `git diff --check`, and `make hygiene` after committing.

## Not done

`machine: "any"` is deferred as allowed by the task. Worker launches require an explicit machine, and role launches reuse their current default machine resolution. Supporting any machine also requires resolving machine-specific checkout paths and role briefs for each candidate. This release rejects `any` instead of silently choosing a machine.
