# P7 Configurable worktree roots

Branch `fix/worktree-root`. Specs: terminal.md (Worktrees), files.md (Roots), data-model.md, console-api.md, worker-protocol.md, coordinators.md and work.md.

## Scope

Add a console default and a nullable machine override for worktree placement, with owner controls in Settings and on the machine page. Resolve the root centrally and send it to the daemon for disk sampling and usage attribution. Launch replies expose the actual worktree path to the CLI and MCP.

## Decisions

The default remains `~/development/.worktrees`. Clean absolute paths and home-relative paths are accepted. New launches use the effective setting; existing lanes keep their paths. After a root change, the current project's root and individual persisted old lane paths are allowed. Old project roots and unrecorded siblings grant no access. Files checks both its path resolver and direct Git-metadata worktree requests; coordinator extra directories are checked after symlink resolution on the daemon.

Migration 0045 adds the machine override on SQLite and Postgres. Historical migration fixtures temporarily add the new column while the current store seeds their old schema, then remove it before migration.

## Tests

- Focused Go race checks passed on SQLite and Postgres for settings, owner API, configured launch paths and persisted old lane access. Historical migration fixtures passed on SQLite.
- Twenty repetitions under two CPU loaders with -race passed for owner settings, launch scope, extra-directory symlinks, Files metadata filtering and matching, and desired-state propagation. macOS uses all CPUs because taskset is unavailable.
- The Chrome test saves and resets a machine override and saves the console default. Field edits are atomic browser actions so live refreshes cannot invalidate a retained protocol node.
- node --test --test-concurrency=1 web/app/*.test.js passed all 404 tests. A concurrent repeat under heavy load failed an unchanged markdown duration assertion.
- Lint passed with zero issues using a larger tool runtime budget. make hygiene passed with the private denylist after the commit.
- Full package checks were run on both backends, but are not all green: Files relay counts, process/browser checks and package runtime limits produced failures. Detailed results accompany the review report. No individual wait or sleep was lengthened.
- The existing coordinator scope regression test passed after restoring the rejected directory in its refusal message.
