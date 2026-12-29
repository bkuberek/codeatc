# X66 Deterministic plain-text scanner bound

Branch `test/x66-markdown-bound`. Spec: console-api.md ("Links in messages").

## Scope

Replace the wall-clock assertion for pathological plain-text link input with a count of scanner work. Keep the original 45,000-character bracket, text and backtick input, and compare it with a 180,000-character input of the same shape.

## Decisions

An optional `scanStep` hook counts main scanner iterations, bounded bracket and destination lookahead, and backtick scanning. The test verifies text preservation, at most 503 steps per input character, and growth between 3.9 and 4.1 times when input grows fourfold. Measured counts are 10,065,000 and 40,260,000. The hook avoids dependence on machine speed or scheduler load.

## Tests

- `node --test --test-concurrency=1 web/app/*.test.js`: 20 consecutive passes beside two CPU busy loops.
- `node --test web/app/*.test.js`: 20 consecutive passes beside the same two CPU busy loops; both loaders stopped afterward.
- Existing Chrome stable browser checks `TestMessageLinksOpenInANewTab` and `TestTheWorkSheetRendersMarkdown`: passed with `-race`, a temporary HOME, and Go 1.26.12.
- `mise x golangci-lint@2.15.0 -- make lint`: passed, zero issues.
- `git diff --check`: passed.
- Post-commit `make hygiene` is the final delivery check.

## Not done

No visual behavior changes or database changes.
