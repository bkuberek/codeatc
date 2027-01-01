# X164 The radar's landscape test hangs on its way to the Work page

Branch `fix/x164-radar-landscape-hang`. Specs: console-api.md ("Tests of the UI").

## Scope

`TestRadarPhoneLandscape` failed on CI three times on 2027-01-01 (variants 915×412 dark and 844×390 light, both with the native full screen, `fallback-false`). It always failed at the same wait: after the Sessions radar had left full screen, the test opened the Work page, and `document.querySelector('[data-mode=radar]')` never came. The wait's own diagnostic could not read the page either: the page had stopped answering the DevTools protocol, while the browser still answered.

### Finding the cause

The hang did not show locally. About 1,900 runs passed under load: on macOS with the headless shell and with Chrome stable, and in a Linux container (Chrome for Testing 160, two CPUs with busy loops, SQLite and Postgres, a `-race` test binary, arm64 and emulated x86-64). A temporary branch ran the test's `fallback-false` variants 20 times per CI job instead. There 10 of 18 jobs hung at least once, 22 hangs in all (about 0.8% of the variants), always at the same wait.

The diagnostics told the cause in three steps:

1. The page did not pause in the Debugger (below): no JavaScript was running. Every process of the browser used 0% of a CPU. So the page's thread was waiting for something, not looping.
2. Its tab sent no event after a layout on the Work route (the last one was `DOM.scrollableFlagUpdated`), so the thread stopped there.
3. A Chrome trace (the browser's `Tracing` domain, recorded through the test) showed the renderer's main thread blocked in `cc::LayerTreeHost::WaitForCommitCompletion`. It got there either from a hover update (`EventHandler::hoverTimerFired`, a hit test, then pre-paint) or from a layout that set the root's scroll offset to `[0 72]` (`ScrollableArea::SetScrollOffset`, then `PaintLayerScrollableArea::UpdateScrollOffset`). Meanwhile the compositor thread, still receiving begin frames, reported a pending tree and `waiting on main` on every frame. Main waited on the compositor and the compositor on main: a deadlock inside Chrome.

72 px is the scroll of an immersive radar: a frame of 500 px or less on its side scrolls the page to bring the frame to the window's top (console-api.md, "Size and full screen"). Only the three immersive sizes ever hung; 1280×590, which is not immersive, never did. Chrome puts back the scroll position from before full screen at the page's next layout after leaving it. The test restored the emulated viewport and opened the Work page at once, so that deferred layout, with its scroll change, ran in the middle of the Work page's first layout, with a commit in flight.

### The change

- The test waits for the page to settle after leaving full screen (`settleAfterFullscreen`): the window back at the frame's size, out of full screen, and the scroll position unchanged over two animation frames. Only then does it open the Work page. With this wait, the same 20-times loop ran on CI with no hang (see Tests).
- A wait whose page no longer answers now says where the page's thread is. The page trace turns the page's Debugger on when it starts. The wait's diagnostic pauses the page (`Debugger.pause` interrupts running JavaScript), prints the stack with each frame's script, line and column and the innermost frames' local values, then resumes the page. When the page does not pause, the diagnostic says that no JavaScript runs there and adds the CPU share each browser process used over one second. So the next hang of this kind names its function, or says it is not a script, from the first CI failure.

## Decisions

- Fix the test, not the app. The deadlock is Chrome's, between its renderer's main and compositor threads. It comes from the scroll restore of a full screen exit running inside a new page's layout, after the test changed the emulated viewport. A phone's own exit from full screen gives that layout a frame of its own. The app's immersive scroll is what the spec asks for, so nothing in the app changes.
- Wait on what the page shows (its size and scroll position holding over frames), not on a delay, and in a helper with the reason.
- Turn the Debugger on without waiting for its reply. `Debugger.enable` needs the page's thread, so a page that already hangs must not hold the trace, or the wait that starts it. The Debugger's own events, such as the script every evaluation makes, do not count as the page's activity in the trace's "last event".
- A test's wait can be given a shorter guard through its context (`withPollGuard`). A package variable would race with tests that run in parallel.
- The Chrome trace dump and the 20-times loop stayed on the temporary branch, which is deleted. The trace adds a lot of output and work to every page. The pause stack and the process CPU cover the first question any hang raises.

## Tests

- `TestBrowserWaitReportsAStuckPage` (new): a page that spins in a named function fails a wait with that function, its script and line, and its local values. A page held in a synchronous request fails with "no JavaScript to pause" and the processes' CPU. Both pages answer again afterwards. On the base, the same test (with the base's 30 s guard) fails: the diagnostic has no "page thread paused in:".
- CI, the temporary branch, `TestRadarPhoneLandscape`'s `fallback-false` variants 20 times per job on SQLite and Postgres: 22 hangs in 18 jobs (2,880 variants) before the change. With it, no hang in 10 jobs (1,600 variants). At the earlier rate, about twelve were expected.
- Stress gate, in a Linux container (Chrome for Testing 160) on two CPUs beside two busy loops, with a `-race` test binary, on Postgres: `TestRadarPhoneLandscape`, `TestBrowserWaitReportsAStuckPage`, `TestBrowserWaitAcrossNavigation`, `TestBrowserWaitWhileTheDocumentLoads` and `TestNavigationContextError` passed 20 of 20 runs each.
- The whole browser package passed in the same container, on SQLite and on Postgres, since every browser wait goes through the changed helper. `TestTheRadarDrawsAThousandBlips` keeps its timings with the Debugger on (budget ratios 0.29 to 0.52, against 0.29 to 0.40 before, on a loaded machine). `golangci-lint` with the `browser` tag reports no issues.

## Not done

- No report to Chrome yet: the trace shows where each thread waits, but not why the commit never completes.
