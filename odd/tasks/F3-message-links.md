---
status: landed
---
# F3 Links in messages

Branch `feat/message-links`. Specs: console-api.md ("Links in messages"), messaging.md, files.md ("Links").

## Scope

A URL in text that an agent or the owner wrote is a link that opens in a new tab (`target="_blank"`, `rel="noopener noreferrer"`, the whole URL in `title`, long URLs wrapping): a message's body in the inbox, threads and a session's messages, the quotes of the reply dialogs, an owner request's comment and escalation note, a launch approval's note and opening prompt. Only http and https, and bare `www.` hosts as https; `javascript:`, `data:`, `file:` and the rest stay text. Trailing `.,;:!?`, quotes and an unbalanced `)` are not part of the URL. Code spans and fenced blocks stay text, and F2's path links in code spans stay as they are.

## Decisions

- Message bodies are plain text, not markdown, so `markdown.js` gets `linkText`, which reads only links (`[text](url)`, `<url>`, bare URLs) and nothing else; the markdown reading of a request's detail gets the same bare `www.` rule.
- A link whose text is its own URL does not repeat its host after it; a `[text](url)` link keeps its host in muted type, as before.
- `browse.js` `pathText` is built on `linkText`, with the code-span hook for the path links.
- The terminal: xterm.js's web-links addon is not vendored (`web/vendor/xterm/dist` has fit and WebGL only), so it would be a new dependency. Skipped.

## Tests

- `web/app/markdown.test.js`: plain URLs, `www.`, trailing punctuation, parentheses, markdown and angle links, code spans and blocks, refused schemes, HTML-looking text, very long URLs, and the attributes `build` sets.
- `internal/integration/browser/links_test.go`: a message with links renders anchors with `target=_blank` and `rel="noopener noreferrer"`, in the light and dark themes, with nothing made from HTML-looking text and a long URL that wraps.
