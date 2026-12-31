# X137 Browser first load: a page whose files do not load

Branch `fix/x137-browser-first-load`. Specs: console-api.md ("Web UI", "A page whose files do not load").

## Scope

Browser tests sometimes found a page that never started: the UI page's document empty, `LabLive` stuck at `connecting`, and the first wait timing out after 30 seconds (a radar landscape test in CI, the terminal page in a local stress run, and the settings view after a reload in another branch's stress run).

A trace of the browser's events, taken under the stress gate on a busy machine, showed the cause. While the page loaded, Chrome failed ten of the page's queued script requests, `app.js` among them, with `net::ERR_NETWORK_CHANGED`. Chrome aborts in-flight requests when the machine's network changes, and on a machine where containers start and stop, links come and go. Without `app.js` the page never starts, and nothing tells the owner. The same thing happens on a phone that changes networks while the page loads. A first visit has no service worker yet to answer from its cache, and Chrome has no switch that makes it ignore network changes. So this is a product bug: no test helper caused it.

This task:

- Adds `web/app/boot.js`, the first script of the UI page and the terminal page, loaded ahead of their stylesheets. Until the page's `load` event, the first script or stylesheet of the console that fails to load reloads the page, at most twice in a row, counted in `sessionStorage`. After that the page shows "CodeATC could not load its files" with a Try again button, in the offline page's layout. A page that loads whole forgets the count.
- Adds a lasting diagnostic to the browser tests. `poll` keeps a trace of each tab's events (`pagetrace_test.go`): navigations, lifecycle, failed and pending requests, console errors, exceptions, dialogs and crashes. A wait that times out prints the trace and the browser's navigation history after the page's own state. Neither needs an answer from the page's renderer. `openTerminalPage` starts the trace before its first navigation; elsewhere `poll` starts it on the first wait.

The usage page (`/usage`) belongs to the usage module, which a console can serve without the UI module and so without `/ui/app/boot.js`. It is left as it is.

## Decisions

- Recover in the page, not in the tests. A retry in a test helper would hide a blank page that owners see too. The reload is bounded so that a console whose files truly fail does not reload forever, and the message replaces the page only after its `load` event, so no later script draws over it.
- Count only the console's own scripts and stylesheets. Images, preloads and other origins do not count, because the page starts without them.
- The trace reads only CDP events and the browser process's navigation history. The CI failure's own diagnostic, a `Runtime.evaluate`, timed out too, and the trace still reports in that case.

## Tests

- `node --test web/app/*.test.js`: 490 pass, among them `boot.test.js`, which covers the reload, the count, the 30-second window, the message, Try again, a whole load and storage being unavailable.
- New browser tests (`boot_test.go`) use CDP `Fetch` to fail `app.js`. `TestTheUIPageReloadsWhenAScriptFailsToLoad` fails it once, and the page reloads and starts. `TestTheUIPageSaysItCouldNotLoadAfterTwoReloads` fails it every time, on a desk and a phone (390 px), light and dark. The page requests it three times, then shows the message within the screen in the scheme's background, and Try again loads the page once the script loads. Without `boot.js` the first test fails as CI did (`live: connecting`, an empty DOM), and the new diagnostic names the failed script.
- Both pass on chrome-headless-shell and on Chrome stable.
- Stress gate, `scripts/stress.sh -n 40` on two CPUs beside two busy loops, with `-race`:
  - Before, on main: `TestRadarPhoneLandscape` failed 1 of 40 runs (1 of its 640 subtests, the first wait of a fresh page, with ten scripts failed by `net::ERR_NETWORK_CHANGED`), and `TestTheTerminalPageInABrowser` passed 40 of 40.
  - After: 240 of 240 runs passed, 40 each of the two tests above, both new tests, `TestBrowserWaitAcrossNavigation` and `TestTerminalLinks`, in 2812 s. A network change is rare, so 0 of 40 alone proves little. The `Fetch` tests make the failure happen every time and show the recovery.
- `go test -race ./internal/console/webui/ ./web/`, `golangci-lint run` (with and without the `browser` tag), and the whole browser package (746 s): all pass.

## Not done

- The CI failure's own `Runtime.evaluate` diagnostic also timed out, which a failed script alone does not explain. If that recurs, the new trace will show whether the renderer stopped answering.

## Review fixes

- The 30-second window counted from the first reload and restarted when it expired, so a network where each failing load takes over 15 s reloaded forever. Now the count is consecutive failed loads (two reloads, then the message), with the time of the last reload; it is forgotten only by a whole load, Try again, or ten minutes without a reload. `boot.test.js` has a case with failures 20 s apart on a fake clock.
- A stylesheet that fails after `app.js` has started: the message cannot be overwritten or appended over. `show()` runs at the `load` event and removes `#app`; `app.js` holds the removed node and draws into it, and nothing else appends to `<body>` without a user action (dialogs), which a page showing only the message cannot receive.
