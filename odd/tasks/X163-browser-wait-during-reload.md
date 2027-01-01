# X163 Browser wait during a reload

Branch `fix/x163-browser-wait-during-reload`. No spec changes: this is a test helper.

## Scope

A browser test failed on one CI shard: `TestTheProjectPageBySlugInABrowser/phone` waited on `document.body.textContent...` and failed at once with `TypeError: Cannot read properties of null (reading 'textContent')`. The page was not broken. The test calls `chromedp.Reload()` and then waits; `Reload` returns before the new document has a body, and the first evaluation of the wait ran against that loading document. The helper turned the exception into a failure instead of polling again.

The per-tab trace from X137 shows it: one `navigating reload` and one `navigated` of the same address, no failed or pending request, no second navigation. So the page's own files loaded, `boot.js` did not reload it, and no path was wrong. There is no product bug here.

This task changes `poll` in `internal/integration/browser/wait_test.go`: an exception thrown by a predicate while `document.readyState` is not `complete` is not yet a result, so the wait polls again until its deadline. The exception stays in the page's state, so a wait that times out prints it as `last`. In a loaded document an exception still fails at once with its message, as before.

## Tests

- `TestBrowserWaitWhileTheDocumentLoads`: a server holds back the body of a replacement document until the predicate has run against the empty one; the wait must finish once the body arrives. A missing element in a loaded document must still fail at once with its `TypeError`. The first part fails without the change, with the CI error, and passes with it.
- `TestBrowserWaitAcrossNavigation` and `TestNavigationContextError` still pass.
- Stress gate, `scripts/stress.sh -n 20` on two CPUs beside two busy loops, with `-race`, on Postgres: `TestBrowserWaitWhileTheDocumentLoads`, `TestBrowserWaitAcrossNavigation` and `TestTheProjectPageBySlugInABrowser` passed 60 of 60 runs.
- The whole browser package passed on chrome-headless-shell; the new and the project-page tests also pass on Playwright's full Chromium, the nearest to Chrome stable on the development machine. `golangci-lint` with the `browser` tag reports no issues.

## Decisions

- Decide "not yet" in the page, by `document.readyState`, not by matching the error text. A `TypeError` from a missing node is the same error whether the document is loading or the test is wrong, and only the document's state tells them apart. A script error in a loading document is delayed to the deadline, where the failure still prints it.
- Leave `chromedp.Reload()` in the project-page test: the helper must cope with a reload, and other tests reload the same way.

## Not done

- Other tests that call `chromedp.Reload()` and then wait are covered by the same change; none was rewritten.
