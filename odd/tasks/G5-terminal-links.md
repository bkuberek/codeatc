# G5 Clickable terminal links

Branch `feat/board-links`. Specs: terminal.md ("Attach relay"), console-api.md ("Web UI").

## Scope

Make printed web URLs and OSC 8 hyperlinks open from the terminal page on a desktop and phone, including read-only terminals.

## Decisions

Use xterm.js's public buffer and link-provider APIs for printed URLs, and its built-in OSC 8 provider for labeled hyperlinks. This needs no new vendored dependency. Both providers open only HTTP(S) destinations without credentials, in a new tab with `noopener,noreferrer`. Touch resolution passes through the same linkifier; releasing a tap or long press opens a link, while dragging retains scrolling.

## Tests

Node tests cover destination validation and wrapped URL coordinates beside a wide character. Browser tests cover desktop clicks, phone taps and held touches, plain and OSC 8 links, both themes, and control and read-only modes. The complete web Node suite passes.
