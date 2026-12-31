# X78 Session usage rows never carry their account

Branch `fix/x78-session-usage-attribution`, based on X77's `fix/x77-null-subscription` (not yet merged), which this change builds on. Specs: metrics.md ("Live usage in the console", "Subscription detection and assignment"), session-discovery.md ("Report to the console"), data-model.md ("Subscriptions", the event table).

## Scope

X77 found that every `session_usage` row from transcripts had a null `subscription_id`: over 7 days on one console, about 31,600 Claude and 17,900 Codex rows.

The cause, checked with a test against X77's code before any change: session discovery builds `usage.session` with the session's provider, then `protocol.NewEvent` encodes it, and the discovery source hands the encoded data to `Emit`. `UsageSession.Provider` was `json:"-"`, so the provider was lost in the encoding, and `TagUsage` matched only the typed payload. A transcript `usage.session` therefore always reached the journal with no key. The console reads the provider from the session the event names, so nothing else noticed.

The change:

- `usage.session` carries `provider` (`json:"provider,omitempty"`). The console decodes event data without refusing unknown fields, so an older console ignores it. `Validate` refuses a provider other than `claude` or `codex`.
- `TagUsage` decodes an encoded `usage.session` that names a provider and tags it with that provider's detected key and plan, as X77 did for windows. Counters that name no provider are left as they came.
- `HoldUsage` holds `usage.session` like `usage.window`: for 5 minutes after `atcd` starts, counters of a provider with no detection pass since the secret arrived wait in memory and go out with the key once the pass runs. The 256-event bound covers both kinds together. Without this, every session's first report after a restart would still be unattributed.
- The console still labels the row with the session's provider. When the event names a different provider, the key is not that session's login, so the row is stored unattributed rather than counted toward the other provider's subscription.

## Decisions

- **Provider on the wire, not looked up in `atcd`.** `atcd` could map a lane to its provider from discovery's snapshot, but the last `usage.session` of a generation is sent when a session ends, and that session may be gone from the snapshot by then. The engine knows the provider when it builds the event, so the event carries it.
- **No backfill.** data-model.md says so and why. The machine's account history is its stored `usage.subscription` events, but keying a null row by the newest one before it would still be a guess: it ignores an owner's override at that time, the rule that readings older than a login's first detection stay unattributed, and the empty digests that failed Codex reads used to report (X77). The spec also never attributes a row after the fact. The cost of leaving them is small. No query reads `session_usage.subscription_id` except a merge, which moves it (subscription totals come from the minute rollups). The rows leave with the 30-day retention, and a running session's next counters are attributed.

## Tests

- New in `internal/daemon/usage`: `TestATranscriptSessionCarriesTheKey` (counters encoded by `protocol.NewEvent`, as discovery sends them, get their own provider's key), `TestCountersWithNoProviderAreLeftAsTheyCame`, and `TestTranscriptCountersWaitForTheFirstDetection`. The first and third failed on X77's code (the data stayed `json.RawMessage`; nothing was held) and pass with the change.
- New in `internal/discovery`: `TestUsageSessionNamesItsProvider` (Claude and Codex fixtures). The discovery goldens gain one `"provider"` line per `usage.session` (36 files) and no other change.
- New in `internal/console/metrics`: `TestSessionCountersAreAttributedByTheirProvidersKey` (attributed with the session's provider, unattributed with another). It fails without the console's guard.
- `internal/protocol`: validation cases for a known and an unknown provider.
- `go test -race` on SQLite: `internal/protocol`, `internal/daemon/usage`, `internal/daemon`, `internal/daemon/discover`, `internal/discovery`, `internal/integration`, `internal/console`, `internal/console/metrics`, `internal/demo`, `internal/store`, `cmd/atcd`, all pass. `internal/console` and `internal/console/metrics` also pass on Postgres 16. golangci-lint reports no issues. The new tests use the package's fake clock and touch no processes, tmux or timers, so the stress gate does not apply.

## Not done

- Existing null rows stay null (see Decisions).
