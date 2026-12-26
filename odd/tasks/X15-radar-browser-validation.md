# X15 Radar verification in Chrome stable and headless shell

Branch `fix/radar-trusted-fullscreen`. Spec: [console-api.md](../../docs/specs/console-api.md#tests-of-the-ui). Implementation: [X14](X14-trusted-radar-fullscreen.md).

## Scope

Verify trusted phone-landscape full-screen activation with the Chrome stable distribution used by CI and with the existing headless shell. CI uses `browser-actions/setup-chrome@v2` and passes its browser path through `ATC_BROWSER_PATH`.

## Decisions

Install Chrome stable into a disposable directory using `npx @puppeteer/browsers install chrome@stable`. Keep the existing cached headless shell. Run Go tests with a disposable HOME, explicit module and build caches, `ATC_BROWSER_TESTS=1`, and an explicit browser path. Pin both repeated suites and a concurrent CPU-bound loader to CPU 0. Repeat the complete landscape test matrix. Retain native Fullscreen API assertions on both distributions.

## Tests

The complete 16-variant landscape matrix passed once in Chrome for Testing stable 159.0.8154.112 and once in headless shell 156.0.8078.4, including the additional focused-button Enter activation. A separate stable run saved all 64 requested layout screenshots.

A temporary Go test overlay suppressed the first Full screen click on both Sessions and Work. In both browsers the helper reported the missed first activation, retried once, and passed the native-element assertion. A second temporary overlay suppressed every click; the helper failed as expected after exactly two input attempts, confirming the retry bound. These overlays are excluded from the commit.

An instrumented original-click overlay ran the reported 1040×480 light/native case 50 times in Chrome stable on CPU 0 with the loader and both fixed-test stress suites running concurrently. All 50 passed, so no missed-input trace was captured. The historical relayout explanation remains inferred. A separate controlled overlay moved the button 150 CSS px after the first mouse press in Chrome stable: the original path failed with the expected `.radar-max` timeout, and its trace shows a trusted press on the button followed by a trusted release and click off it. The fixed path remeasured, clicked at the shifted centre on its one retry, and passed both Sessions and Work native-element assertions. These diagnostic overlays are excluded from the commit.

The complete changed matrix runs with `taskset -c 0 go test -tags browser ./internal/integration/browser/ -run '^TestRadarPhoneLandscape$' -count=50 -timeout=4h -v`, using the real Go 1.26.12 executable and the isolated environment above. Chrome stable and headless shell each completed all 50 full matrices (800 variant subtests per browser) with exit code 0, no failures, and no activation retries. Each repetition also includes focused-button Enter activation. The aggregate runner limit does not extend individual readiness waits. The CPU loader, downloaded Chrome installation, isolated HOME directories, and diagnostic overlays were removed after verification; logs and screenshots remain as review artifacts.

`node --test web/app/*.test.js` passed all 296 tests. `mise x golangci-lint@2.15.0 -- make lint` passed with zero issues. Browser-tag lint restricted to changes since `HEAD` also passed with zero issues. Staged `make hygiene` passed the generic rules; no private denylist was configured.

## Not done

The optional browsed-HTML reader change is excluded; this verification covers radar activation only.
