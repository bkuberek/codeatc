# X115 macOS path checks

Branch `fix/x115-macos-path-checks`. Specs: messaging.md ("Attachments", "Attachment paths"), security.md ("Attachments", "The file browser", "Guardrails for agents"), files.md ("Confinement", "Security"), owner-requests.md ("Files"), work.md ("The file reader"), terminal.md ("Launching", "Launch options", "Worktrees", "Files from the browser"), folders.md ("Paths"), worker-protocol.md (`checkouts`).

## Scope

Six path checks that a security review found weaker than the specs promise, five of them on macOS, where APFS ignores case and folds it the Unicode way:

1. **`.GIT` in the file browser.** `ValidBrowsePath` and the reader's `hasGit` compared each element with `.git` exactly, so on macOS `.GIT/config` read the checkout's Git configuration, a remote URL with its credentials included, and `.GIT` was listed. Every check now uses `protocol.IsGitName`, which refuses `.git` in any case on every OS: the console checks the shape without knowing the machine's file system.
2. **Unicode case and the Data volume.** Names and places were folded with `strings.ToLower`, which leaves `ſ` (U+017F) alone while APFS takes it for `s`: `~/.awſ/credentials`, `auth.jſon` and `~/.local/ſtate/atcd/credential` were attached. `/System/Volumes/Data/<path>`, a firmlink that `EvalSymlinks` does not resolve, reached `~/.aws` too. Names and places now fold with `protocol.FoldCase` (each rune to one member of its Unicode case-folding orbit), and `Open` compares every directory on the way to the file, by device and inode, with the refused directories that exist, so any other spelling of one is refused.
3. **A parent directory swapped for a link.** `Open` took its inode baseline from an `lstat` made after the check, and `O_NOFOLLOW` covers only the last element, so a parent directory replaced by a link between the check and that `lstat` was followed. The open now walks the real path from the root one directory at a time with `openat` and `O_NOFOLLOW` (`O_PATH` on Linux, `O_SEARCH` on macOS, so a directory needs no read permission), and a link or a non-directory where a directory was is "the file changed while it was read". `ReadRegular`, which the file browser and the task files use, opens the same way.
4. **A linked attachments directory.** The delivered-file exception resolved the attachments directory's links and returned before every other rule, so with `~/.local/state/atcd/attachments` a link to `~/.ssh` it sent `known_hosts`. The exception now holds only for `<attachments>/<message id>/<file name>` with a ULID message ID, only when the attachments directory is a directory of its own and not a link, and it lifts only the refusal of `atcd`'s state directory.
5. **Two names that differ only in case.** `LocalNames` numbered exact duplicates only, so `Notes.txt` and `notes.txt` of one message were one file on macOS, holding the second file's bytes. Names now compare with `FoldCase` on every OS, so a message gets the same names on every machine.
6. **A file beside a nested checkout.** `checkout.Placeholder` looked only at the path's own entries, so a directory on the way to a nested checkout could hold a stray file, and Clone here or a launch's clone went around it and left it inside the new work tree. The check is now recursive: a directory on the way may hold only nested checkouts and the directories that lead to them, at any depth.

`daemon/browse`'s `readSmall` now resolves the links of its file's directory before `ReadRegular`, which takes a real path and now refuses a link at any element.

## Decisions

- `.git` is refused in any case on every OS, not only on macOS: the console's shape check cannot know the file system, and a `.GIT` directory on Linux is not worth showing.
- `LocalNames` folds case on every OS rather than on macOS only, so a message's file names do not depend on the recipient.
- Places are compared by identity in `Rules.Open` (attachments and `atc_ask` files), where the walk sees every directory, and in `atcd`'s preflight of extra directories, folders and worktree paths (see Review fix). The spelling checks stay, with the wider fold.
- A refused directory that is a link (for example `~/.config` pointing into another checkout) is refused by its target's identity too: the walk passes through the target, which is the same directory.
- An empty directory on the way to a nested checkout that leads to none is refused, as one at the top already was.

## Tests

The security review's proofs, renamed, fail on `origin/main` and pass with the fix:

- `internal/daemon/work/files`: `TestTheGitDirectoryInAnotherCaseIsNeverRead`, `TestTheTaskFilesReaderRefusesGitInAnotherCase` (macOS).
- `internal/daemon/attachpath`: `TestUnicodeCaseAliasesOfRefusedPathsAreRefusedOnMacOS`, `TestTheDataVolumeAliasOfARefusedPlaceIsRefused` (macOS), `TestTheDeliveredExceptionDoesNotFollowALinkedAttachmentsDirectory`, `TestTheDeliveredExceptionCoversAMessageDirectoryOnly`, `TestASnapshotNeverReturnsTheBytesOfASwappedInParent` (the race, bounded to 20,000 tries or 10 seconds), and `TestAParentDirectorySwappedForALinkAfterTheCheckIsRefused`, the same swap made at a fixed point through the new `afterCheck` hook.
- `internal/daemon`: `TestLocalNamesNumberANameThatDiffersOnlyByCase`, `TestTwoNamesThatDifferByCaseAreTwoFiles` (macOS).
- `internal/checkout`: `TestAFileBesideANestedCheckoutIsNoCloneRoom`, `TestDirectoriesLeadingToNestedCheckoutsAreCloneRoom`.

On every OS, so Linux CI covers the rules the macOS proofs skip: `TestFoldCaseFoldsEveryMemberOfACaseOrbit`, `TestIsGitNameInAnyCase`, `TestRefusedPlaceFoldsUnicodeCase` (`internal/protocol`) and `TestTheSpellingCheckFoldsUnicodeCaseUnderMacOSRules` (`internal/daemon/attachpath`).

`TestTheConfiguredStateDirectoryIsRefused` now uses a ULID as the message ID, and `TestReadRegularRefusesASwappedFile` a real path, as `ReadRegular` takes.

`go test -race` of `internal/checkout`, `internal/console/files`, `internal/console/work`, `internal/console/coordinators`, `internal/console/terminal`, `internal/daemon`, `internal/daemon/attachpath`, `internal/daemon/browse`, `internal/daemon/clone`, `internal/daemon/work/...`, `internal/protocol/...` and `internal/store` passed on macOS with SQLite. `scripts/stress.sh` passed 20 runs of each new and changed test with `-race` beside two busy loops. `golangci-lint` 2.15.0 is clean for darwin and for linux.

## Review fix

A security review of the change found the spelling checks weaker than APFS, and the firmlink still open outside attachments:

1. **Full case folding.** `FoldCase` used simple case folding, but APFS uses full case folding, under which `ß` is `ss` and `ﬆ` (U+FB06) is `st`: `add_dirs: ["~/.ßh"]` or `["~/.local/ﬆate/atcd"]` passed `RefusedPlace`, and so did a folder or a worktree root spelled that way. `FoldCase` now applies `golang.org/x/text/cases.Fold()` (full folding, now a direct dependency) before the orbit fold, for every check it serves: `RefusedPlace`, `RefusedLaunchPath`, the folder and worktree-root checks, `IsGitName`, attachment names and `LocalNames`.
2. **The firmlink in launches, folders and worktrees.** `/System/Volumes/Data/<home>/.ssh` passed the add_dirs, folder and worktree-root checks, which compare spelling only and which `EvalSymlinks` does not help. `attachpath.PlaceRefusal` compares a directory, or its nearest existing parent, and each directory above it by device and inode with the home and the refused directories that exist. `atcd` asks it after its spelling checks in the launch preflight of `add_dirs` and folders (`add_dir_refused`), in the folder check (`refused`, and no Git read), and before it adds a worktree (`worktree_failed`, before any Git command).
3. **HFS+ ignorable code points.** `IsGitName` drops U+200C to U+200F, U+202A to U+202E, U+206A to U+206F and U+FEFF before it compares, as Git's `is_hfs_dotgit` does, so `.g\u200cit` is refused on an HFS+ volume.

Specs: terminal.md ("Launch options", "Worktrees"), folders.md ("Paths"), files.md ("Confinement"), messaging.md ("Attachment paths"), security.md ("Attachments", "Guardrails for agents").

Tests, each failing before the fix:

- `internal/protocol`: `TestFoldCaseAppliesFullCaseFolding` (`ß`, `ẞ`, `ﬆ`, `ﬅ`, `ﬁ`, the Kelvin sign, final sigma), `TestRefusedPlaceRefusesFullCaseFoldingAliases`, `TestIsGitNameIgnoresTheCodePointsHFSPlusIgnores`. These run on every OS.
- `internal/daemon/attachpath`: `TestPlaceRefusalComparesDirectoriesByIdentity` (every OS), `TestPlaceRefusalRefusesTheDataVolumeSpelling` (macOS).
- `internal/daemon/terminal`: `TestLaunchPlacesUnderAnotherNameOfARefusedDirectoryAreRefused` (macOS: add_dirs, folders and the working folder through the Data volume, and the real `~/.ssh` and `~/.local/state/atcd` spelled `.ßh` and `ﬆate`), `TestAWorktreeInAnotherNameOfARefusedDirectoryIsRefused` (macOS).
- `internal/daemon/work`: `TestCheckFolderRefusesAnotherNameOfARefusedDirectory` (macOS).

## Not done

The file browser compares places by spelling, with the wider fold, not by identity: its roots come from the registry and every path stays inside one, so another spelling of a refused directory can only be reached through a root that already holds it. The console's folder and worktree-root checks compare spelling only, as they cannot see the machine's file system; `atcd` checks by identity when it uses the path. Unicode normalization (APFS also takes composed and decomposed accents for one name) is left to the identity checks: every refused name is ASCII.

## Test builds and the module cache

This change makes `golang.org/x/text` a direct dependency, so every `go build` a test runs under a temporary `HOME` downloaded it into a module cache under that directory. Go makes those files read-only, and `t.TempDir` cleanup failed (`unlinkat ... permission denied`) in the integration tests. `internal/gobuild` now builds for every test that runs `go build` (`internal/integration`, `internal/console/terminal`, `internal/daemon/terminal`, `internal/setup`): it reads `GOMODCACHE` and `GOCACHE` once when the test binary starts, before a test changes `HOME`, passes them to the build, and adds `-modcacherw` to `GOFLAGS` so a download into a temporary directory can still be removed. `TestCommandKeepsCachesAfterHomeChanges` covers it.
