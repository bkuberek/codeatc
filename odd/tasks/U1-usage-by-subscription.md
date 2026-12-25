# U1 Usage by subscription

Branch `feat/usage-subscriptions`. Specs: metrics.md, data-model.md, security.md, console-api.md, worker-protocol.md.

## Scope

Distinguish each provider's subscriptions without retaining account identities. Add private detection, owner naming and assignment, subscription usage and window charts, and subscription names on Machines and `atc hosts`.

## Decisions

The console generates an independent 256-bit HMAC secret and distributes it through authenticated desired state. Daemons retain it in memory and send only domain-separated account/organization digests and allowlisted plans. The OTel receiver still deletes identity attributes. Missing or corrupt secrets with existing fingerprints require restoring the console backup.

Local metadata verification recorded keys and response shapes only, never values:

- Claude: `~/.claude.json` has `oauthAccount.accountUuid` and `organizationUuid`; Linux credentials metadata has `claudeAiOauth.accountUuid`, `organizationUuid`, and `subscriptionType`.
- Codex: stdio `account/rateLimits/read` returns `accountId` and `rateLimits.planType` together. The `account/read` schema also exposes account metadata. The proxy did not answer the local JSON-line probe. No Codex auth file is read.

Plan changes retain the same fingerprint. Missing identity stays unattributed and supports manual assignment. An override applies when subsequent reports are ingested, including queued uploads. Merge moves attributed history and detection aliases; split assigns future reports to a new bucket. Existing unattributed rows remain unchanged.

Migration `0035_usage_subscriptions.sql` preserves existing data. An immutable minute bucket separates login changes within a minute and survives merges. SQLite copies the minute table and its indexes transactionally to extend the key. Daily subscription rows preserve attribution and distinct sessions after retention; old daily history remains unattributed. Database copy includes the new tables and the secret.

Local tests used untracked empty 0032–0034 migration placeholders in each engine's directory. They are removed before commit and are not part of this change.

## Tests

Verification covers detection privacy, missing metadata and secrets, overrides, merge and split behavior, historical attribution, retention, migration preservation, schema parity, owner authorization, safe naming, and desktop and phone layouts.

- `go test -race ./...`: passes on SQLite and Postgres 16, with Postgres data in tmpfs and an isolated home directory.
- `go test -race -tags browser ./internal/integration/browser/`: passes on both engines.
- `node --test web/app/*.test.js`: 289 tests pass; the combined app and usage tests pass all 299 tests.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: no issues.
- `make hygiene`: passes with the generic rules and private denylist.

The browser test exercises rename persistence, merge, create, manual split, clearing an override, and per-subscription windows. Screenshots cover Usage, naming, and windows at desktop and phone sizes. Tests use the installed shellcheck executable directly on PATH because the machine's shellcheck shim was unusable; no tools were installed or upgraded.

## Not done

Older or unreadable provider metadata without a stable account identifier requires manual assignment. Historical rows are not inferred from a machine's current login. Retained subscription summaries use daily granularity.
