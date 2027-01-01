# X138 Compose line restores queued lines in order; role form refuses every control character

Branch `fix/x138-web-nits`, on `fix/x105-pane-double-send` (X105). Specs: terminal.md ("Typing on a phone"), roles.md ("Data", "UI").

## Scope

Two nits that the X105 review found.

1. **Queued lines came back reversed.** When the socket dropped with two or more lines queued, each line was put in front of the compose line, so three lines sent in order came back as `C`, `B`, `A`, one per row. The restore rule is now `restoreLine` in `web/app/termcompose.js`: each line goes after the lines already restored and before anything the owner typed since.
2. **The role form refused only CR and LF in the name and the description.** The store refuses every control character (`unicode.IsControl`). The form now refuses the same set (U+0000 to U+001F and U+007F to U+009F) and says the field is one line.

## Tests

- `web/app/termcompose.test.js` (new) and `roles.test.js`: `roleBody` with tab, NUL, ESC, DEL, NEL and C1 controls fails on the X105 base.
- Browser: `TestTheTerminalComposeLineRestoresQueuedLinesInOrder` fails on the X105 base (the line reads `third\nsecond\nfirst`).

## Review fixes

- The compose line's kept text is cleared when a line is submitted and when the socket opens, so a stale kept text can no longer put a new draft ahead of a queued line (test in `termcompose.test.js`).
- The role form trims like Go's `strings.TrimSpace`, which also strips U+0085 (test in `roles.test.js`).
