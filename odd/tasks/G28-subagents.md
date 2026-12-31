# G28 Subagents on the radar

Branch `feat/radar-subagents`. Specs: session-discovery.md ("Subagents", "Claude Code sources", "Merge algorithm" step 6, "Report to the console"), data-model.md (`sessions.subagent_list`), console-api.md ("Nested session rows", "Display controls", "A blip": Shape, "The card", the blip system's tests).

## Scope

The owner asked to see a worker's subagents under it on the radar, off by default with an option to show them. A subagent (Claude Code's Agent tool, a Codex subagent thread) runs inside its session's process: it has no lane, terminal or messages, and atcd found it only as a count.

- atcd reports each subagent of a session in the row's new `subagent_list`: `{id, type, task, started_at, last_activity_at, active}`. For Claude Code it reads the sidecar `agent-<hex>.meta.json` (`agentType`, `description`, `finished`, at most 4 KiB, again when it changes) and the first record of the subagent transcript; for Codex, the spawn's `agent_role` and `agent_nickname`, the thread's name and the `session_meta` timestamp. `subagents` keeps counting every subagent transcript.
- The console stores the list in a new column (migration 0053, `sessions.subagent_list`), serves it in the session view, and writes the final row's list, with none active, when the session ends.
- The Sessions radar has a **Subagents** display option, off by default and remembered with the others. With it on, each active subagent is a moon round its session, and the pinned session's card lists its subagents with their type, task and running time, read only. The legend explains the moons.

## Decisions

- **Active.** Claude: the sidecar's `finished` is not `true` and the transcript was written in the last 10 minutes (a subagent without a sidecar, from older versions, is active while it is written). Codex: a turn of the thread runs. The sidecar is authoritative when it says finished, so the radar does not wait for a quiet period.
- **How long a finished one stays listed.** 10 minutes after its last activity, then it leaves the list (the count keeps it). At most 16 entries, active first, then the most recent. A bounded list keeps rows small.
- **Throttling.** A subagent's `last_activity_at` alone is compared like the row's own, at most once per 30 seconds, so a busy subagent does not resend the row every second; a start, a finish or a removal goes out within a second.
- **The task is the one prompt-derived text atcd reports.** It is the short description the agent gave the Agent tool, cut to one line of at most 120 bytes, never the subagent's prompt or output. The spec's list of what atcd never reports names this exception.
- **Moons.** 1.2 px dots, smaller than a satellite's 2.4 px, on a circle 2.6 px outside the blip's disc, at most 8 drawn, turning once every 12 s (still with reduced motion). The moons' circle is part of the blip's disc, so the no-overlap rule and the satellites' orbit make room for them; a satellite and a group draw none. A moon is not a blip: it is not selectable, not an option of the listbox, not counted in the readout.
- **Migration tests.** The store's migration tests that write fixtures with this release's store before running later migrations add and drop the new column, as they already do for 0041 and 0049.

## Tests

- `go test -race` of `internal/protocol`, `internal/discovery/...`, `internal/store`, `internal/console/...` and `internal/integration` on SQLite, and of `internal/store`, `internal/console` and `internal/integration` on Postgres 16 in tmpfs: pass. The migration was numbered 0051 for the local runs, because the runner refuses the gap before 0053 until the lower migrations merge.
- New: `TestClaudeSubagentsAreListedFromTheirSidecars` and `TestCodexSubagentThreadIsListed` (discovery, on the captured fixtures with sidecars added), `TestListSubagentsKeepsActiveAndRecentlyFinished`, `TestFinishedAndQuietSubagentsCopy` and the extended `TestSubagentThreadsJoinTheirParent` (merge), `TestSubagentTaskIsOneShortLine` and `TestRowValidatesItsSubagents` (protocol), `TestASessionKeepsItsSubagents` (console, through the owner API), the moons' node test in `web/app/radar.test.js`, and the browser test `TestRadarSubagents` with the option off and on.
- The Claude subagent goldens now carry `subagent_list`; the fixture rig sets each subagent transcript's modification time to its newest record so the goldens do not depend on when the test runs.
- `TestRadarSubagents` found that toggling the option did not restart a still scope's frame loop (reduced motion), so a nested session's satellite kept its old orbit inside the new moons until the next data refresh; the toggle now resumes the loop.
- `node --test web/app/*.test.js`, `make lint`, every `TestRadar` browser test, `make stress` and `make hygiene`.

## Not done

- The Sessions list's table does not show the subagents; only the radar asked for them.
- No captured fixture has a sidecar: the discovery test adds sidecars to the captured subagent case.

## Review fixes

The review (verdict CHANGES) found that one odd subagent entry could cost a machine its whole snapshot, and asked for robustness tests and two cuts in polling cost.

- **An entry always validates.** A row whose `subagent_list` held an entry with an empty ID, an ID over 128 bytes or a type over 128 bytes failed `SessionRow.Validate`, and `atcd` then dropped the machine's snapshot on every heartbeat. A file named `agent-.jsonl` gave the empty ID, a long file name or Codex thread ID the long one, and a Codex `agent_role` went into `type` uncut. `merge.ListSubagents`, which builds the list for both providers, now cuts `type` and `task` to one line of 120 bytes, sets a time before 1970 to none, and leaves out an entry that `protocol.Subagent.Validate` (now exported, and what the row's check calls) still refuses; the `subagents` count keeps it. No other field can fail: `active` is a bool, and the list is cut to 16.
- **Finished subagents cost no stat.** The sidecar of a finished subagent is looked at again only when its transcript's size or time changes.
- **The head is read once.** The first record is read until it is whole (a newline, or 64 KiB without one); a whole first record without a `timestamp` is not read again as the transcript grows.
- **Spec.** `session-discovery.md`, "Subagents", says how an entry is kept valid, that an unparsable sidecar keeps the last values, and when the sidecar and the first record are read again.
- **The migration is 0053**: committed as 0056 and renumbered by the coordinator at merge, after 0051 (G36) and 0052 (X76).

Tests: `TestListSubagentsLeavesOutWhatARowRefuses` and `TestSubagentListStaysValidWithALongRoleOrID` (merge), `TestClaudeSubagentWithABadNameOrTypeKeepsTheRowValid`, `TestClaudeSubagentSidecarsThatCannotBeRead` (not an object, over 4 KiB, a folder; rejects counted once and no re-read), `TestClaudeSubagentListHoldsSixteen`, `TestFinishedClaudeSubagentIsNotLookedAtAgain` and `TestSubagentHeadIsReadOnceItsFirstRecordIsWhole` (discovery). The rig's counting file system reports each read range. `go test -race` of `internal/protocol`, `internal/discovery/...`, `internal/daemon/...`, `internal/store` and `internal/console/...` on SQLite, `internal/store` and `internal/console` on Postgres 16 in tmpfs (with the migration numbered 0051 for the runs), every `TestRadar` browser test, and the stress gate on the subagent tests of discovery, merge and protocol (20 runs each under load with `-race`): pass.
