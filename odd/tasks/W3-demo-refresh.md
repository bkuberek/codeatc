# W3 Demo refresh

Branch `feat/demo-refresh`. Spec: [demo.md](../../docs/specs/demo.md).

## Scope

Show features added since v0.10 in the synthetic fleet and website recorder:
radio messages, reviewer links, a full runway, a paused project, context near
compaction, a nested helper, Work lanes and a stale review head, a queued launch,
and a notification destination.

## Decisions

Keep the existing Harbor reviewer launch and message delivery paths. Add regular
payment-worker notices so radio traffic remains available throughout recordings.
Use Quill's table ledger for Search and Publishing lanes. Advance a local Git
branch after recording its approved head, so the Work reader derives staleness
from real refs. Have the autonomous Quill coordinator queue a launch on the
full worker machine before pausing Quill. Coordinator requests obey ground stop; owner requests can
proceed despite it.

Configure a disabled webhook through the owner API to show notifications without
external delivery. Script an observed helper in a dedicated disposable tmux pane;
its parent link exercises the same upload path as discovered nested sessions.

## Tests

- `go test -race ./internal/demo/... -count=1`: passes, including real tmux
  startup and cleanup, coordinator queue policy, reviewer and parent links,
  bounded context fill, ledger parsing against real Git refs, and event-envelope
  validation before and after observed lane assignment.
- `go test -race ./...`: all packages pass except the known
  `TestInstallScriptShellcheck` environment failure: the isolated home does not
  trust the tool manager's configuration.
- `node --test web/app/*.test.js`: 286 tests pass.
- `ATC_BROWSER_TESTS=1 go test -tags browser ./internal/integration/browser/`:
  passes with Chromium and screenshots enabled.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: passes.
- `node --check scripts/demo-record/record.mjs`: passes.
- `make hygiene`: passes with the private denylist.
- The recorder produces 60 screenshots: ten scenes, desktop, retina, and phone,
  in light and dark themes, with the existing website media index. The README
  posters are refreshed from the Sessions scene.

## Not done

No migrations or external integrations are required. Generated website media stay
outside the repository; the recorder emits the existing media index contract.
