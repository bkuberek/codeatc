# G46 Broadcast Send in the message box

Branch `feat/g46-broadcast-send-in-box`. Specs: console-api.md ("Broadcasts in the UI", "The radar", "Broadcast composer").

## Scope

The broadcast composer's Send is an icon button inside the message box at its bottom right corner, so it stays on screen while the owner types. The box grows with its text and Send stays in its corner. Recipients, attachments and the filter are unchanged. The dialog keeps Cancel in a row under the box.

## Decisions

- The accessible name and tooltip are "Send to <n> sessions" ("Send to 1 session"), from `sendState`; the confirmation's button keeps "Send to <n>".
- The box is 4 rows high and grows to 10 rows, then scrolls inside; manual resizing is off because the handle shares the corner with Send. The textarea's right padding keeps text clear of the button.
- Ctrl+Enter (Cmd+Enter) in the textarea asks for the confirmation, as the conversation composer does; it does nothing while Send is off.
- Added a paper-plane `send` icon to the UI's icon set.

## Tests

- `node --test web/app/*.test.js`: `sendState` label.
- `TestRadarBroadcastSendInBox` (browser): after twelve typed lines the button is inside the textarea's frame, on screen and not covered, the text is clear of it, the box has grown to 10 rows, the name and tooltip are right, Ctrl+Enter opens the confirmation and does nothing for an empty message; desk, phone and landscape, light and dark. It fails on the previous page (no accessible name on the button).
- The existing broadcast browser tests read the button's accessible name instead of its text.
- In real full screen, Chrome 159 (CI's stable) takes the first Escape to leave full screen, so the confirmation stayed open and the landscape-full cases failed after main moved on. The product is fine (a second Escape closes the dialog, as in any page); the test now presses Escape, waits for whichever of "dialog closed" or "full screen left" comes first, and presses again only if the dialog is still open. Checked on Chrome 159 and on the older headless shell.

## Not done

Nothing.
