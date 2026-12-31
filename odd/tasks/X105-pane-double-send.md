# X105 Pane view double send, compose line while reconnecting, byte limits in the browser

Branch `fix/x105-pane-double-send`. Specs: terminal.md ("Pane view", "Typing on a phone"), schedules.md ("UI"), roles.md ("UI").

## Scope

Four bugs found by a hunt through the web UI. Each one first became a test that fails on `main`.

1. **The pane view typed the same text twice on a double Enter.** The input route presses Enter 700 ms after the text, so every text send is out for at least 700 ms. During that time nothing marked a send as under way, and a second Enter or a double tap on Send typed the text a second time, as a second prompt. Now, while a text send is out, Send is off and another submit does nothing. The key bar stays repeatable.
2. **The pane view cleared the typed text when nothing was sent.** An observed session without the confirmation ticked, and a failed send, both ended in the submit's `.then`, which cleared the field. `UI.run` resolves `null` on failure, and also on a `204`, so its answer cannot tell the two apart. The pane view now handles the call itself. It clears the field only when the console took the text, and only if the owner has not typed more meanwhile. A refused send or a failed send keeps the text, and a toast says why.
3. **The terminal page's compose line dropped a line while the socket reconnected.** `submitCompose` cleared the line before it checked the socket, and `send` drops bytes silently when no socket is open. If the socket came back within 700 ms, the Enter went out without its text and submitted whatever the program held. Now Send and Enter keep the line and show a toast while the page is not attached. A line whose turn comes after a drop goes back into the compose line. An Enter goes only on the socket its text went on. The note is a toast because a phone (up to 520 px) hides the top bar's status.
4. **The browser accepted values the console refuses.** The role dialog counted the description and the instructions in UTF-16 units, and the name not at all. The store counts all three in UTF-8 bytes. The schedule form allowed a send-if-running prompt of up to 64 KiB, but the console splits such a prompt into at most 8 messages. A part is cut after a newline in its second half, so the number of parts depends on where the lines fall: 60,000 bytes of 5,000-byte lines take 12 parts. The form now runs the console's split (`promptPartCount`, ported from `promptParts` in `internal/console/schedules/action.go`). The role dialog now counts bytes. A UTF-8 byte cap alone would not have fixed the prompt.

The hunt's leak in the pane view (a stream opened after the view is left) belongs to another task and is not changed here.

## Decisions

- **The compose line refuses to send while the socket is down instead of queueing the line until `onopen`.** A line held back and typed seconds later, maybe after the owner has typed something else, is a surprise. A refusal that keeps the line is not.
- **The note on the terminal page is a toast, not the top bar's status**, because a phone hides that status and the compose line exists only on touch screens. The toast covers the compose line for its 8 seconds. That is the toasts' existing placement, and this task leaves it as it is.
- **The schedule form ports the console's split instead of capping bytes at `8 × (8192 − 14)`.** The cap suggested by the hunt still accepts prompts with lines that the console refuses.

## Tests

- `node --test web/app/*.test.js`: 492 pass. New tests are in `pane.test.js` (double submit, refused send, failed send, text typed while out, repeatable keys), `roles.test.js` (byte limits) and `schedules.test.js` (part counts that match `promptParts` on the same texts, checked with a throwaway Go test, and the refusal for coordinator and resume). The first four pane tests and the three new limit tests fail on `main`.
- Browser tests, new: `TestThePaneViewSendsALineOnce` (desk and phone) and `TestTheTerminalComposeLineKeepsALineWhileReconnecting` (phone, light and dark; the compose line exists only on touch screens). Both fail on `main`. The first holds the input requests in the page and settles them. The second drops the attach socket by firing its `onclose` with 1006 and blocks reconnects until it lets one through.
- Browser tests of the areas touched, at desk and phone sizes, with `-race`, all pass: `TestTheTerminal*`, `TestTerminalLinks`, `TestThePaneView*`, `TestTheRolesPanelInABrowser`, `TestLaunchEffortAndCoordinatorDirectoryInBrowser`.
- Stress gate: `scripts/stress.sh -tags browser -run '^(TestTheTerminalComposeLineKeepsALineWhileReconnecting|TestThePaneViewSendsALineOnce)$' ./internal/integration/browser`. It ran 20 times each with `-race` on two CPUs beside two busy loops, 40 runs in 265 s, all passing. One earlier run had one failure in 40: the terminal page's document was empty on its first load, before any of this test's actions. It did not come back in 40 further runs of that test alone or in the final 40. The first wait now reports the page's errors and HTML if it happens again.
- `go test -race ./web/ ./internal/console/webui/`, golangci-lint with the browser tag, and `make hygiene` all pass.

## Not done

- No check in Chrome stable on this machine, because it has no Chrome stable. CI runs the browser tests in it.
