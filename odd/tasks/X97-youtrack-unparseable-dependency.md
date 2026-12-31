# X97 YouTrack unparseable dependency

Branch `fix/x97-youtrack-dependency`. Spec: work.md ("YouTrack").

## Problem

The YouTrack reader skipped any `depends on` target whose ID failed the issue pattern (for example `OTHER_TEAM-4` or `PLATFORMCORE-9`, a short name with an underscore or over ten characters). The target neither blocked nor failed the read, so an item waiting on an open issue showed `ready` and the coordinator could launch blocked work.

## Decision

Fail closed without failing the read: an unresolved `depends on` target with an unusable ID goes into `unresolved` (one line, at most 200 bytes, at most 10), and an item with anything `unresolved` is not ready. Resolved targets are still ignored, and parent links still need a usable ID. The item stays visible, with the ID shown as a note, which matches how task files treat what they cannot place.

## Tests

`internal/daemon/work/youtrack/unparseable_dependency_test.go`: the open case fails on origin/main and passes now; a resolved unusable target leaves the item ready. The tests are deterministic and touch no processes or timers; SQLite and Postgres do not apply, since only the reader changed.
