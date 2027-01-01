# X145 Trust guard paths

Branch `fix/x145-trust-guard-paths`. Specs: terminal.md ("First-run dialogs").

## Scope

The guard that lets `atcd` answer Claude Code's trust dialog for a launch's own worktree or checkout took every blank out of the dialog's rows and of the launch's path before comparing them. Two different directories, `/home/user/development/example/project a` and `/home/user/development/example/projecta`, compared equal, so a dialog naming one passed for a launch in the other. A security review found and proved this.

The guard now has two checks, and the dialog must pass both:

1. **The rows read as the path, blank for blank.** `tmux.FirstRun` keeps the path rows as they are, without the box border and the blanks at each row's edge. A blank inside a row is part of the path. A narrow pane breaks a path at any character and loses the blanks at the break, so each break reads as nothing or as one blank (`FirstRun.Names`). A repository dialog is split at its one row that starts "Opened from". With no such row, or more than one, the paths are unknown.
2. **No other directory reads as the rows.** A break, and the end of the last row, can hide any run of blanks, so the rows alone cannot tell `projecta` from `project a` when the break falls there. `onlyDirectory` in `internal/daemon/terminal/claudetrust.go` walks from the root. It lists each directory on the way and follows every entry whose name matches the next element. A match allows any run of blanks where the rows break, and compares names case-folded in full and with Unicode compatibility decomposition. At least one directory must match, and each one that matches must be the launch's own directory by identity (`os.SameFile`). A directory it cannot list, or more than 16 matches at one element, is a doubt, and on a doubt the guard refuses and reports `outside_project`.

The existing equivalence through symbolic links is kept: each path still counts as given and with its links resolved.

## Decisions

- **The filesystem settles what the screen cannot.** A screen capture cannot show where a wrapped row lost a blank, so no reading of the rows alone is safe. Claude Code shows its own working directory, which exists. If every directory that could show as these rows is the launch's own, then the dialog names it.
- **Fold more than any one filesystem does.** The guard cannot cheaply tell whether a directory's filesystem ignores case or normalization (APFS does), so it folds on every machine. It folds case in full, as APFS does (`ß` is `ss`, U+017F is `s`, U+212A is `k`), with NFKD decomposition, and drops invisible format characters. Folding too much can only add refusals: a launch whose own directory has a sibling that differs only by case is left to the owner, even on Linux. This mirrors the folding X115 adds to `protocol.FoldCase`, which is not on `main` yet. `foldSpelling` is local to the guard and goes further, with compatibility decomposition and blanks.
- **The walk stays cheap on large directories.** The guard runs on every capture of the watch, every 250 ms, and lists each directory on the path, `/tmp` among them. Folding every name in full made one check take about 650 ms under `-race` with a 20,000-entry `/tmp`. That is longer than the poll, and `TestAClaudeLaunchReportsATrustDialogThatStays` failed under the stress gate. An all-ASCII name now folds to lower case, with each blank a space, which is what the full fold makes of it (`TestFoldASCIIIsTheFullFold`), and directories are read unsorted. One check takes about 35 ms.
- **`golang.org/x/text` becomes a direct dependency** (`cases`, `unicode/norm`). It was already in the module graph as an indirect one, and X115 makes the same change.
- `TestReadFirstRunTrustIgnoresBlanks` pinned the old behavior. It is replaced by `TestReadFirstRunTrustKeepsBlanks`, and the spec sentence that said "a path that differs only by a blank matches" is rewritten.

## Tests

- New: `TestReadFirstRunTrustKeepsBlanks` and `TestReadFirstRunTrustOpenedFromIsOneRow` (`internal/tmux`). In `internal/daemon/terminal`: the review's proof `TestQ9TrustMustNotCollapseDistinctPaths`, plus `TestTrustTellsPathsThatDifferByABlankApart`, `TestTrustRefusesRowsThatTwoDirectoriesReadAs`, `TestTrustRefusesRowsAFoldedSpellingReadsAs` (case, long s, Kelvin sign, sharp s, decomposed accent, blanks at a break and at the end), `TestTrustRefusesARepositoryDialogTwoCheckoutsReadAs`, `TestTrustRefusesWhatItCannotList` and `TestFoldASCIIIsTheFullFold`. `TestNamesOwnDirectory` now uses real directories, because the guard reads them.
- On `origin/main` every new guard and parser test fails (`TestFoldASCIIIsTheFullFold` checks a helper this change adds). For the parser, the check was a copy of the test without the new `PathRows` API.
- `go test -race` of `internal/tmux`, `internal/daemon/terminal` and `internal/protocol`, and of `internal/discovery` and `internal/compat`, which read first-run dialogs: pass. No package touches the store.
- `scripts/stress.sh` over the trust and Claude launch dialog tests (`internal/daemon/terminal`, 260 runs) and the first-run parser tests (`internal/tmux`, 140 runs): 20 runs each under load with `-race`, all pass. Before the fast path, `TestAClaudeLaunchReportsATrustDialogThatStays` failed 3 of 20; it passes 20 of 20 on `origin/main`.
- `golangci-lint run` and `make hygiene`: pass.

## Review fixes

The review (CHANGES: 1 SHOULD, 2 NIT) asked for three changes:

- **The walk is bounded in entries and time.** It read each directory on the path whole (`Readdirnames(-1)`) on every 250 ms capture, with no cap and no context. `eachName` now reads 1,024 entries at a time and holds no more than one batch. It checks the watch's context between batches, so a stopped launch does not wait for a listing. A directory on the way with more than 100,000 entries (`entryLimit`) is a doubt, refused as `outside_project`. terminal.md says so. Tests: `TestTrustRefusesADirectoryPastTheEntryLimit` (at the limit it reads, one past it refuses, across a batch boundary) and `TestTrustWalkStopsOnCancel`.
- **The entry-limit test no longer depends on the machine's `/tmp`.** `onlyDirectory` takes the limit per directory (`func(dir) int`); production passes `defaultEntryLimit`, `entryLimit` for every directory on the walk, so the rule is unchanged. The test caps only its own `big/` directory (`onlyIn`), so a busy `/tmp` cannot trip the small limit.
- **The spec names the whole fold**: format characters (Cf) are dropped and every Unicode space reads as a blank, before the decomposition and case fold.
- **A border-only path row keeps the dialog recognized.** Such a row made `readTrust` say it was no trust dialog, so the watch reported `unknown` / `not_recognized` after 60 s and discovery stopped reporting `awaiting_dialog`. It is now the trust dialog with unreadable paths: `PathRows` is not ok, and the watch refuses it at once as `outside_project`. Tests: `TestReadFirstRunTrustBorderOnlyRowIsUnreadable` (`internal/tmux`, including `StartDialog`) and a case of `TestAClaudeLaunchReportsADialogItLeaves`, through a new fake switch `ATC_FAKE_TRUST_BORDER`. Both fail without the fix.

## Not done

- When X115 merges, `foldSpelling`'s case folding can share `protocol.FoldCase`.
