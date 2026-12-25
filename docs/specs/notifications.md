# Owner notifications

This is the normative contract for proposal 0007, accepted with all nine recommendations on December 24, 2026. Notifications are outbound alerts; opening the private console still requires network access and sign-in. Provider acceptance does not prove display or attention, and alerts cannot approve or answer anything.

## Channels and configuration

The owner chooses one primary destination and explicitly enables optional fan-out. All destinations start disabled. Channels are Web Push to the installed app, ntfy, Discord incoming webhook, Telegram bot, Google Chat incoming webhook, Slack incoming webhook, and signed JSON webhook. Small typed HTTP senders implement the six HTTP contracts; `github.com/SherClockHolmes/webpush-go` v1.4.0 (MIT) implements payload encryption and VAPID; its license and the JWT/crypto dependency licenses accompany the implementation. The build selects `golang.org/x/crypto` v0.52.0 for its Web Push dependency and records that version in NOTICE. The nonidentifying VAPID subject is `https://example.com` so a no-link alert does not disclose the private console hostname. Universal notification URL libraries and native Signal or WhatsApp integration are excluded.

Settings → Notifications provides add, edit, Test, enable, delete, content preview, device revocation, and a filtered delivery log on desktop and phone. Credential inputs are replacements: a blank edit preserves the saved secret, and saved values are never returned. Setup identifies the receiving service and its prerequisites: Slack requires an incoming-webhook app, Google Chat an eligible Workspace space, Telegram an existing bot and chat ID, and self-hosted ntfy a reachable mobile delivery path. Test sends a fixed synthetic message, never an inbox item, is rate-limited to once per minute per destination, and records only metadata.

Global rules and per-project overrides select kinds, destination IDs, immediate decisions, and quiet hours. A separate unprojected rule controls inbox items without a project. Empty destination selection uses the enabled primary and explicit fan-out destinations. Operational notices require explicit project opt-in. Clearing an override restores inheritance. Content mode and link inclusion are per destination.

Per-project rules are edited only on the project's Settings page in a Notifications panel after Memory. It has a heading, one line of help, a side-navigation entry, and the deep link `#/projects/{id}/settings?section=notifications`. Two-column short fields stack on a phone, and the action buttons wrap in one row. The panel uses the existing rule routes; Save notification choices and Use global defaults save independently and preserve any unsaved project fields. Enter in a notification text or time input cannot submit the project’s General fields. A status line distinguishes inherited defaults from custom choices. The project overview has no notification form: its Settings summary has at most one Notifications line, "global defaults" or "custom", linked to the Notifications section. Global destination, device, and rule management stays on runtime Settings.

## Sources and attention

A new owner inbox message, a request first entering `at_owner` (including escalation), and a launch approval first becoming pending create durable jobs in the same transaction as the source. Request messages and approval inbox copies never create a second alert. Only selected operational events (queued launch expired, session failed, standing role restart exhausted) can create project notices. Session failure uses the authoritative `session.launch_failed` event; an ordinary process exit without a reported failure is not guessed to be a failure. Restart-budget notices use fixed text rather than quoting provider error output. Deduplication uses source kind, source ID, transition, and destination ID. No reminder loop exists.

Inbox `read_at` marks attention, including the inbox copy of a request or approval. Owner-only foreground-detail acknowledgements mark request and approval attention independently of their decision state. Acknowledgement cannot answer, close, approve, or deny. Just before each dispatch and retry, check source attention and state: seen, answered, canceled, expired, closed, or deleted sources are suppressed. A provider may accept a notification concurrently with a read; an accepted alert cannot reliably be recalled.

## Batching and quiet hours

Collect for 15 seconds, group by project and kind, and send at most one batch per minute per destination. Requests and approvals can opt into immediate delivery, still respecting destination pacing. Show a count and at most three entries. Further work joins a later batch. Persist jobs across restart and bound each destination to 1000 queued source jobs; excess events are logged as expired without affecting their source.

Quiet hours are off until configured. Configure an explicit IANA zone and `HH:MM` start/end, including overnight intervals. Recompute holds from wall-clock time across restarts and daylight-saving changes. An optional decision bypass applies only to requests and approvals. At quiet-hour end send a digest of only still unseen, actionable items. Quiet holds consume no attempts and expire after seven days.

Delivery has a ten-second outbound timeout, eight attempts within 24 hours of first attempt, jittered exponential backoff starting at five seconds and capped at one hour, honoring longer valid provider retry intervals. Retry transport errors, 429, and 5xx; stop on permanent credential/destination errors and revoke push subscriptions on 404/410. Slack application errors are failures even on 2xx. Claiming, rendering, and credential snapshots run under the module mutex; network sends run outside it so saves and rotation remain available. Attempts are persisted before network I/O so a process crash cannot reset the eight-attempt budget. Stable delivery IDs survive retries; delivery is at least once, never exactly once. Retry source references are checked again before rendering. Jobs and encrypted payloads are purged after completion; retain metadata only for 30 days.

## Content and links

The default preview uses only already-redacted stored content, strips control characters, escapes provider markup using separate provider contracts (Discord escapes markdown punctuation and disables mentions; Slack uses plain text without backslash escapes; Google Chat neutralizes formatting and link delimiters in the body only, then appends an explicitly opted-in console URL unchanged), and truncates the complete preview to 240 Unicode characters. No attachments, transcripts, full prompts, answer options, action buttons, or terminal output leave the console. Approval previews use a fixed pending-launch description, never the launch prompt.

Private alert is exactly `A message is waiting in CodeATC`, without project, sender, kind, or source details. It links only to the canonical root if links are enabled. Normal alerts link to `#/inbox` or `#/approvals`. Links require an explicitly configured canonical HTTPS `ATC_TOWER_BASE_URL`; never derive them from request Host or agent content. Link omission is available per destination. New HTTP destinations default to no console link; including it is an explicit owner opt-in, with a warning that hosted providers receive the private hostname. Web Push may default to including the link. A link has no token or capability. Disable provider previews where supported. Hosted services receive the chosen plaintext except for encrypted Web Push; phone lock-screen policy still applies.

The version-1 generic webhook envelope contains `id`, `occurred_at`, `kind`, `project`, `sender`, `title`, `body`, `url`, and `count`; private mode omits identifying fields. Send `X-CodeATC-Id`, `X-CodeATC-Timestamp` (Unix seconds), and `X-CodeATC-Signature: v1=<hex>`: HMAC-SHA256 over `<timestamp>.<exact body bytes>`. Receivers must compare signatures in constant time, reject timestamps more than five minutes away, and deduplicate IDs for at least 24 hours. Retry uses the same delivery ID and a fresh timestamp. This authenticates transport payloads; it does not encrypt them.

## Storage and outbound security

Destination credentials, complete URLs, recipient identifiers, VAPID private keys, subscriptions, and any prepared payload use AES-256-GCM with a fresh random nonce and record ID/provider/key-version associated data. The versioned local master key lives outside the database; [deployment.md](./deployment.md#notification-master-key) defines creation, rotation, separate backup, and restoration. Missing, corrupt, or too-permissive keyrings disable notification sending and credential writes only; the console continues serving. GET reports `key_unavailable`, and Settings offers a confirmed owner reset that discards destinations, devices, installation secrets, queued payloads, and destination selections before creating a fresh protected keyring. Restore the matching backup instead to preserve credentials. Same-OS-user compromise remains outside this protection.

Only browser-owner routes with the access gate, session, and exact Origin checks manage notifications. No daemon, MCP, event, desired state, brief, or log exposes credentials. Errors and delivery warnings contain bounded internal codes, never URLs, headers, tokens, or provider response bodies. Owner reset appends a `notification.reset` audit event with no credentials.

Fixed-provider endpoints are constructed internally. Push endpoints must match known push-service hosts: FCM, Mozilla, Apple, or Windows Notification Service (`*.notify.windows.com`) for Edge on Windows. Custom ntfy and generic webhook hosts/ports require explicit owner configuration; private LAN, loopback, and tailnet endpoints require separate permission bound to that exact host and effective port. Changing either clears the permission unless the owner explicitly confirms the new host with `confirm_private_host`; editing only the path preserves permission. Reject userinfo, fragments, unsafe schemes, metadata addresses (including IPv6), and invalid ports. HTTP is allowed only for an explicitly permitted private host/port whose connection resolves entirely to private addresses; public destinations require HTTPS. Resolve and validate every connection address to prevent DNS rebinding; disable environment proxies and redirects. TLS verification is mandatory. Bound request and response bodies to 64 KiB and 8 KiB respectively.

## Owner API

All routes below use the existing owner gate and Origin enforcement.

| Route | Contract |
|---|---|
| `GET /v1/notifications` | Sanitized destinations, devices, rules, public VAPID key, pending/failed counts, canonical-link availability, and `key_unavailable` |
| `POST /v1/notifications/destinations` | Typed provider, label, credential replacements, private-network permission, content mode, link flag, primary/fan-out, enabled; returns sanitized destination |
| `PUT /v1/notifications/destinations/{id}` | Replace nonsecret settings and optionally credentials; never return credentials |
| `DELETE /v1/notifications/destinations/{id}` | Revoke destination and cancel queued jobs |
| `POST /v1/notifications/destinations/{id}/test` | Fixed synthetic alert, sanitized acceptance/failure result |
| `PUT /v1/notifications/rules/{scope}` | Replace global, unprojected, or project-ID rule; `null` restores inheritance |
| `POST /v1/notifications/devices/prepare` | Begin first-device registration: lazily create and return the public VAPID key before browser subscription; repeated calls preserve it |
| `POST /v1/notifications/reset` | Owner recovery with `{ "confirm": true }`; discard encrypted notification configuration and queued jobs, reset rules, and replace the keyring; available only in degraded mode |
| `POST /v1/notifications/devices` | Register encrypted browser subscription with a device label |
| `DELETE /v1/notifications/devices/{id}` | Revoke device and its queued jobs |
| `GET /v1/notifications/log` | Metadata only, filtered by status, kind, destination, bounded to 200 rows |
| `POST /v1/notifications/attention/{kind}/{id}` | Acknowledge a foreground request or approval detail |
| `POST /v1/notifications/rotate-key` | Re-encrypt records under a newly generated version; no key returned |

## Installed app

Enable on this device is a user gesture requesting Notification permission and subscribing through the existing root worker. The server generates and retains installation VAPID keys only when the owner begins first-device registration, never on console startup or an ordinary GET. The worker handles self-contained encrypted push without fetching private APIs and uses stable tags. Notification clicks focus or open validated same-origin inbox/approvals navigation. Worker updates preserve subscriptions and cache only static assets. Subscriptions survive cookie expiry and sign-out; explicit Stop on this device unsubscribes and revokes server delivery, and sign-out offers that choice. Device lists show labels and registration times, never endpoints or subscription secrets.

## Verification

Use local HTTP test servers for every sender, a fake push service, and SQLite and Postgres for durable behavior. Cover enqueue, collection, retry, read suppression, duplicate events, quiet hours including DST, retention, key loss/rotation/restore, owner/Origin guards, redirect and address validation, and secret-free responses. Browser tests cover desktop/phone Settings, synthetic Test against a fake destination, and device lists, waiting on conditions. Real mobile/provider acceptance checks require separately authorized destinations and remain release verification, never development traffic.
