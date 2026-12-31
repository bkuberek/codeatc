# X136 Live feed backoff and jitter

Branch `fix/x136-live-feed-backoff`, on top of the X106 branch (`fix/x106-inbox-and-live-feed`), whose reconnect code it changes. Specs: console-api.md ("Web UI": what the views read).

## Scope

Follow-ups from the X106 review of `web/app/live.js`.

1. **No jitter.** After a console restart every open tab's stream closes at once, so the tabs asked for the session in lockstep. The wait now carries 20 % of jitter either way.
2. **No backoff when the stream keeps closing.** When `GET /v1/session` answered but the event stream closed again (for example a proxy that refuses SSE), every answer reset the wait to 5 seconds, so the feed reopened every 5 seconds without end. The wait is now one value for both loops: 5 seconds, doubling to 60, and reset only when a stream opens.
3. **A test for a check that fails after a view reopened the stream.** It had none.

## Decisions

- The reset happens on `onopen`, not on a successful session check, because the check says nothing about whether the stream works.
- The jitter is 20 % either way (a wait of 5 seconds is 4 to 6), and it applies to every wait, the first included.

## Tests

- `node --test web/app/live.test.js`: the stream-keeps-closing test and the jitter test fail on the X106 branch and pass with the change. The test for a check failing after a reopen passes on both, since it covers a branch that already existed; it fails when that branch is removed.
- `node --test web/app/*.test.js`: all pass.

## Not done

Nothing. The change is logic that fake timers drive, so no browser test was added and the stress gate does not apply.
