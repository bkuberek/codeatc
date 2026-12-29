# X30 Inbox kept cards

Branch: `fix/x30-inbox-kept-cards`. Spec: console-api.md, inbox refresh.

## Scope

Keep inbox cards by message ID and rendered version across Dismiss, live read events and timer refreshes. Normalize unread state to the displayed new marker, omit elapsed age from the replacement signature, and ignore superseded refresh responses, including older-page requests.

## Decisions

The old signature in web/app/messages.js included raw unread state and relative age. A read acknowledgement changed the signature even when the retained new marker made the card look identical. Time passing also replaced unchanged cards. The existing browser identity assertion is unchanged.

## Tests

Node web tests passed. Lint passed with zero issues. Existing browser tests matching Inbox or Override passed with the race detector in Chrome on SQLite.

Started 20-run race stress gates with CPU loaders on SQLite and Postgres. SQLite encountered a Chrome startup timeout at override_test.go:173 before the identity assertion. Both runs were stopped after preserving partial logs; the full stress gate remains unverified. No pre-fix reproduction was run.

## Not done

Complete stress verification on both backends remains required. No browser tests or timeout limits were changed.
