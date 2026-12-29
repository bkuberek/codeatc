# X67 Claude subscription identity follows live sign-in

Branch `fix/x67-claude-identity`. Specs: metrics.md ("Claude live identity"), security.md ("Subscription fingerprints"), console-api.md (the paragraph before "Subscriptions and provider sign-in").

## Scope

On macOS the Claude credentials live in the Keychain, so `~/.claude.json` can still name the account that was signed in before a switch, and detection reported the old account's key. Detection now also reads the live answer of `claude auth status --json` and decides the key and the email from that one answer.

The CLI runs when the file metadata changes, on a wake, five minutes after a usable answer, and ten minutes after a lookup without one. Detection passes run once a minute, so a live change shows within six minutes, or eleven after a failed lookup. The task changes no UI and adds no migration.

## Decisions

- **The CLI names no account.** It gives an organization (`orgId`) and an email. The files are current only when the live organization equals the files' organization and, when `oauthAccount.emailAddress` is present, it equals the live email ignoring case. Existing keys stay where the files are current, so no history splits. The email check separates two seats of one organization, which the organization alone cannot.
- **A key that follows the CLI.** Otherwise the key is the HMAC over `["codeatc-subscription-v1", "claude", "live:" + orgId + ":" + lowercase(email), orgId]`. Four elements and no plan, like every key, so a plan change keeps the subscription. With no live email the third element is `"org:" + orgId`. The prefixes keep both apart from account UUIDs.
- **The files' email is compared, never reported.** It is read in memory for the comparison. The cache holds a keyed digest of the files' organization and email, not the values. Logs, events and errors carry neither.
- **A failed lookup keeps the last live identity.** Key and email stay while the file metadata is the one they were read against; a change of the files or the next answer ends them. With no earlier answer the files' key stands, with no email. Without this rule, one timeout would move a machine back to the stale account's subscription and flip it between the two. An answer without `orgId` counts as no usable answer. A signed-out answer is an answer: it clears detection, and a later failure keeps it cleared.
- **The mismatch is logged once, at info level, only when the files name an account.** With no files there is nothing to differ from.
- **One account on two machines can get two subscriptions**: the files' key where they are current, the live key where they are stale. The console's merge joins them and keeps both histories; metrics.md says so.
- **No migration.** The store replaces a nonempty email for the same key and keeps owner names, so a mislabeled subscription gets its email back from its own machines' next report.
- **A timeout kills only the CLI's direct child** (no process group), so a grandchild can outlive it. This predates the task and is unchanged. `WaitDelay` still frees `atcd`, so it leaks a process and cannot hang the daemon.

## Tests

- `internal/daemon/usage`: a table test of the status decoder (`parseClaudeIdentity`); fixed digests for the files' key, the `live:` key (also with the email in another case) and the `org:` key, computed outside the code from invented identities; the plan staying out of the key; the current/stale decision for no file email, the same email in another case, another seat of one organization, another organization, and a CLI answer without an email; the mismatch line only when files exist, once, with no identifier or email in the log; the last live identity kept through failures, unreadable answers and answers without an organization, replaced by a new answer, cleared and kept cleared by a sign-out, and dropped when the files change; a secret that changes during a lookup keeping nothing; the cadence, with the injected clock.
- `internal/store`: `TestClaudeAccountSwitchAndEmailRepair`, an account switch that keeps history and repairs a label.
- `internal/console/metrics`: `TestASubscriptionEventRepairsAMislabeledEmail`, a repaired email that keeps the owner's name and a switch that becomes a second subscription.

Results, on macOS with Go 1.26.12 and a temporary home directory:

- `go test -race ./internal/daemon/usage/` passes.
- `go test -race -run 'Subscription|Claude|Email' ./internal/store/` passes on SQLite and on Postgres 16 (`ATC_TEST_REQUIRE_DATABASE=1`), as does the console test.
- `GOOS=linux go vet ./...`, `GOOS=darwin go vet ./...` and `golangci-lint run` report nothing.
- Under CPU load (eight busy loops), `-race -count=20` of every new or changed test passes in the three packages, on SQLite, and the store and console tests on Postgres.
- `make hygiene` passes.

## Not done

The whole store and console packages were not run on macOS; run them on Linux. Existing historical attribution is not rewritten. The grandchild left by a timeout is not fixed.
