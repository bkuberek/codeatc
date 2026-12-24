---
status: ready
priority: 2
labels: [tests]
---
# X1 Timing flakes in the test suite

## Scope

Two tests fail now and then under load: `TestTheDetachKeyEndsTheClientCleanly` (internal/tmux, with `-race -p 4`) and `TestTheSignInDelay` (internal/console, seen in CI). Make them wait on the event rather than on time.

## Steps

- [ ] Reproduce each with `-count=200` under load
- [ ] Wait on the condition, not a sleep or a duration bound
- [ ] 200 clean runs each
