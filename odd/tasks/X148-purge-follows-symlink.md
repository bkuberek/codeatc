# X148 Purge never follows a symbolic link out of the purged tree

Branch `fix/x148-purge-follows-symlink`. Specs: deployment.md ("Teardown").

## Scope

`teardown --purge` removes `atcd`'s `launch/`, `attachments/`, `uploads/` and `claude-limits/`, and the console's `attachments/` and `backups/`, with `setup.RemoveTree`. It opened the subtree root with `os.ReadDir`, which follows a symbolic link. So when one of those entries was a link to another directory, purge removed that directory's files, then the link. The spec says teardown removes the program's state "and nothing else". A link left in the state directory, by a recovery or a move to another disk say, cost the owner unrelated files.

`RemoveTree` now looks at each directory with `Lstat` before it reads it, and opens it relative to the directory above it through `os.Root`. It then checks that the opened directory is the one it looked at (`os.SameFile`):

- A subtree root that is a link, to a directory or to a file, or anything else that is not a directory, is kept and named (`kept <path>, which setup did not expect there`). Nothing it points to is read or removed.
- A link below the root is removed as the entry it is, as before. Its target stays.
- A directory swapped for a link while teardown runs fails the `SameFile` check and is kept. `os.Root` also refuses a link that leaves the directory it opened.

The parent of the subtree root is opened as it is, links included, so a state or data directory that the owner moved behind a link still purges.

Review clarified the teardown spec and `RemoveTree` comment: only the subtree root is kept when it is a link or another non-directory; links below it are unlinked with their targets untouched. The spec also records the existing behavior that mount points inside the tree are walked within the same depth limit. These wording changes leave executable code unchanged.

## Decisions

- A linked root is kept rather than unlinked. Purge cannot tell a stale link from a relocated subtree that holds the owner's data. Keeping and naming the link leaves that call to the owner, and matches how teardown treats anything it did not expect ("keeps, and names, anything deeper").
- A root that is a regular file used to fail the teardown with `not a directory`. It is now kept and named like a link, for the same reason.

## Tests

- `TestRemoveTreeKeepsALinkedRoot` covers a root linked to a directory and a root linked to a file. Both fail on main: the first loses the target's files, the second fails with `not a directory`. Both pass now.
- `TestReportNamesALinkedRootItKept` checks what teardown prints and that the target's file stays. It fails on main and passes now.
- `TestRemoveTreeUnlinksLinksBelowTheRoot` covers links to a directory, to a file and to nothing, at both depths. It passed on main and still passes; it guards the part of the old behaviour that was right.

The tests use temporary directories only. `go vet` passes for `GOOS=darwin`. `os.Root` uses the same no-follow `openat` calls on macOS as on Linux, but the tests were not run on macOS.

For the wording review, `go test -race ./internal/setup/` passes under a temporary home, and package lint and `make hygiene` pass. No tests or executable code changed, so no additional stress run is required.

## Not done

No test swaps a directory for a link mid-walk: no hook exists to do that deterministically, so the `SameFile` check is not covered by a test.
