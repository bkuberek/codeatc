# V12b Terminal, coordinator brief, and discovery review fixes

Branch `fix/v012-terminal`. Specs: terminal.md, coordinators.md, worker-protocol.md, roles.md, and session-discovery.md.

## Scope

Resolve the command-input safety and queue-backpressure findings, cover production review-policy briefs with golden files, and bound retries of failed executable lookups. Each area has its own commit and updates its original task record.

## Decisions

Refuse vim NORMAL mode without changing it. Re-capture the typed command before Enter and fail closed if the captured input does not match. Distinguish command refusals from a full pane queue.

## Tests

Terminal regression tests exercise isolated real tmux servers and synthetic and capture-derived prompts. Focused terminal, delivery, and pane tests run with the race detector. Final validation results are recorded with the discovery fix.
