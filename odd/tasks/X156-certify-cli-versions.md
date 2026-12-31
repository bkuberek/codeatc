# X156 Certify Claude Code 2.1.353 and Codex 0.180.0

Branch `fix/x156-certify-cli-versions`. Specs: session-discovery.md ("Test fixtures", "Format drift"). Guide: CONTRIBUTING.md ("To add a CLI version").

## Scope

Every machine showed `untested_version`. The fleet runs Claude Code 2.1.353, and Codex 0.180.0 is the version being pinned, but `TestedVersions` listed only 2.1.332 and 2.1.346 for Claude Code and 0.177.3 and 0.172.0 for Codex. This task adds the Linux and macOS fixture sets for both versions.

- **Captured on a Linux worker machine** with `atcd fixtures capture` built from this branch. Each session ran in a disposable git repository in a tmux server of its own. Claude Code 2.1.353: `idle` and `working-tool` from one session, and `waiting-permission` and `after-clear` from a second one, as the 2.1.346 set was split. Codex 0.180.0: `no-daemon-idle` and `waiting-approval` from one `--no-daemon` TUI started with `-a on-request -s read-only` and effort `low`, in the same directory as the Claude sessions, with the same fixture key, like the 0.172.0 set.
- **Captured on a macOS worker machine** the same way: Claude Code 2.1.353 `idle` and `working-tool` from one session and `waiting-permission` and `after-clear` from a second one, both started with `--permission-mode default` (manual mode), and Codex 0.180.0 `no-daemon-idle` and `waiting-approval` from one `--no-daemon -a on-request -s read-only` TUI with effort `low`, all in one directory with one fixture key. On this machine both CLIs run through a `sh` wrapper, so `ps.txt` has an `sh` row between the shell and the CLI, as in the 0.177.3 set.
- **Synthetic cases** are copies of the new captures with the edits of the 2.1.346 and 0.172.0 synthetic cases. Claude Code: `plain-terminal`, `stale-registry`, `pid-reuse`, `pid-reuse-other-process`, and `subagent`, whose transcripts are the 2.1.332 ones with this registry's session ID and directory. Codex: `compacted-thread`, `window-plus-plan`, `window-weekly-only`, `subagent-thread`, `daemon-one-candidate`, `daemon-two-candidates` and `dormant-daemon-thread`. The macOS synthetic cases are the same ones, with the macOS edits of the 2.1.332 and 0.177.3 sets: `plain-terminal` runs under `login` and Terminal.app, and the Codex daemon is PID 53872. The 0.172.0-only regression cases `managed-nested-codex` and `managed-starting-race` were not copied.
- `TestedVersions` and the README list the four sets. Goldens were written with `-update`. Every new golden gives the same states, reasons, sources, warnings and subagent counts as the case it replaces. The one difference is in `waiting-approval`: its thread had finished a turn before, so it adds a `usage.window` and a `usage.session` event. Each macOS golden gives the same as its Linux counterpart, except `plain-terminal`, whose terminal kind is `terminal` instead of `ssh`. Against the 2.1.332 macOS set, only `working-tool` differs: 2.1.332's `sleep` had gone to the background and the session read `idle`; the 2.1.353 one is `working` from the registry.
- **Redaction fix.** After a `/clear`, Claude Code 2.1.353 writes `sessionSince` and `formerNames[].until` into the registry. The capture tool did not shift them as times, so they kept the real capture date while every other time moved. Both are now epoch-millisecond time keys. `TestRedactionRules` checks them; it failed on the base.
- **Integration helper.** `fixtureOn` in `internal/integration` required exactly one version per system, so a second Linux set broke 20 tests ("fixture claude/working-tool for linux: [2.1.346 … 2.1.353 …]"). It now takes the newest version that has the case, so the integration tests run on the new captures on both systems.

## Review fixes

The review found two redaction gaps, fixed before publication.

- **Numeric times.** The capture tool shifted only the epoch times it listed, and only whole ones. Codex writes `create_time` (fractional epoch seconds) in the metadata of each message, and Claude Code writes `sentAtMs` on a queued message; both kept the real capture date next to ISO times 400 days earlier, which gave away the date and the shift. The redactor now shifts both, with `ShiftNumber`, which moves the integer part and keeps the fraction digit for digit. An audit of every fixture set against its records' ISO times found more of the same in older sets: `create_time` in every Codex set (0.172.0, 0.177.3, 0.180.0), `started_at` and `completed_at` in 0.172.0 and 0.177.3 (captured before the tool shifted them), `sentAtMs` in the Claude subagent transcripts of 2.1.332, 2.1.346 and 2.1.353 (copied from 2.1.332), and `sessionSince` in the 2.1.346 `after-clear` registry. A one-off program, not committed, applied the same transform (`ShiftNumber`, minus 400 days, the shift every set used) to each such value later than May 2026; every shifted value was earlier. It changed only number tokens: 646 values in 56 files. Afterwards every numeric time of a record sits at its ISO time, save `resets_at`, which is ahead by the window. No golden changed, because discovery reads the ISO times.
- **A check for the next one.** The redaction check, which runs at the end of every capture and in `TestFixturesAreRedacted`, now refuses a number that reads as an epoch time under a key the redactor does not shift (`expected.json` excepted), so a new time field stops a capture instead of leaking.
- **A long number in a path.** The macOS sets kept the 12-digit session number of a Claude Code scratch directory (`/private/tmp/claude-501/s/<digits>/`). The capture tool now fakes every path component of eight digits or more with a number of the same length from the capture's HMAC; PIDs, UIDs and numbered sockets are shorter and stay. In the committed fixtures the number was replaced by one random 12-digit value, the same in every file, goldens included.

## Decisions

- Each set's Codex lock holder is captured with effort `low`. Codex 0.180.0 writes `effort` in `turn_context` only when a session sets one; a session on the model's default has none. `TestEveryCapturedRolloutParsesWithoutDrift` needs an effort, as the 0.172.0 capture had one.
- The second Claude session's `waiting-permission` was captured after one finished turn. In 2.1.353 the assistant record that raises a permission prompt is written only after the prompt is answered, with its original timestamp. A session's first turn therefore has no usage while its prompt is open, and the transcript parse test needs usage.

## Tests

- `go test -race` of `./internal/discovery/...`, `./internal/fixtures/...`, `./cmd/atcd/`, `./internal/daemon/delivery/` and `./internal/integration/`: all pass. The goldens were written with `-update`, read, and checked again without it.
- On macOS: the same packages, without `./internal/daemon/delivery/`, all pass on the new darwin sets.
- `make stress`: the 20 integration tests that reach `fixtureOn`, and `TestRedactionRules`, 20 times each under CPU load with `-race`.
- `golangci-lint` 2.15.0 and `make hygiene` (with the private denylist).

- Review fixes: `go test -race` of `./internal/fixtures/...`, `./internal/discovery/...` and `./internal/integration`; `-update` changed no golden beyond the path number. A search of all fixtures finds no epoch time in seconds or milliseconds from June 2026 on, and no ISO or `lstart` time in 2026 or 2027.

## Not done

The behaviour changes the captures show are left as follow-up tasks:

- Claude Code 2.1.353 writes the assistant `tool_use` record that raises a permission prompt only after the prompt is answered. Until then the transcript ends at the user record. Discovery takes the state from the registry, so it is still `awaiting_permission`, but a transcript-only fallback (`registry_invalid`) would not see the tool call.
- Claude Code 2.1.353 registry: `sessionSince` and `formerNames` (with the earlier `sessionId`) after a `/clear`, and the peer feature `stops_memory_move`. `formerNames` could link a session's IDs across a `/clear`.
- Claude Code 2.1.353 UI: the permission modes cycle through auto, manual, accept edits and bypass ("manual mode" is the old default). A new session can open a "Make auto mode your default permission mode?" dialog. The folder trust dialog selects "No, exit" by default.
- Codex 0.180.0: `-a untrusted` is gone (only `on-request` and `never`). New rollout records `world_state`, `thread_settings_applied` and `additional_tools`, which discovery ignores. `turn_context` no longer carries `collaboration_mode`, and carries `effort` only when one is set. The folder trust dialog offers "Back to Agent Command Center".
- Codex 0.180.0 on macOS starts a `codex-code-mode-host` child process of the TUI.
- The daemon cases stay synthetic: no shared daemon ran on the capture machine.
