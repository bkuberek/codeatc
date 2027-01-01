# X165 A queued command never typed at an idle prompt

Branch `fix/x165-when-idle-never-typed`. Specs: terminal.md ("Commands"), coordinators.md ("How the console applies this", "Commands when idle"), data-model.md ("Settings", "Events"), console-api.md ("Settings", "Web UI").

## Scope

A coordinator's `atc command --when-idle <worker> /compact` stayed queued for over 20 minutes on a Claude Code 2.1.353 worker whose pane was idle with an empty input, and so did the command that replaced it. `atcd`'s log showed each command refused once, with `the command input is not empty or its prompt is unrecognized: clear the input and try again (a turn is running)`, logged only when the error changes. The worker's transcript showed its last turn ending 0.3 seconds before the first try and nothing after it, and the replacement, queued 24 minutes later, was refused for the same reason on its first try: discovery saw the worker idle, while the pane check read the idle screen as a running turn, on every try.

Claude Code ends a turn with a finished line, a glyph, a past-tense verb and the turn's duration (`✻ Baked for 0s`). It picks the verb at random from a list its binary holds, and one of them is `Sautéed`. The pane check's pattern for the finished line took the verb's letters as ASCII only, so `✻ Sautéed for 40s` read as a live spinner, and the idle pane refused every command until the worker's next turn.

This change:

- reads the finished line with any letters, accents and combining marks included (`internal/tmux`);
- makes `atcd` report why a pending command waits, with a new event `session.command_waiting` (`command_id`, `reason`, and the worker's `state` with `not_at_prompt`), when the reason or the state changes: `not_at_prompt`, `no_pane`, or what the screen showed when the empty-input check refused (`turn_running`, `input_not_empty`, `history_search`, `prompt_unrecognized`);
- adds the console-wide runtime setting `command_wait_notice_minutes` (0 to 1440, 10 by default, 0 never), on the Settings page and in `PATCH /v1/settings`;
- makes the coordinators module tell the coordinator that queued a command, once, when the command has waited past that bound and not expired: the command, the worker, how long it waited, the last reason in words, and how long it stays queued. It never quotes the instructions.

## Decisions

- The coordinator settled the notice's design: one event from `atcd` per change of reason, a console-wide setting rather than a per-project one, 10 minutes by default, one notice per command from the console to the session that queued it.
- The reason and whether the coordinator was told live in the coordinators module's memory, beside each command's expiry, so a waiting command still costs the database no read until its notice is due, and no migration is needed. The cost: the notice goes at most once, so after a console restart a command whose bound had already passed is not told again, and a reason sent before the restart is unknown until `atcd` sends another; such a notice says the machine has not said why. The bound is read with the pending commands at start and again after a change of the setting.
- A refusal that is not about the pane (a failure to write the command's intent to `atcd`'s journal) reports no reason.
- An older console refuses `session.command_waiting` as an unknown event; the events beside it stand, so no feature flag gates it.
- After review: the notice goes only while the worker is live, a worker, and in the command's generation. A worker adopted into a standing role or as coordinator had its command dropped, and one that ended or ran `/clear` waits for nothing, so none of them tells the coordinator. The module keeps the command's entry for its expiry, rather than dropping it at once: the store drops a moved-on worker's row only when the expiry timer reads the table, and a row left behind would keep the live worker out of idle-worker notices.
- After review: the console refuses a `session.command_waiting` whose `state` is not `starting`, `working`, `waiting_for_input` or `idle`, or that carries a state with another reason, so no free text of a machine reaches a coordinator's notice. The notice writes the state in words (`waiting for input`).
- After review: `atcd` reports when the reason or the state changes, as it did; the specs now say so.
- After review: the Settings page refuses a notice field it cannot read as a number, or an empty one, with a message beside the field, instead of leaving it out of the save.
- After CI: `TestCommandWaitNoticeSettingInBrowser` failed 5 of 20 runs under load. The cause was the page, not only the test: the Settings refresh checked for an unsaved edit only when it started, so a refresh already reading when the owner began typing (the one a save asks for, or a live event's) redrew the panel and replaced the field, its draft and its message. The page now checks again when the reads come back and keeps itself as it is, as it already did for a refresh that starts during an edit. The test waits for the save's own draw, attributed by a counter on the page's body, before it types, and types with a key event on the focused field.

## Tests

Each fix has a test that fails on the base:

- `TestCommandPromptStateFinishedLineWithAnyLetters` (`internal/tmux`) reads a derived fixture, `claude-2.1.353-derived-idle-sauteed.ansi`, and forms of it with a combining accent, another accented verb, an ASCII verb and minutes, as an empty prompt, and an accented running spinner as a running turn. On the base, every accented form read as a running turn.
- `TestACommandIsTypedAtOnceUnderAnAccentedFinishedLine` and `TestAQueuedCommandIsTypedUnderAnAccentedFinishedLineInRealTmux` (`internal/daemon/delivery`) queue a command for an idle worker under that line, with a fake pane and with a fake agent in a disposable real tmux server: the command is typed on the first try, with no refusal and no reason reported. On the base's pattern the fake-pane test timed out, and the real-tmux one reports `turn_running`.
- `TestACommandSaysWhyItWaitsWhenTheReasonChanges` checks the reports: `not_at_prompt` with `working`, then `turn_running` once over several tries while discovery says idle and the screen shows a turn, and nothing more once the command is typed.
- `TestAWaitingCommandTellsItsCoordinatorWhyOnce` (`internal/console/coordinators`) checks no notice before the bound, one after it with the last reason and without the instructions, none for a command typed before the bound, and none with the setting at 0.
- The settings tests of `internal/store` and `internal/console` check the default, the bounds and the reset; `TestCommandWaitNoticeSettingInBrowser` checks the Settings page's field and its save, and the inline refusal of a field holding `-`, typed with a key event on the focused field once the draw the save asked for is done (`data-settings-render`). `TestCommandWaitDraftSurvivesARefreshInBrowser` holds the Settings page's read of a refresh, types `-` into the field and saves while it is in flight, then lets it go: the field, its focus, its draft and its message stay. On the base the refresh redrew the panel and dropped them.
- `TestAWaitNoticeNeedsItsWorkerLiveInItsGeneration` checks no notice for a worker adopted into a standing role, one that ended, and one in a new generation; each sent the notice before the fix. `TestAWaitNoticeIsNotRepeatedAfterARestart` restarts the module over a command past its bound and checks it tells nothing (it fails when the start no longer marks such a command told). `TestAWaitNoticeSkipsACoordinatorThatIsNotLive` checks an ended coordinator is told nothing and the command still expires.
- `TestCommandWaitingState` (`internal/protocol`) refuses a state that is free text, `ended`, or given with another reason; `TestWaitingWhySaysTheStateInWords` checks the words.
- The real-tmux test's setup now waits for the drawn frame, not the pane check: on the base pattern it fails at its assertion, with a `turn_running` report.

## Not done

Nothing of the task is left.
