# X72 Self command refused before typing reported as unconfirmed

Branch `fix/x72-self-command-restart`. Specs: terminal.md ("Slash command input"), worker-protocol.md (pane relay `error` frame), coordinators.md ("Tools", `atc_command`; "Commands").

## Scope

A coordinator's queued `/compact` was often dropped with the notice that it "may have been typed, but its submission was not confirmed", and the owner was told to check the coordinator's input. When the owner checked, the input was always empty, and the same command asked for again seconds later went through. The incidents seemed to follow console restarts.

### Root cause

The console machine's journal for the four incidents shows the same error each time: atcd's `command_input` refusal ("the command input is not empty or its prompt is unrecognized"), wrapped by the console as `command_unconfirmed`. In every case the warning came 23 to 73 milliseconds after atcd opened the pane relay. Typing `/compact` takes at least 160 milliseconds, because its name is typed one character at a time 20 milliseconds apart, and any later refusal first waits 700 milliseconds and clears the input. So each refusal came from atcd's first check, before any keystroke: the coordinator's screen was not yet an empty, recognized prompt. Nothing was typed, so nothing could be left in the input.

atcd used `command_input` both for that refusal and for a refusal after typing began. The console could not tell them apart, so it treated every `command_input` on a command as possibly dispatched (terminal.md said so). The self-command path never retries an ambiguous outcome. It dropped the command and sent the false notice. A restart is not needed for this to happen, but it made the race more likely; the logs did not record which screen atcd saw.

The worker path (`--when-idle` commands typed by atcd's delivery) does not have this bug. It records intent only at the first typing call, so a refusal before typing is already retried.

## Decisions

- atcd says when a command was refused before its first keystroke. `typeInto` notes whether the typing callback ran. If it never ran, atcd answers with the new frame code `command_not_typed`, for any failure: an unready prompt, an unreadable screen, or a screen read error. A pane that is gone keeps `not_found`. The console maps `command_not_typed` to `409 busy`, which is retryable, and the self-command queue restores the row and tries again on the next tick. A refusal after typing began keeps `command_input`.
- The refusal message says what the screen showed without quoting the input: a running turn, an open history search, unsent input, or an unrecognized prompt. The next occurrence is then visible in the console log. `tmux.CommandPromptState` labels "unsent input" only from the framed composer, so a permission dialog's `❯ 1. Yes` is reported as unrecognized.
- `command_input` still surfaces as `409 command_unconfirmed`, because text may be in the input. The console now also marks it `ErrCommandNotSubmitted`, since atcd never sends Enter before that refusal. An older atcd sends `command_input` for both cases.
- After any ambiguous self-command outcome, the console reads the coordinator's styled screen through the pane hub (`terminal.CheckCommand`). It waits until the screen has not changed for a second, or at most five seconds. These outcomes follow:
  - After an outcome where Enter may have been sent, a running turn or an empty prompt counts as submitted.
  - If the command sits unsent in a recognized composer above an idle footer, with exactly its text, the console presses Enter once. On Codex, the complete popup layout must name the command. The command counts as submitted when the next screen shows a running turn or an empty prompt.
  - After `command_input`, an empty prompt means the command was never submitted. It is tried again.
  - In every other case, including other text, a cut-short command, an unrecognized screen, or an Enter that changed nothing, the coordinator and the owner get the notice as before.

  No key other than that one Enter is ever sent, and observed sessions are never checked. The match reuses the daemon's own exact comparison (`commandCompare`, `codexPopupConfirms`), so a dim placeholder never counts as text.
- A self command refused before typing is not retried forever. Past its hour, it is dropped with a notice that nothing was typed.
- The worker path is unchanged, as explained above.

## Tests

- `internal/tmux`: `TestCommandAwaitsEnterOnlyOnExactlyTheCommand` covers the exact command, a wrapped command and Codex's popup. Its negative cases are extra text, a cut-short command, another command, a popup for another command, a dim suggestion, a running turn, a scrolled composer, history search, a missing footer and an empty screen. `TestCommandScreenSubmittedAndPromptState` covers the state labels on real fixtures and checks that the input is never quoted.
- `internal/daemon/terminal`: the guarded-sender test now requires `command_not_typed` for dirty and unrecognized prompts, and forbids it after typing (the bare Codex prompt). The frame-code test covers `command_not_typed`, and `not_found` taking precedence. `TestACommandRefusedBeforeTypingLeavesARealPaneUntouched` runs a real tmux pane running `cat`, which echoes anything typed into it, and checks that the refusal is `command_not_typed`, names the unrecognized prompt, and leaves no keystroke in the pane.
- `internal/console/coordinators`: `TestSelfCommandAfterRestartSettlesFromItsScreen` reproduces the incident. A stored `/compact`, a module restart and an idle coordinator meet a fake atcd that refuses the first attempt. It covers nine cases: `command_not_typed`, retried; the old atcd's `command_input` with an empty prompt, retried; compaction running and an empty prompt after `command_submit`, both submitted; the command in the input, given one Enter; and the negatives: other text after `command_submit` or `command_input`, no Enter and one notice; an Enter that changes nothing, one Enter only and one notice; and a refusal past the hour, dropped with its notice. Against the previous console code, seven of the nine cases fail; only the two negatives with other text pass. The two retried cases fail with exactly the false "not confirmed" notice of the incidents.
- `go test -race` passed for `internal/tmux`, `internal/protocol`, `internal/daemon/terminal`, `internal/console/terminal`, `internal/console/coordinators`, `internal/daemon/delivery` and `cmd/atc` on SQLite, and for `internal/console/coordinators` on Postgres. `internal/integration` has no test on this path.
- `golangci-lint run` reported 0 issues on the changed packages.

## Not done

The screen atcd saw at the incidents was not logged, so the reason the prompt was not ready right after the coordinator turned idle is not known. The new refusal message records it from now on.
