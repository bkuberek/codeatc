# X11 Codex idle while working

Branch `fix/codex-idle-state`. Specs: session-discovery.md ("Codex sources," "State machine," and "Codex derivation"); terminal.md and worker-protocol.md provide the launch and reporting contracts.

## Scope

Correct Codex rollout state so a worker handling a handed-off message or a long foreground tool call remains working. Preserve idle after explicit completion even when a detached command later returns output.

## Decisions

The previous fold considered only `task_started` and `task_complete`, ignored their turn identities, and treated a rollout with no task events as finished. The initial rollout read is bounded to its last 1 MiB. On a long active turn, that window can omit `task_started` and contain only the later context, reasoning, tools, and usage. Defaulting this partial history to finished reports false idle. A structural replay also reproduces idle persisting through a new turn context, tool calls, and reasoning when no new start event appears. The replays use invented identities and no content: one derives record shapes from the existing recorded Codex captures, and one repeats the exact structural sequence supplied from a live incident rollout. That sequence compacts three times within the same running turn, without another start event.

Work evidence now includes a new turn context, tool calls, reasoning, and assistant commentary. Only explicit completion or interruption establishes idle, and a completion for another known turn cannot finish the active one. Metadata alone leaves a new session starting. Repeated context and completed items carrying the finished turn ID, queued user messages, token usage, and late tool output do not revive a finished turn. Approval remains open through reasoning and resolves when a tool call resumes. State timestamps use the record that establishes the transition, including the approval timestamp in the existing synthetic golden.

The parser retains structural fields only; no message text, arguments, or output is used to decide state. No terminal scraping, timeout to idle, database migration, or browser change is needed.

## Tests

The structural replay fails against the previous parser and passes with the fix. A fake Codex executable holds a real writer-lock file in disposable tmux, and the engine incrementally tails the replay. It checks the managed lane and rollout source, starting, missing start events, stale completions, tool output, explicit completion, a quiet foreground tool across an 18-minute simulated gap, and discovery restart during that work. The second replay checks all intermediate states across three same-turn compactions, including continued tool calls, completed tool items, and token usage, under real tmux and through discovery restart. Before that restart, a synthetic world-state padding record pushes the original start beyond the bounded first read; only the compaction and work records remain in the readable tail. Additional cases cover commentary versus final messages and approval preservation.

Validation uses Go 1.26.12 under disposable homes, installed ShellCheck first on PATH, and Chromium explicitly selected for browser tests.

- `go test -race -count=1 ./internal/discovery/...`: passes on SQLite, including both real-tmux replays and the bounded-tail restart.
- The compaction-tail regression fails with `idle (turn_finished)` against the original parser through a Go source overlay and passes with this change.
- `GOMAXPROCS=2 go test -race -count=1 -p 4 ./...`: passes on required Postgres in a disposable tmpfs-backed container. An earlier SQLite invocation overlapped the final guard edit and compiled incompatible source/test versions; its late-command assertion failure is superseded by the final targeted SQLite and full Postgres runs.
- `node --test web/app/*.test.js`: all 289 tests pass.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: passes with no issues.
- Required-Chromium full browser suite runs after the full Go suite and fails only at `TestYouTrackSettings/phone`, immediately after reload, with `Cannot find context with specified id (-32000)`. The isolated test also fails across three repetitions. Repeating it five times with the original parser through a source overlay reproduces the same failure, confirming it is independent of this change.

## Not done

No production provider session was controlled and no private transcript was copied. Only structural fields from the incident were supplied; no production transcript content was inspected. The existing YouTrack browser reload-context failure is outside this task. Screenshots are not needed for this discovery-only change.
