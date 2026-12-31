# X72 Self command refused before typing reported as unconfirmed

Branch `fix/x72-self-command-restart`. Specs: terminal.md ("Slash command input"), worker-protocol.md (pane relay frames, features), coordinators.md ("Tools", `atc_command`; "Commands").

## Scope

A coordinator's queued `/compact` was often dropped with the notice that it "may have been typed, but its submission was not confirmed", and the owner was told to check the coordinator's input. When the owner checked, the input was always empty, and the same command asked for again seconds later went through. The incidents seemed to follow console restarts.

### Root cause

The console machine's journal for the four incidents shows the same error each time: atcd's `command_input` refusal ("the command input is not empty or its prompt is unrecognized"), wrapped by the console as `command_unconfirmed`. In every case the warning came 23 to 73 milliseconds after atcd opened the pane relay. Typing `/compact` takes at least 160 milliseconds, because its name is typed one character at a time 20 milliseconds apart, and any later refusal first waits 700 milliseconds and clears the input. So each refusal came from atcd's first check, before any keystroke: the coordinator's screen was not yet an empty, recognized prompt. Nothing was typed, so nothing could be left in the input.

atcd used `command_input` both for that refusal and for a refusal after typing began. The console could not tell them apart, so it treated every `command_input` on a command as possibly dispatched (terminal.md said so). The self-command path never retries an ambiguous outcome. It dropped the command and sent the false notice. A restart is not needed for this to happen, but it made the race more likely; the logs did not record which screen atcd saw.

The worker path (`--when-idle` commands typed by atcd's delivery) does not have this bug, nor the ones the review below found. atcd types those itself, with no relay queue, and records intent only at the first typing call, so a refusal before typing is already retried and a typed one is reported. It is unchanged.

## Decisions

### How far an attempt got is a fact, carried end to end

- atcd says when a command typed nothing. `typeInto` notes whether the typing callback ran; if it never ran, the answer is the new frame code `command_not_typed`, for any failure: an unready prompt, an unreadable screen, a screen read error, or a failure of atcd's idle-stop guard (which used to answer `failed`). A pane that is gone keeps `not_found`. The refusal message says what the screen showed without quoting the input (`tmux.CommandPromptState`), so the next occurrence is visible in the console log.
- The console no longer infers anything from the screen about whether keys were typed. `terminal.Module.Type` returns a `terminal.CommandError` with the attempt's stage: *not typed* (the relay never took the request, `busy` for a full request queue, `command_not_typed`, `not_found`), *typed* with no Enter (`command_input`, `failed`, `invalid`), *Entered* without a confirmed submission (`command_submit`), or *unknown* (a lost answer after the write began, or one it does not know). An older atcd sends `command_input` and `failed` before typing too; taking them as typed only ever turns a retry into a notice.

### Self-command outcomes

- *Not typed*: tried again, at most three attempts in all, the first at the next idle tick, the second at least a minute after it, the third at least five minutes after that. Then the command is dropped, or at once when it is past its hour, with a notice that nothing was typed and nothing of it is in the input. The count lives in the console's memory, so no migration is needed; a console restart starts it again.
- Every other stage is never typed again, so atcd never types and clears a command with Ctrl-U in a loop. The previous change retried a `command_input` refusal with an empty prompt on every tick; that retry is removed.
- The coordinator's screen then decides, read through the pane hub of the command's own generation. The console decides only once what the screen says has stayed the same for a second (an empty prompt, a running turn above an empty input, exactly the command waiting for Enter, or something else); a screen that does not settle within five seconds settles nothing and gets the notice. A running turn's spinner redraws the screen without changing what it says, so compaction still settles.
  - An empty prompt or a running turn above an empty input counts as submitted only after atcd's own Enter (`command_submit`).
  - A running turn with the command, or any text, still in the input was not submitted: no Enter, and the notice.
  - *Typed* with the input empty again: the coordinator is told it was typed but not submitted, and that its input is empty. *Unknown* with the input empty: it may or may not have been submitted. Neither is retried, and the owner has nothing to do, so only the coordinator is told.
  - Anything else: the earlier notices to the coordinator and the owner, that the command may have been typed and may still be in the input.

### The Enter is checked by atcd, at the last moment

- Exactly the command, unsent, above an idle footer gets one guarded Enter: a new pane relay frame, `command_enter`, with the command and the generation. atcd carries it out in one step (`tmux.EnterCommand`): it captures the pane twice, 50 milliseconds apart, and presses Enter only if the relay's session is in that generation and both captures are the same and hold exactly the command above an idle footer. It then observes the screen read-only, as after a command's own Enter, and answers `ack`, `command_submit`, or `command_no_enter` when it sent no key.
- atcd names the new feature `command_enter`. A machine whose atcd does not name it gets no key at all; the coordinator and the owner get the notice. The console never sends a plain Enter for this again.
- The console's previous Enter was a plain key frame, decided on a screen read up to a second earlier, and queued behind other requests. The owner typing in between could have had their text submitted.

## Review fixes

A review of the first change asked for these, and each is above:

- MUST: a full request queue and a `failed` answer before typing were recorded as submitted when the prompt was empty. Both are now *not typed* and are retried.
- MUST: a `command_input` refusal with an empty prompt was typed and cleared again on every tick for an hour. It is now never retried.
- SHOULD: the guarded Enter, the settled-screen rule, and the running turn with the command still in its input.
- SHOULD: the specs. terminal.md said a command-input refusal is dropped, coordinators.md said ambiguous outcomes are never retyped while retrying one, and terminal.md said every refusal before typing uses `command_not_typed` while `not_found` takes precedence.

## Tests

- `internal/tmux`: `TestCommandAwaitsEnterOnlyOnExactlyTheCommand` and `TestCommandScreenSubmittedAndPromptState` as before. `TestCommandRunningEmptyOnlyWithAnEmptyComposer` reads real busy captures of Claude Code and Codex with an empty composer as submitted, and busy captures with a draft, history search, an idle prompt and a dialog as not. `TestCommandAwaitsEnterRefusesPermissionDialogs` pins six real permission dialogs. `TestEnterCommandSendsOneEnterOnlyOnASettledExactCommand` covers one Enter on a settled exact command, and none when the owner types between the two captures, on other text, an empty prompt, a running turn or a dialog.
- `internal/protocol`: `TestCommandEnterFrame` (encode, decode, validation, the known feature).
- `internal/daemon/terminal`: `TestTheGuardedEnterOnARealPane` runs a real tmux pane that draws a Claude Code composer and waits for a line: exactly the command gets the Enter and its compaction shows; the owner's text after the command, or another generation, gets no key. `TestARefusalBeforeTypingIsNotTyped` checks that a failed idle-stop guard answers `command_not_typed` for a command and `command_no_enter` for a guarded Enter, with no keystroke. The frame-code test covers `command_no_enter`. `TestACommandRefusedBeforeTypingLeavesARealPaneUntouched` stays.
- `internal/console/coordinators`: `TestSelfCommandAfterRestartSettlesFromItsScreen` drives a fake atcd through 19 cases over four ticks of a fake clock (now, again, a minute later, five minutes later): `command_not_typed` and a full queue are retried; three refusals give "refused it 3 times" and one past the hour "refused it once", never "may have been typed"; `command_input` and `failed` with an empty prompt, and `command_input` with compaction running, are not submitted and not retried; `command_submit` with compaction running or an empty prompt is submitted; the command left in the input gets one guarded Enter, with the generation, after `command_submit` and after `command_input`. The negatives: compaction running with the command still in the input, other text, a refused or unconfirmed guarded Enter, an atcd without `command_enter`, a screen that never settles, and a lost answer with an empty prompt each give one notice and no `session.command_sent`. No case sends any input but the command attempts and the guarded Enter.
- `go test -race` passed on SQLite for `internal/tmux`, `internal/protocol/...`, `internal/daemon/terminal`, `internal/daemon/delivery`, `internal/daemon`, `internal/console/terminal`, `internal/console/coordinators`, `internal/console` and `cmd/atc`, and on Postgres (in tmpfs) for `internal/console/...` and `internal/store/...`.
- `make stress` (20 runs in a row with `-race`, pinned to one CPU with a CPU loader) passed for every new and changed test that touches tmux, relays or timers.
- `golangci-lint run` and `make hygiene` passed.

## Not done

The screen atcd saw at the incidents was not logged, so the reason the prompt was not ready right after the coordinator turned idle is not known. The refusal message records it from now on.
