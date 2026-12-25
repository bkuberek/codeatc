# Codex turn-state replay

`working-replay.jsonl` is synthetic, based on the structural fields in the recorded `testdata/fixtures/codex/0.172.0/linux/no-daemon-idle/rollout.jsonl` and `0.177.3/darwin/queued-while-busy/rollout.jsonl` captures. All identities are invented; message text, arguments, and output are omitted.

The replay finishes a turn, hands off a new turn without `task_started`, starts a tool call, receives a stale completion, waits through tool output and usage, and finishes the active turn. Late output, a queued user message, and a repeated context leave it idle. A tool call and reasoning can each reopen work without a start event; explicit completion or interruption ends it. The long timestamp gaps represent tools that keep running without rollout updates.

`compaction-replay.jsonl` replays the structural sequence observed in a Codex 0.172.0 rollout that was reported idle while its terminal showed work. It contains the normal completion/start boundary followed by three compactions in the same active turn: `compacted`, `world_state`, repeated `turn_context`, `thread_settings_applied`, `token_count`, `custom_tool_call`, `item_completed`, `custom_tool_call_output`, and `token_usage_record`. All identities and timestamps are invented, and no content is copied. Every intermediate record preserves working until the explicit completion.
