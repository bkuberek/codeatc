# S2 Subscription emails

Branch `feat/subscription-emails`. Specs: metrics.md ("Subscription detection and assignment", "Subscription names"), security.md ("Subscription fingerprints"), data-model.md ("Usage", "Migrations", "Event catalog"), console-api.md ("Usage", "Subscriptions in the UI", "Tests of the UI").

## Scope

The owner asked that every place that shows "Claude subscription 1" or "Codex subscription 2" show the email of the account signed in to that subscription instead.

- `atcd` reports the signed-in account's email in `usage.subscription` (`protocol.UsageSubscription.Email`, optional, valid only with a subscription key). Claude's comes from `claude auth status --json`; Codex's from `account/read` in the stdio app-server session that detection already opens for `account/rateLimits/read`. Neither reads a credential file.
- The console stores it in `subscriptions.email` (migration `0040_subscription_emails.sql`, with `owner_named`) and shows it as the subscription's name in every place that names one: the Usage page, the limit cards, the Machines list and Details, a machine's Subscriptions panel, and `atc hosts` and `atc_hosts`. The owner's own name still wins, and a subscription with no email keeps its generated name.
- The owner can clear a rename: `PATCH /v1/usage/subscriptions/{id}` with an empty name gives the subscription back to detection, and the Subscriptions tab has "Use the email" ("Use the generated name" with no email) for a subscription the owner named.
- Rename, merge and assignment are otherwise unchanged. The fingerprint stays the identity: the email is display data and never takes part in matching, merging or attribution. Notifications name no subscription, so they change nothing.

## Decisions

- Email from the CLIs' own commands in the agents' environment; Codex's `account/read` rides detection's existing app-server session (no second process). `exchangeReads` generalizes the handshake-and-read exchange to several reads, and `exchange` is a wrapper of it, so the rate-limit probe's behavior is unchanged.
- Claude lookup schedule (a new key, a wake, an hour after an answer, 10 minutes after a failure), and why: it starts a Node CLI. Codex's costs nothing extra, so it runs every pass.
- A failed lookup keeps the last email of the same key; an answer without one reports none; an empty email never clears the stored one.
- atcd and the console log the email at no level, nor the output of `claude auth status` or the message of a refused `account/read`.
- Display rule in one SQL expression (`subscriptionDisplayName`), applied at read time, so the generated name stays as the fallback and a changed email shows at once.
- `owner_named` for existing rows is inferred from the generated-name pattern of their provider.
- Clearing an owner's name regenerates the next free "Claude/Codex subscription N" the way a new detection does, so a subscription with no email never keeps the owner's text as a fallback. Clearing a name the owner did not set changes nothing.
- Merge takes the source's email when the target has none, and keeps the target's name.
- Duplicate emails across subscriptions are not disambiguated; the plan is shown beside them and the owner can rename.
- `.limit-name` capitalizes its text; the subscription's name is now its own uncapitalized span, and long emails wrap (`overflow-wrap: anywhere`).
- The email is shown unmasked, to the owner and to agents, and security.md says so.
- Each decision is in metrics.md or security.md.

## Tests

Go commands ran with a disposable home directory, `-race`, `-count=1`.

- `go test -race ./...` on SQLite: every package passes. Three tests of packages this change does not touch failed in full runs on a machine that other test runs shared (load average above 20) and passed when their packages ran alone: `TestRealTmuxOneWorkerExitEndsOnlyItsLane` (`internal/discovery`, a 10-second wait for a killed process to go), the serve tests of `internal/console` (a 10-second wait on `/healthz`) and `TestAWorkerKilledFromOutsideIsReportedWithItsSignalAndWorktree` (`internal/daemon/terminal`). `TestASignInThroughTheConsoleSignsTheProviderIn` (`internal/console/logins`) failed once in 15 repeated runs on this branch and on `main` alike: it expects the sign-in's first answer to say `starting`.
- The same suite on Postgres 16 (`ATC_TEST_DATABASE_URL`, `ATC_TEST_REQUIRE_DATABASE=1`): all 64 packages pass, with `TestMigration0040MarksOwnerNamesAndKeepsGeneratedOnes` and the store and console tests below running on it.
- New Go tests: the parsers of `claude auth status --json` and `account/read`; `exchangeReads` over a pipe (answers out of order, a refused second read, a second read never answered within the grace, a closed stream, a silent server and the context); the real fake `codex` and `claude` processes (answered, never answered, killed on a context end and on the grace, output capped at 64 KiB, a non-zero exit); detection reporting the email, the per-key cache with the fake clock (hourly, 10-minute retry, wake, new key, new secret, no key), a failed Codex account read keeping the email, and the log never holding the email; `ValidSubscriptionEmail` and `UsageSubscription.Validate`; the migration on both engines; the store's display names, merge, invalid emails, and clearing a rename; the owner routes, the machine view, `atc_hosts` and `atc hosts`. Mutating the cache's failure, retry and wake rules each fails the tests that name them.
- `node --test web/app/*.test.js` (324 tests) and `node --test web/usage/*.test.js` (12 tests) pass. `node --test web/usage` with a directory argument does not run on Node 24; `web/web_test.go` runs `usage/data.test.js` in the Go suite.
- `golangci-lint` 2.15.0, `make lint`: 0 issues. `make hygiene`: exit 0.
- Browser tests (`-tags browser`): the whole package on Chrome for Testing 156 (headless shell) passes. `TestUsageSubscriptionsAndNamingInABrowser`, `TestTheSubscriptionsPanelSignsAProviderIn` and `TestTheMachineHealthInABrowser` also pass on the full Chrome for Testing 156 build. No Chrome stable install was present, so the suite has not run on one.
- Stress gate: `TestExchangeReadsAnswersEveryRead`, `TestTheSubscriptionAppServerAnswersAndIsKilled`, `TestClaudeAuthStatusRunIsBoundedAndKilled`, `TestTheClaudeEmailLookupIsCachedPerKey`, `TestACodexAccountReadFailureKeepsTheEmail` and the other new detection and parser tests, 20 runs in a row on one core (`taskset -c 0`) beside a CPU loader, with `-race`; `TestUsageSubscriptionsAndNamingInABrowser` (four size and scheme runs) and `TestTheSubscriptionsPanelSignsAProviderIn`, 20 runs each the same way.
- The screenshots of the Usage page (`u1-usage-*`), a machine's Details row and a machine's Subscriptions panel (`accounts-*-details`, `accounts-*-panel`), each at 1440 by 1000 and 390 by 844 in light and dark, show the email in lower case, wrapped and never clipped, legible in both schemes.

## Not done

- Unverified outputs: `claude auth status --json` signed out or with an API key; Codex `account/read` with an API-key login. Both are handled as no email.
- Whether Claude Code versions before `--json` existed refuse the flag. That is a failed lookup, so the generated name stays.
- Whether `claude auth status` contacts the network or rewrites credentials when it runs hourly.
