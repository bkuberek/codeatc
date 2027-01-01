# X112 Streams and attach sockets end with the owner's session

Branch `fix/x112-stream-after-signout`. Specs: security.md ("Sign-in and sessions"), terminal.md ("Attach relay"), console-api.md (the event stream).

## Scope

A security review found that the owner's session was checked only when a stream or a WebSocket opened. After sign-out, or after the session's 12 hours, every new request was refused with `401 session_required`, yet a `GET /v1/events/stream` opened before kept delivering every new event, and a terminal attach opened before kept carrying keystrokes to the pane and its output back, indefinitely.

The console's owner gate now binds every streaming route that needs a session (the event stream, the work and pane streams, a terminal or machine-terminal attach) to that session. The request's context is canceled with `console.ErrSessionEnded` when:

- the owner signs out: `signOut` ends every hold of that token digest at once, after deleting the session;
- the session reaches `expires_at`: a timer, and the console's clock read again at every wake of the live feed (so a test that moves the clock and pokes the hub sees it);
- a check every `OwnerCacheFor` (through the owner cache, so against the store at least once a minute) finds the session gone, which is how a sign-out on another console reaches it. A store error ends nothing.

The event stream also checks the session before each read, so nothing is written after the end even before the watcher cancels. The attach bridge selects on the request's context: a session that ends closes the browser's socket with the new close code `4401` and atcd's with `1000`. The terminal page goes to `/sign-in` on `4401` instead of reconnecting.

## Decisions

- The close code is `4401` (`protocol.CloseSignedOut`), next to `4409` session ended and `4504` machine unreachable, as the review suggested. A context canceled for any other reason closes with `1001`.
- The binding lives in the console's owner gate (`handleOwner`), not in each module, so every streaming owner route gets it, including the modules' streams. Downloads are streaming routes too; their copy is not interrupted by the context, so the spec does not promise that one ends.

## Tests

- `TestTheEventStreamEndsWithItsSession` (sign-out and expiry) and `TestAnAttachEndsWhenTheOwnerSignsOut`: the review's failing tests, made stricter (the stream must close; the attach must close with `4401`, and atcd's socket with `1000`). Both failed on `origin/main` as the review quoted and pass now.
- `TestSigningOutLeavesAnotherSessionsStreamOpen`: another browser's stream keeps delivering.
- `TestTheTerminalPageGoesToSignInWhenTheOwnerSignsOut` (browser): the page's attach socket closes with `4401`, the page lands on `/sign-in`, and it asks the console nothing after the close; without the `terminal.js` change it fetched the session's detail first.
- `go test -race` of `internal/console`, `internal/console/terminal`, `internal/console/work` and `internal/protocol` on SQLite and Postgres; `node --test web/app/*.test.js`; the terminal browser tests; lint; hygiene; `make stress` for the new and changed tests.

## Not done

Nothing.

## Review fix

A review asked for three changes; each has a test that failed before the fix.

- **A stream that authenticates while its session signs out.** The sign-out found no hold to end, so the stream stayed open until its first recheck (up to about a minute, when the stream's own read had put the session back in the cache). `holdSession` now reads the session from the store, past the cache, right after it registers the hold, and ends the hold at once when the session is gone. Either the sign-out sees the hold, or the hold sees the sign-out. `TestAStreamOpenedWhileItsSessionSignsOutEndsAtOnce` signs out between authentication and the hold with a test hook (`WithAfterAuthenticate`).
- **atcd's socket and a browser that never answers the close.** The bridge closed the browser's socket first and waited up to 5 s for its close frame before it closed atcd's. It now closes both at once, and sets a flag when the end is decided so neither pump forwards another frame. `TestAnAttachClosesAtcdWhenTheBrowserNeverAnswersTheClose` uses a browser that never reads: atcd's socket closes well inside 5 s and no keystroke reaches it.
- **The watcher was untested.** `TestAnAttachEndsWhenTheOwnerSessionExpires` moves the store's clock past `expires_at` and pokes the hub (an attach never asks `SessionEnded`, so only the watcher can end it). `TestAStreamEndsWhenItsSessionIsGoneFromTheStore` deletes the row behind the console's back and ends the stream at a recheck whose interval the test injects (`WithRecheckEvery`), with no sleep.

security.md, "Sign-out", says a stream that authenticated during the sign-out ends at once too.
