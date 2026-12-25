# N2 Notifications

Branch `feat/notifications`. Specs: [notifications](../../docs/specs/notifications.md), messaging, owner requests, coordinators, security, data model, console API, and deployment. Proposal 0007 records acceptance of all nine recommendations on December 24, 2026.

## Scope

Add outbound owner alerts through Web Push, ntfy, Discord, Telegram, Google Chat, Slack incoming webhooks, and signed JSON webhooks. Settings manages destinations, devices, content previews, triggers, quiet hours, tests, and a metadata-only delivery log. Project pages and project Settings offer inherited rules and explicit overrides. Subscriptions survive sign-out with an explicit device-stop choice. The private console still requires access and sign-in; no alert answers or approves anything.

Source transactions enqueue references for owner messages, requests entering `at_owner`, and pending approvals, excluding their duplicate inbox copies. The worker collects for 15 seconds, paces each destination to one batch per minute, persists attempts before network calls, freezes encrypted batch payloads, rechecks attention before dispatch and retry, and sends unseen-only quiet-hour digests. Provider failures do not change source state.

## Decisions

- Migration `0028_notifications.sql` is self-contained on SQLite and Postgres. It adds destinations, devices, rules, encrypted installation secrets, source jobs, attention acknowledgements, and delivery metadata. Database copy includes these tables; the keyring remains separate.
- Use `github.com/SherClockHolmes/webpush-go` v1.4.0, MIT, with its pinned JWT and crypto dependencies. Upstream has maintenance activity dated April 22, 2026. License texts accompany the implementation and NOTICE names them. Native typed HTTP adapters own the other contracts.
- Store versioned AES-256-GCM keys in `notification-keys.json`, mode 0600, inside the console's 0700 data directory. Atomic installation and rotation sync the file and directory before using a new version. Retain old versions for database backups. Back up the keyring separately; database-only backups cannot restore credentials. Notification sending fails closed for missing or invalid keys; the console remains available. Purge teardown removes the local keyring.
- A console without HOME must configure its data directory. Validate all encrypted configuration and prepared payloads before serving. Rotation re-encrypts destinations, subscriptions, VAPID secrets, and queued prepared payloads in one database transaction; a failed key-file replacement never changes the active in-memory key.
- Bound each destination to 1000 queued sources and use 60-second claim leases. Attempts survive crashes. Retry at most eight times within 24 hours; quiet holds expire at seven days; delivery metadata expires at 30 days.
- Approval previews and restart-budget notices use fixed descriptions, never launch prompts or provider error output. The VAPID subject is a nonidentifying example URI so no-link alerts do not disclose the console hostname in authentication metadata.
- Web Push endpoints use a push-service host allowlist. Resolve and validate addresses at connection time, disable proxies and redirects, and bind private-network permission to the saved host/port. Public destinations require HTTPS; explicitly permitted private bridges can use HTTP. Metadata destinations remain denied.
- Requests and approvals have explicit foreground-detail acknowledgements, independent of decisions. Reading their inbox copies also suppresses subsequent alerts. The artifact security test permits only the legitimate authenticated acknowledgement while continuing to reject sandbox actions; its navigation check waits on the observed request.
- Operational failure alerts use the existing authoritative `session.launch_failed` event. Ordinary process exits without a reported failure are not inferred to be failures. Operational notices remain opt-in per project.

## Tests

- `node --test web/app/*.test.js`: 261 passed, including self-contained push display and validated notification navigation.
- Go notification, store, console command, and integration packages pass on SQLite. Full SQLite and Postgres runs exercised the repository; the known local `TestInstallScriptShellcheck` failure remains because the temporary HOME does not trust the machine's mise configuration.
- Postgres 16 runs in a disposable tmpfs container. Notification and store suites pass there, including source deduplication, rollback, claims, metadata retention, batching, retry, restart recovery, read suppression, quiet digests, and DST boundaries.
- Fake HTTP servers cover every sender, exact HMAC request bytes, rate-limit hints, application errors, encrypted Web Push, and endpoint revocation. Key tests cover associated-data binding, rotation, failed rotation, restore, loss, and permissions. Owner API tests cover session/Origin gates, write-only replacements, arbitrary push-host refusal, and rotation.
- The complete browser suite passes. New tests cover Settings at desktop and phone sizes, synthetic Test against a local fake destination, device registration/list/revocation, and horizontal containment. Screenshots use `ATC_N2_SHOTS`: `notifications-desk-settings.png`, `notifications-desk-devices.png`, `notifications-phone-settings.png`, and `notifications-phone-devices.png`.
- An initial simultaneous backend run collided on the setup test's fixed port; the isolated setup rerun passed. One tmux file-delivery test timed out under concurrent suites and passed on isolated rerun.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues. Hygiene is checked against the committed tree before delivery.

## Not done

Real Android/iOS and real-provider acceptance checks require separately authorized devices and destinations. Development sends only to local fake services and never creates service accounts. Signal/WhatsApp bridges and additional providers remain later work under the accepted proposal.

## Review fixes

V12a isolates missing, corrupt, and permissive keyring failures to notifications, exposes `key_unavailable` in Settings, and adds confirmed owner recovery that discards encrypted configuration and pending deliveries. VAPID creation moves to the first device-registration gesture. Network sends use credential snapshots outside the module mutex. HTTP destinations default to no console link and explain hostname disclosure; private-network permission requires renewed confirmation when the host or effective port changes. Provider-specific text handling prevents Discord masked links, spoilers, headings, mentions, and automatic links without adding literal backslashes in Slack or Google Chat. The push allowlist includes Windows Notification Service for Edge. Special-use address ranges remain denied. Delivery failures log only provider, bounded code, and HTTP status. Database-copy help reminds owners to copy the keyring separately. JWT moves to v5.2.2. No schema migration is needed.

Notification review verification: notification and store tests pass with the race detector on SQLite and Postgres 16; all 269 Node tests pass; desktop and phone browser notification tests pass, including default link omission and both reset-confirmation outcomes; lint reports zero issues. The worker and synthetic Test route each have a blocked-network mutex regression. Browser screenshots include Settings, device lists, and degraded-key recovery on both viewports.
