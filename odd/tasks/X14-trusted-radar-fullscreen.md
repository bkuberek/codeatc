# X14 Trusted radar full-screen activation

Branch `fix/radar-trusted-fullscreen`. Spec: [console-api.md](../../docs/specs/console-api.md#tests-of-the-ui).

## Scope

Stabilize the phone-landscape browser test without changing radar behavior or weakening native and fallback full-screen assertions. Replace its unconditional coordinate click with a stable, hit-tested trusted input sequence. Leave the earlier artifact-reader change out of this task.

## Decisions

The previous readiness predicate checks for an option and loaded fonts. It does not wait for the radar’s scheduled animation-frame resize or ResizeObserver layout. A coordinate click measures a position before sending separate mouse press and release commands; an intervening layout can leave that point over another element instead of the button. A temporary controlled-layout overlay demonstrates this mechanism: the trusted press hits the button, a shift moves it before release, and the trusted release and click hit elsewhere; the original path then times out waiting for `.radar-max`. The fixed path remeasures the moved button and enters native full screen on its one retry. This reproduces the reported failure condition without establishing the exact event sequence of the historical CI failure. The earlier attempt’s synthetic DOM click bypassed hit testing and did not establish native full screen in CI’s Chrome stable.

Require the same button and bounding box through two consecutive animation-frame comparisons (three samples), with a positive size and a centre whose `elementFromPoint` target belongs to the button, including its SVG descendants. Send a trusted DevTools mouse press and release at that measured centre. If entry has not started within a one-second condition wait, repeat the entire measurement and input once. Moving the frame directly beneath the document body already counts as entry starting because `lift()` runs before the Fullscreen API promise settles. This prevents a slow successful transition from being toggled off by a retry. A rejected native request must still fail the existing native-element assertion.

One existing native Work variant additionally focuses the full-screen button and sends trusted Enter, then checks the actual full-screen element and exits. All existing mouse, native, fallback, geometry, drawer, safe-area, and theme coverage remains.

## Tests

Validation commands and results are recorded in [X15](X15-radar-browser-validation.md).

## Not done

No production code changes. The historical failing mouse event timeline was not retained, so relayout is a source-supported explanation rather than a captured CI trace.
