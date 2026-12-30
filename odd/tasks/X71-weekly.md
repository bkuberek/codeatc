# X71 A new machine shows its account's weekly use

Branch `fix/x71-new-machine-weekly`. Specs: metrics.md ("Subscription detection and assignment", "Claude status line drop file"), coordinators.md ("Limits", step 5), roles.md (machine choice), data-model.md ("Open questions").

## Scope

A worker machine added to the fleet, signed in to the same Claude account as the others, showed that account in `atc hosts` with no weekly use, while the older machines showed the account's weekly percentage and the new machine's Codex showed its own.

The cause, checked on the machines:

- The new machine joined the right subscription: `atc hosts` gave its Claude the same subscription ID as the older machines. Subscription detection was not the cause.
- It had no Claude window readings of its own. Claude's windows come only from the status line's drop files, and its drop directory was empty.
- The owner's status line script writes its drop file under the state directory's name from before the rename to `atcd` (`~/.local/state/labd/claude-limits`), and only when that directory exists. On the older machines the rename left `~/.local/state/labd` as a link to `~/.local/state/atcd` (`compat.Dir.Move`). A machine installed after the rename has no such link, so the script wrote nothing and `atcd` had no readings to send.
- The console's current windows (`CurrentProviderWindows`), which `atc hosts`, the launch subscription ceiling and role machine ranking read, kept only readings that the machine itself reported. With none, the machine showed no use and the ceiling never refused a launch on it.

The change:

- `CurrentProviderWindows` gives each machine the newest reading of each window of its effective subscription, whichever machine reported it. A window is the account's, so a machine that reports none of its own shows, and is limited by, what its account's other machines report. A machine with no effective subscription keeps only its own unattributed readings, as before.
- `atcd` logs one warning, at most once every 6 hours, when a live Claude session that discovery has followed with its transcript for 30 minutes has no drop file: the status line writes nothing for `atcd`. The warning names the drop directory and the number of such sessions.

Fixing the status line script's directory is the owner's, outside this repository; the spec's copy-ready step already names `~/.local/state/atcd`.

## Decisions

- The console, not `atcd`, joins the readings: the subscription is known there, and a machine whose status line is missing, broken or slow still gets its account's figures at once.
- The warning is per session and needs 30 minutes: Claude Code writes its first drop file only after a reply, which can take many minutes, and an idle session that worked before keeps its file for 7 days, so only a status line that never writes is reported.

## Tests

- `go test -race ./internal/store/` on SQLite and Postgres: `TestCurrentProviderWindowsOfAMachineThatJoinsASubscription` (a machine joining a subscription has its windows before reporting any, the newest reading from any machine counts, unattributed readings stay with their machine, a manual assignment elsewhere drops them) and the existing detection and assignment test.
- `go test -race ./internal/console/coordinators/`: `TestHostsShowTheAccountsWindowsOnAMachineThatJoinsIt`, through `atc_hosts`.
- `go test -race ./internal/daemon/usage/`: `TestASilentStatusLineIsWarnedAboutAtMostOnceEverySixHours` (no warning before 30 minutes, one after, none again within 6 hours, a second after; a session with a file, a Codex session and a session discovery stopped asking about never count).
- The other packages that read these windows or the drop directory: `internal/console/schedules`, `internal/console/metrics`, `internal/console/logins`, `internal/discovery`, `internal/integration`, `cmd/atcd`.

## Not done

- The owner's status line script: outside this repository.
