# X21 Wrapped command input and unconfirmed-command notices

Branch `fix/own-lane-compact`. Specs: terminal.md ("Slash-command input"), coordinators.md ("Commands"), messaging.md ("Delivery by provider"), data-model.md (event catalog).

## Scope

A coordinator queued `/compact` for itself with about 250 characters of instructions. The console typed it once the coordinator was idle, but never pressed Enter, left roughly the first 200 characters in the input, and the coordinator was never told. The text sat there until the owner submitted it by hand.

## Cause

Reproduced with Claude Code 2.1.353, signed in, in a disposable tmux server at the launcher's 200 columns, with a fresh empty session:

- Claude Code word-wraps a long input. The continuation row starts with a two-space indent, and the space at the break is dropped. With 242 characters of instructions the command takes two rows: the first ends `…(why, not how), open` and the second reads `  questions, …`.
- The input reader joined the rows as they were captured, giving `open  questions`, which never equals the command typed. The settle loop therefore refused it as a mismatch, without Enter, as X16 requires.
- Cleanup then sent a single Ctrl-U. In Claude Code, Ctrl-U removes only the last wrapped row, so the first 189 characters stayed in the input. That is the "cut near 200 characters" text the owner saw.
- The own-lane queue dropped the command and sent the coordinator a notice. A notice is a message, and a message cannot usefully reach a session whose input holds text. The tmux route would have typed the notice after the leftover text and pressed Enter, submitting both.

Typing itself was not truncated. 1000 characters, sent in 256-byte chunks, arrived whole at both 200 and 60 columns, and nothing was collapsed into a paste.

## Decisions

The reader keeps each input row. Each continuation row must start with the two-space indent, and the wrap drops the space at the break, so a row boundary stands for exactly one typed space. A command matches only when the rows, after their indent, match it character for character, and when the command has exactly one space at each break. A command with no space or more than one space at a break could be confused with another text and fails closed. So does a blank row with text after it, which is a line break no command has. A row without the indent, like one the terminal wrapped at its width, also fails closed, since the pane width is not known. Blank rows after the text are no input. One Enter, only after the confirmed text is seen twice, as in X16.

Claude Code shows a composer taller than its frame from its last rows, under a `↑ N more` rule. That composer is never read as input, and no prompt above it counts, so the command fails closed. The reader stops at such a rule while it scans up from the bottom.

Pre-Enter capture of a screen that cannot be read, other than a running turn or a history search, is retried until the existing two-second bound, sending nothing. A real test caught a fake mid-redraw with no lower rule. `capture-pane` reads tmux's grid, so synchronized output does not prevent this.

Cleanup removes the whole command. It first waits up to a second for the input to measure the same twice, since a mismatch can appear while the CLI is still drawing. Then it sends one Ctrl-U per key call, and each must make the input smaller within 500 milliseconds: fewer rows (scrolled-out rows included), or as many rows with fewer characters. Real Claude Code at 60 columns sometimes leaves an emptied row for the next Ctrl-U. Cleanup sends at most two keys per row and at most 256 keys. Running turns, search and unknown layouts are handled as before. A scrolled frame is recognized for cleanup only when it has the `↑ N more` upper rule, indented rows, and a plain lower rule above an idle footer.

Unconfirmed queued commands notify both the requester and the owner. `console.UnconfirmedCommandNotices` writes both notices. They say the command may have been typed and that its text, whole or cut short, may still be in the input. For another lane, the requester is told `atc screen <worker>`, then `atc answer <worker> -key Enter` for a whole command, or `atc command <worker> --clear` and ask again. A coordinator cannot read or clear its own input, so for its own lane the owner is told to open the terminal and press Enter or use Clear input. Notices name the command, the command ID and the session, never the instructions.

The tmux message route never types after unsent text. It captures the pane first. A recognized Claude Code or Codex input that holds text makes the message wait as for a busy session, retried every 3 seconds until it expires. Unknown layouts are typed into as before, and the socket and `codex queue` routes are unchanged. The coordinator approved this scope. Recognized input holding text includes an owner's draft, which a message used to join and submit.

The new fact `message.waiting` (`message_id`, `reason: input_not_empty`) makes the wait visible. `atcd` reports it once per message. The console sends the owner a notice. When a session sent the message to another session, it also notifies that sender. The message's state does not change, and neither the event nor the notices hold any text. No migration is needed: the stored reasons of `messages` are unchanged. A restarted `atcd` may report a waiting message again.

### Codex slash popup

A second report came from Codex 0.172.0. On an idle pane whose composer showed only the placeholder `Ask Codex to do anything`, `atc command <lane> /compact` was refused with `command_unconfirmed` and left nothing typed, and so did a later attempt after `--clear`. The styled capture `atcd` reads already treats that dim placeholder as empty. Captures from a throwaway Codex session located the failure after typing. When `/` is typed, Codex draws its command popup above the composer, with the highlighted row starting with `›` in inverse video, and drops the `← for agents · ? for shortcuts` footer that the reader used to find the end of the input. The metadata line was then read as input, the command never matched, and cleanup cleared it. The reader now ends the input at the metadata line when the popup is present, and popup rows are not input. In Codex, Enter runs the highlighted command, not the composer's text. A Codex command is therefore confirmed only in the complete layout: one highlighted popup row naming the command typed, the composer, and the metadata line. A bare `›` prompt, a popup without its highlight, a missing metadata line, or a frame caught mid-redraw is captured again until the bound, then refused and cleared.

### Review fixes

A Codex pre-review found three ways to fail open, each reproduced through exported functions and the fixtures above:

- A scrolled Claude Code composer is not readable, so `InputHasText` reported no text, and the tmux message route would have typed after it. A recognized scrolled composer with rows now counts as holding text.
- The comparison accepted rows joined character for character before checking for blank interior rows. A hard line break, a command missing the space at a break, or one with an extra space there could therefore read as exact and get Enter. The terminal-wrap shortcut is gone, and breaks follow the one-space rule above.
- A Codex frame without a readable popup skipped the highlight check, so a frame caught mid-redraw could get Enter. Only the complete layout confirms now.

The CLI helper of the older real-tmux tests drew long lines with the terminal's own wrap. It now word-wraps them under the two-space indent as the real CLIs do. The bare `›` case of the daemon's command-frame test now expects a refusal, and a new case confirms the Codex popup layout.

### Final review follow-up

- An owner's draft taller than the frame, with the cursor moved up, shows `↓ N more` on the lower rule, with or without `↑ N more` above. That frame was not recognized at all, so the message route would have typed into it. A recognized composer frame with either scroll rule above an idle footer now counts as holding text.
- The popup highlight check matched any escape sequence containing `7m`, such as `38;5;237m` or `27m` (inverse off). It now parses the SGR parameters with the same parser that reads dim placeholders, extracted as `commandSGR`.
- The owner was told of every waiting message, which floods an owner typing in a coordinator's terminal. `message.waiting` now carries `new_draft` for the first message to wait for an input, that is, with no other message to that session already waiting for it. The console tells the owner only then, and still tells each sender of its own message. Since the state lives in `atcd`'s pending messages, a restarted `atcd` may tell the owner once more.
- messaging.md now says the guard concerns Claude Code: Codex messages go through `codex queue`, never the tmux route.

## Tests

- Real Claude Code 2.1.353, through a temporary harness that called the production `SendCommand` and cleanup on the disposable server: the 242-character `/compact` at 200 columns was confirmed and submitted once ("Not enough messages to compact"). About 1000 characters at 60 columns was confirmed and submitted once. Cleanup emptied a two-row input, a 19-row input, and a scrolled `↑ 1 more` input. The harness, the tmux server and the scratch directory were removed.
- Three sanitized captures from that run are new fixtures. `TestRealWrappedClaudeComposer` replays them: the wrapped rows confirm; an unconfirmed wrapped command needs and gets two Ctrl-U; the scrolled composer fails closed and is cleared.
- A new real-tmux fake composer wraps like Claude Code: `❯` and a nonbreaking space, two-space continuation, word wrap dropping the break's spaces, an inverse cursor cell, row-wise Ctrl-U and an optional `↑ N more` frame. With it, `SendCommand` confirms 50, 250 and 1000 characters of instructions with quotes, a tilde, `é` and a double-width `界`, at 40 and 200 columns, with exactly one Enter. A swallowed character at both widths, and a scrolled frame, get no Enter and leave the input empty using Ctrl-U alone. On the v0.15.2 code every one of these fails except the single-row 50 characters at 200 columns.
- The X16 sequence tests now include the settle capture and the per-key progress captures.
- Delivery: a fake pane with an owner draft gets no keys over many retries and one `message.waiting`; the message goes in alone once the draft is gone. Against real tmux, a draft sitting in a terminal's line makes the route wait; after the owner submits the draft, the message arrives as its own line.
- Console: queued and own-lane failures notify the requester and the owner, including the `atc screen`, `atc answer -key Enter` and `atc command --clear` instructions; `message.waiting` notifies the owner and the sending coordinator without the body and leaves the message as it was; the catalog example and spec table include the event.

- Codex: fixtures from a real idle placeholder capture and a real `/` popup capture, and a `/compact` popup derived from the `/` popup capture. The placeholder reads as empty and is cleared without keys; `/compact` in the popup gets one Enter; a different highlighted command gets no Enter and is cleaned up. On the previous commit the popup case is refused with one Ctrl-U, as reported.

- Review regressions: a hard line break, a removed space at the break, and an extra one get no Enter; a Codex popup without its highlight, without its metadata line, or half-drawn gets no Enter; the scrolled fixture holds text and makes the tmux route wait without typing. Each fails on the previous commit except the indented line break and the missing highlight, which the previous code already refused.

- Final review follow-up: the scrolled fixture changed to `↓ 2 more`, alone and with `↑ 1 more`, holds text; popup rows styled `38;5;237` or `7;27` are not highlighted and get no Enter; of two messages waiting for one draft, exactly one marks `new_draft`, and a later draft marks it again; the console tells the owner once and each sender once. The `↓`, 237 and 27 cases fail on the previous commit.

## Not done

Codex was not driven here. With a temporary `CODEX_HOME` and no credentials it stops at sign-in, and no key was used. The Codex captures come from a session the coordinator started. Codex's `/compact` takes no instructions, so only very narrow panes wrap a Codex command; the row comparison applies to Codex's indented rows as well.

Codex confirmation is not proven live. The `/compact` popup fixture is derived from the real `/` capture; what Codex draws right above the popup is unknown. If a status line such as `1 background terminal running` sits directly above it, the popup is not recognized and the command fails closed. The highlight Codex gives `/new` is unverified, so if it differs, `/new` fails closed too. Both failures are safe: no Enter is sent.
