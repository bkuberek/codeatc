# X152 Status line windows keep the login of their session

Branch `fix/x152-subscription-switch-stale-ceiling`. Specs: metrics.md ("Claude status line drop file", "Subscription detection and assignment"), coordinators.md ("Limits", step 5).

## Scope

After a machine signs in to another Claude account, the Claude sessions started before the sign-in keep the earlier account's token. Their status line goes on writing the earlier account's windows to the drop directory. `atcd` tagged every window reading with the key detected at collection time, so those readings, which are new, landed in the new login's subscription. The launch ceiling reads the newest reading of each window of the machine's current subscription, so a full earlier account refused launches on the new one.

`atcd` now gives each drop-file session the Claude login detected when it first reads the session's file. Readings of a session of an earlier login carry that login's key and plan, and the newest reading of each window is kept per login. Readings of sessions of the current login are tagged as before. `TagUsage` keeps the key of a status line reading that already has one.

## Decisions

- A session's login is the one detected at its first drop file. Claude Code reports no account per session, and the session keeps its starting token, so the first sighting is the closest record of the login it runs under.
- A session first read while no login was detected reports no window once one is: its account is unknown, and the daemon does not guess.
- The login is held in memory only. After `atcd` restarts, sessions running at the start take the login detected then. A session that starts in the minutes between a sign-in and its detection takes the earlier login. The spec states both limits.

## Tests

- `TestReadingsOfASessionOfTheEarlierLoginKeepItsKey` and `TestANewSessionTakesTheCurrentLogin` in `internal/daemon/usage`. On the base, the first fails: the earlier session's 100% weekly reading carries the new login's key.
- `go test -race ./internal/daemon/usage/ ./internal/daemon/`: pass, except `TestSpecSnippets/status_line_step`, which fails the same way on the base on macOS.

## Not done

- Token counts (`usage.minute`, `usage.session`) of a session of an earlier login still carry the current key; they affect Usage totals, not launch ceilings.
- A machine whose detection still reports the earlier login's key, or whose subscription is assigned by hand, stays on that subscription. That is a separate cause, not changed here.
