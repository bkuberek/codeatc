---
status: queued
priority: 1
labels: [work-board]
---
# G3 Hide landed items past 7 days

Specs: work.md ("The Work page").

## Scope

Done items older than 7 days are hidden in every view by default (a ledger can hold hundreds), with "Show older" to reveal them. Items without a close time count from their last change.

## Steps

- [ ] Spec: the rule in all three views and the toggle
- [ ] List, columns and radar apply it; node tests
- [ ] Browser test
