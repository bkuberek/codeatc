# Proposal 0007: owner notifications

- **Status:** accepted on 2026-12-24; all recommendations N1 to N9 accepted
- **Date:** 2026-12-24
- **Builds on:** the owner inbox, owner requests, launch approvals, and the installed web app
- **Affects:** [messaging.md](../specs/messaging.md), [owner-requests.md](../specs/owner-requests.md), [console-api.md](../specs/console-api.md), [security.md](../specs/security.md), [deployment.md](../specs/deployment.md), and a future notifications spec

**Recommendation: Web Push for the installed app, plus optional outbound channels.** Start with ntfy, Discord, Telegram, Google Chat and Slack incoming webhooks, and a signed JSON webhook. The owner chooses one primary destination; adding several explicitly fans out to all of them. Keep Signal and WhatsApp behind owner-operated bridges, documented later rather than built into the console.

The owner needs to hear that a message or decision is waiting even when the phone is off the tailnet or signed out of CodeATC. Receiving an alert must not require either. Opening its console link still requires network access and sign-in. No notification grants access, answers a request, or approves a launch.

N3 extends the accepted channels with Pushover, Gotify, Matrix client-server delivery to an unencrypted room, and SMTP email with mandatory STARTTLS and an app password. These destinations inherit the existing privacy, outbound security, batching, quiet-hour, test-send, and log contracts; the notifications spec defines their fields and wire contracts.

This accepted proposal is implemented by the normative [notifications spec](../specs/notifications.md). Vendor facts below come from the linked primary documentation, **read December 24, 2026**; that read date applies to every external link. Recommendations and proposed limits are CodeATC design choices. No service account, subscription, webhook, or real delivery was created to verify them. Device behavior and account eligibility need the acceptance checks below before shipping.

## Current behavior and boundaries

The [inbox](../specs/messaging.md#owner-inbox) is server-side. A message to `owner` starts `admitted`, which means it reached the inbox, not that the owner read it. Owner requests enter `at_owner` directly or on escalation; their associated inbox message must not create a second notification. Requests waiting on a coordinator are not owner work yet.

The [installed app](../specs/console-api.md#web-ui) has a manifest and a root service worker, [web/app/sw.js](../../web/app/sw.js). The worker caches static assets and provides an offline page. It has no push or notification-click handlers. Pages, API responses, messages, and attachments are not cached. Extend that worker only after this proposal is accepted and the specs are updated.

The console remains private. Its current access providers are `tailscale` and `local`; `proxy-header` is future work. An outbound request to a notification provider does not require opening an inbound port or making the console public. A remote phone cannot use a local-only console to subscribe without a suitable reachable deployment.

## Events, attention, and controls

Offer global defaults and overrides in each project's Settings. Include a separate rule for inbox items with no project. Every rule selects kinds, destinations, content mode, batching, and quiet hours. Everything is off until the owner enables a destination.

| Kind | Trigger | Recommended initial choice |
|---|---|---|
| Inbox message | A new message addressed to `owner`, excluding messages belonging to a request | On |
| Owner request | A request first enters `at_owner`, including escalation | On |
| Launch approval | An approval first becomes pending for the owner | On |
| Coordinator notice | Selected operational events: queued launch expired, session failed, standing role restart exhausted | Off; opt in per project |

Keep notification delivery separate from message admission and request state. Persist an outbox record in the transaction that makes an eligible event visible. Deduplicate by source ID, transition, and destination. Never infer owner attention from `admitted`, a WebSocket connection, or a visible browser tab.

**Suppress work already seen.** Inbox `read_at` is the current starting point. Add an explicit owner-view acknowledgement for requests and approvals in the future spec. Mark it only after the relevant detail is displayed in a foreground console view. Acknowledging attention does not answer or close anything. Check attention and final state just before dispatch and every retry. An answered, canceled, expired, closed, or seen item produces no new alert. A notification accepted by a provider cannot reliably be recalled; document that race.

**Batching.** Recommend a 15-second initial collection window, grouped by project and kind, with at most one batch per destination per minute. Let the owner select immediate delivery for requests and approvals. Show a count and at most three short entries; link to the filtered inbox or Approvals view. Further notices join the next batch. No repeated reminders in the MVP.

**Quiet hours.** Optional, off initially, with an explicit IANA time zone and overnight intervals. Hold notifications until the interval ends; then send one digest of items still unseen and actionable. Recheck across restarts and daylight saving changes. No urgent bypass unless the owner enables it for requests and approvals. Bound the outbox to seven days; expire stale work rather than flooding the phone after a long outage.

## Content and privacy

The default is one short line: `example · reviewer · request · Review the deployment plan`, plus a console link. Derive the first line from the already-redacted stored message or request question; strip control characters, escape provider markup, and truncate the complete preview to 240 Unicode characters. Do not send attachments, terminal output, full prompts, transcripts, answer options, or approval actions.

Offer **Private alert** per destination: `A message is waiting in CodeATC`, without project, sender, kind, or preview. Use only the configured console root as its link. Offer omission of the link as well, since even a private hostname is metadata. A batch in this mode carries no item details. Label the content preview before saving and explain which service receives it.

A console link has no token or capability. Use the deployment's configured canonical HTTPS base URL and existing `#/inbox` or `#/approvals` routes, optionally with existing project filters. Never derive a destination link from agent text or an untrusted request Host. Restore only validated same-origin navigation after sign-in. Notification links cannot bypass Tailscale. Disable link previews where the provider supports it, and never make a private console reachable to satisfy an unfurl bot.

For hosted channels, the provider receives the content we send unless the channel explicitly encrypts it end to end. Private alert limits that disclosure; TLS alone does not hide text from the recipient service. The phone's lock-screen policy and the channel's own mobile notification settings still apply. Provider acceptance means accepted for delivery, not displayed or read.

## Channel comparison

Here, **no-app path** means no developer app or bot registration; installing a phone client and having its account can still be required. **Off tailnet** also assumes internet connectivity and the destination app's own sign-in and notification permission. It never means the linked console is accessible.

| Channel | Setup effort | No-app path | Existing-app path | Off tailnet | Privacy boundary | Recommendation |
|---|---|---|---|---|---|---|
| Web Push | Low, per device | Installed CodeATC app; grant permission | Existing installation subscribes | Yes, self-contained push | Encrypted payload; push service sees metadata | Primary |
| ntfy.sh | Low | Phone app and topic; account for protected access | Reuse topic and token | Yes | Hosted server sees text | MVP alternative |
| Self-hosted ntfy | Medium | Run server and install phone app | Reuse instance/topic | Conditional; iOS fetch needs reachable server | Own server; upstream wake-up metadata on iOS | MVP adapter, explicit caveat |
| Pushover | Low/medium | Email gateway via SMTP; API requires application registration | Reuse application token and user key | Yes | Hosted service sees normal API text | N3 direct API |
| Gotify | Medium | No external developer registration; create local application | Reuse application token | Only with reachable Gotify server; Android client | Own server sees text | N3 self-hosted option |
| Telegram | Medium | No direct API path without a bot | Reuse bot token and chat ID | Yes | Telegram bot chat is not a Secret Chat | MVP for existing users |
| Discord | Low | Channel incoming webhook | Reuse webhook; no bot token needed | Yes | Discord and channel members see text | MVP; easiest chat setup |
| Slack | Medium | Paid Workflow Builder webhook trigger | Enable incoming webhook on existing app; bot-token path later | Yes | Slack and destination members see text | MVP incoming webhook; label app requirement |
| Google Chat | Low if eligible | Space webhook on eligible Workspace account | Reuse space webhook; full Chat app later | Yes | Google and space members see text | MVP for eligible Workspace users |
| Microsoft Teams | Medium | Workflows webhook in eligible tenant | Reuse workflow URL; existing bot requires separate proactive messaging | Yes | Microsoft and chat/channel members see text | Later, workflow-specific format |
| Matrix | Medium/high | Dedicated normal account, room, access token | Reuse bot account/token and room | If homeserver and push path are reachable | Plain room server sees text; encrypted room needs full E2EE client | N3 unencrypted rooms |
| Email | Low if SMTP exists | SMTP account/relay, no developer app | Reuse relay credentials | Yes, through mail provider | Mail servers and mailbox see text | N3 STARTTLS relay |
| Signal | High | Unofficial self-hosted linked-device bridge | Reuse maintained bridge | Yes, once bridge sends to Signal | Bridge sees text; Signal leg encrypted | Document bridge later |
| WhatsApp | High | Third-party relay only, extra trust | Existing Meta app/number/token/templates | Yes | Business integration or relay receives text | Bridge later; no native MVP |
| Signed JSON webhook | Medium | Own automation endpoint, no vendor app | Reuse Home Assistant, n8n, or bridge | Depends on downstream sender | Endpoint operator sees selected text | MVP escape hatch |

## Owner setup and delivery by channel

The following procedures describe what an implementation would ask the owner to supply. Treat destination URLs, routing identifiers, credentials, and subscription records as sensitive. All tokens and complete webhook URLs use the secret storage below. Costs and account limits can change; the linked vendor pages govern enrollment.

### Web Push to the installed app

Connect the phone to the console, sign in over trusted HTTPS, install CodeATC, then press **Enable on this device** and allow notifications. Android Chrome supports this model. On iOS/iPadOS 16.4+, use the Home Screen web app and request permission from a user gesture. No Apple developer membership is required. Existing installations use the same button. See [WebKit's release documentation](https://webkit.org/blog/13966/webkit-features-in-safari-16-4/) and [Google's subscription guide](https://web.dev/articles/push-notifications-subscribing-a-user).

A tailnet HTTPS name with a certificate trusted by the phone is a secure context; a private network name alone is insufficient. This follows the secure-context requirement in the [Push subscription API](https://developer.mozilla.org/en-US/docs/Web/API/PushManager/subscribe). Subscription requires reaching that origin. Store each device's push endpoint, `p256dh` and `auth` subscription data, and an installation-wide VAPID private key. The public VAPID key goes to the browser. Send an encrypted Web Push payload to the subscription endpoint with VAPID authentication; provider limits vary, so handle 429 and remove subscriptions on 404/410. There is no universal fixed send quota to promise.

**Delivery does not require the phone on the tailnet or a live console cookie.** The browser's push service delivers it and wakes the worker. Put the display text and validated console route in the encrypted payload; do not fetch the private API in the `push` handler. The `notificationclick` handler focuses or opens the console, which may show offline or sign-in. No per-message service fee is specified in these browser guides. Push services see routing/timing metadata, not the encrypted body. See [Google's push architecture](https://web.dev/articles/push-notifications-overview).

### ntfy: hosted and self-hosted

Install the ntfy Android or iOS app, choose a server and topic, and subscribe. In CodeATC, enter that topic URL and an optional access token. Existing users reuse a topic/token. Publishing needs no developer app; an unprotected hosted topic can work without an account, but its name is a bearer-like secret, not access control. Recommend an account with protected topic reservation, or self-hosted ACLs and separate read/write credentials.

POST text to `https://ntfy.sh/<topic>` or the owner's instance, with a title and click URL in headers and optional Bearer token. The hosted free limit documented is 250 messages/day; default server throttling has a 60-request burst and refills one request per five seconds. Paid hosted tiers change limits; self-hosting adds hosting costs. ntfy receives and may cache text. See [publishing and limits](https://docs.ntfy.sh/publish/) and [phone subscriptions](https://docs.ntfy.sh/subscribe/phone/).

For self-hosted iOS instant delivery, configure `upstream-base-url`; the upstream receives a topic-URL hash and message ID, then the phone fetches content from the origin server. Off-tailnet access to a tailnet-only origin fails: a generic “New message” popup may appear, but not the content. Without upstream forwarding, delivery can be delayed for hours. Android also needs connectivity to its self-hosted delivery path. For reliable off-tailnet content, use ntfy.sh or a separately reachable ntfy server, keeping CodeATC private. See [iOS configuration](https://docs.ntfy.sh/config/#ios-instant-notifications).

### Pushover

Create a Pushover account, install its phone app, obtain the user key, and register an application for its API token. Existing users reuse both. POST form fields `token`, `user`, `message`, and optional `title` and `url` to `https://api.pushover.net/1/messages.json`. Store token and user key as secrets. Normal API sends disclose the selected text to Pushover; do not claim E2EE unless its separate optional encryption mechanism is implemented. See [API](https://pushover.net/api).

The phone receives through Pushover off-tailnet and without CodeATC sign-in. Individual clients cost USD 4.99 once per platform after a 30-day trial; 10,000 messages/month are included per account, shared across its applications. Observe quota headers and avoid parallel flooding. A no-registration alternative is Pushover's email gateway through an SMTP sender; it is not the direct API path and adds mail delivery dependencies. See [pricing](https://pushover.net/pricing) and [email gateway](https://support.pushover.net/i29-e-mailing-notifications-to-your-devices).

### Gotify

Run a Gotify server with TLS, create a user and an application in its web UI, and install/configure the Android client. Reuse an existing application's token if available. No external app registration is needed, but a local Gotify application is. POST `/message` on that server using `X-Gotify-Key` and `message`, `title`, and `priority`. Store URL/token. The owner hosts the text and pays hosting costs; the send guide gives no fixed hosted-service quota. See [setup](https://gotify.net/docs/) and [sending](https://gotify.net/docs/pushmsg).

Gotify's server/client connection must be reachable by the phone. Tailnet-only Gotify does not solve off-tailnet Android delivery. Do not advertise official iOS parity: the documented official mobile client is Android. This makes it a later option rather than the default phone solution.

### Telegram

Have a Telegram account and phone client. Ask BotFather to create a bot, retain its token, open the bot conversation, and send `/start`. Obtain the destination chat ID from `getUpdates`, then enter it and the token. Existing users reuse their bot/chat; if a bot already has a webhook or polling consumer, obtain the ID from that integration instead of disrupting it. See [BotFather tutorial](https://core.telegram.org/bots/tutorial) and [bot FAQ](https://core.telegram.org/bots/faq).

POST `https://api.telegram.org/bot<token>/sendMessage` with JSON `chat_id`, `text`, and link-preview suppression. Store token and chat ID; redact the entire request URL from errors because the token is in its path. No inbound webhook is required for sending. Normal low-volume bot sending is free; avoid more than one message/second per chat, 20/minute per group, or about 30/second broadcast, and honor `retry_after`. Paid broadcasting is unnecessary here. See [API](https://core.telegram.org/bots/api).

Telegram delivers to its signed-in phone app off-tailnet. Bot conversations are cloud chats rather than end-to-end encrypted Secret Chats; use Private alert for sensitive projects. See [Telegram chat types](https://telegram.org/faq#q-how-are-secret-chats-different).

### Discord

Create or choose a private server/channel. With Manage Webhooks permission, open channel settings, Integrations, create a webhook, and copy its URL. Install/sign into Discord on the phone and enable notifications for that channel. No developer app or bot is needed. Existing integrations reuse their channel webhook. See [webhook setup](https://support.discord.com/hc/en-us/articles/228383668-Intro-to-Webhooks).

POST the complete secret webhook URL with JSON `content` and `allowed_mentions: {"parse": []}`; use `wait=true` for a confirmed response. Discord limits content to 2,000 characters. Use returned rate-limit headers and 429 `retry_after`, not a hard-coded folklore quota. No paid subscription is identified as a webhook prerequisite. Discord and channel members receive the text; delivery uses Discord's mobile app off-tailnet. An existing bot can instead POST `/api/v10/channels/{channel.id}/messages` with its bot token and channel permissions, but the webhook avoids that wider credential. See [webhook API](https://docs.discord.com/developers/resources/webhook) and [rate limits](https://docs.discord.com/developers/topics/rate-limits).

### Slack

**Incoming webhook:** create a Slack app in the workspace, enable Incoming Webhooks, choose Add New Webhook to Workspace, authorize a destination channel, and copy the URL. Workspace approval can be required. An existing app can enable the same feature; no new app is necessary then. POST the secret URL with JSON `text`. This is an app integration, not an app-free webhook. It is not documented as paid-only, but workspace app restrictions apply. See [incoming webhooks](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/).

**No developer app:** on a paid plan, use Workflow Builder, choose a webhook trigger, define text variables, add a Send a message step, publish, and copy the generated secret URL. POST matching JSON variables. Admins can restrict this feature; the workflow payload differs from incoming webhooks. Document it through a bridge initially. See [workflow eligibility](https://slack.com/help/articles/17542172840595-Build-a-workflow--Create-a-workflow-in-Slack) and [external webhook setup](https://slack.com/intl/en-gb/help/articles/360041352714-Build-a-workflow-that-starts-outside-of-Slack).

**Existing bot:** later accept its token and channel ID, require `chat:write` and destination access, and POST `https://slack.com/api/chat.postMessage` with Bearer auth, `channel`, `text`, and `unfurl_links: false`, `unfurl_media: false`. Check JSON `ok`, not HTTP status alone. See [method](https://docs.slack.dev/reference/methods/chat.postMessage/).

Slack and channel members see text. The phone receives through Slack off-tailnet; channel/mobile notification preferences still govern alerts. Pace incoming-webhook and message sends at one/second per channel and honor 429 `Retry-After`; workflow-trigger limits differ. Store webhook URLs or bot tokens as secrets. See [rate limits](https://docs.slack.dev/apis/web-api/rate-limits/).

### Google Chat

Use an eligible Google Workspace Business or Enterprise account with Chat and administrator permission to use incoming webhooks. In a desktop browser, open a space, Apps & integrations, Add webhooks, name it, and copy the URL. A consumer Gmail account is not the documented webhook path. No Google Cloud app is required. Reuse an existing space webhook where available.

POST `https://chat.googleapis.com/v1/spaces/<space>/messages?key=<key>&token=<token>` with JSON `text`. Treat the whole URL as a secret. All webhooks in a space share one message/second. Existing full Chat apps can use `spaces.messages.create` with their own authorization, but that adds credential lifecycle and app permissions; prefer their space webhook for the MVP. Workspace subscription costs apply, with no separate per-webhook fee stated in the guide. Google and space members see text, and the Chat phone app can notify off-tailnet. See [vendor setup, prerequisites, and limits](https://developers.google.com/workspace/chat/quickstart/webhooks) and [authenticated app sending](https://developers.google.com/workspace/chat/create-messages).

### Microsoft Teams

Use a tenant/account with Teams, Workflows, and an eligible Power Automate entitlement; administrator policies can disable them. Create a workflow using **When a Teams webhook request is received**, choose the target chat/channel, authenticate its Teams connection, save, and copy the URL. Add a co-owner so the flow does not become orphaned. Reuse an existing workflow rather than assuming an existing Teams bot token fits this endpoint. See [workflow setup](https://learn.microsoft.com/en-us/microsoftteams/platform/webhooks-and-connectors/how-to/add-incoming-webhook).

POST the secret workflow URL with its expected Adaptive Card JSON envelope. For the simplest outbound sender select **Anyone**, making the URL itself a credential; tenant-restricted modes need an Entra authentication token. Store URL and any authentication material. Limits follow the Power Automate performance profile and connector actions; do not apply the old connector's four/second limit to Workflows. Licensing and tenant policy determine cost. See [current connector authentication and throttling](https://learn.microsoft.com/en-us/connectors/teams/).

Microsoft and destination members see text; Teams mobile can notify off-tailnet. Defer native support until its workflow format and account requirements have dedicated setup validation. Existing proactive bot messaging is a separate integration, not webhook reuse.

### Matrix

Choose a homeserver, create a dedicated account, join/invite it to a room, and obtain a client access token. Existing bot users reuse that account/token and room ID; no developer app registration is needed. PUT `/_matrix/client/v3/rooms/{roomId}/send/m.room.message/{txnId}` with Bearer auth and JSON `msgtype: "m.text"`, literal `body`, escaped HTML alternative, and empty `m.mentions`. Store server URL, token, and room ID; use a stable transaction ID for retries. A 429 can include `retry_after_ms`. Hosting/provider costs and quotas vary. See [client-server API](https://spec.matrix.org/latest/client-server-api/).

An unencrypted room exposes text to participating servers and members. An encrypted room requires an E2EE-capable client with device keys and encryption/session handling; a plain HTTP sender cannot claim that property. Phone delivery depends on homeserver reachability, client push configuration, and any push gateway. A private tailnet-only homeserver is not an unconditional off-tailnet solution. See [push gateway model](https://spec.matrix.org/latest/push-gateway-api/). N3 supports dedicated unencrypted rooms through the client-server API; encrypted rooms still require a maintained E2EE-capable client or bridge.

### Email through SMTP

Choose an SMTP relay, authorized From address, and recipient mailbox. N3 takes a `smtp://host:port` endpoint, username, app password, sender, and one recipient mailbox. Existing mail integrations reuse their relay. N3 sends multipart plain text and escaped minimal HTML through authenticated submission with required STARTTLS (default port 587). Implicit TLS and OAuth are outside this sender contract. Never silently fall back to plaintext. Store SMTP credentials as secrets; addresses are private configuration. See [TLS submission standard](https://www.rfc-editor.org/rfc/rfc8314).

Phone delivery uses the mailbox's app, independently of CodeATC sign-in or tailnet. Mail servers and mailbox accessors see text; ordinary SMTP is not end-to-end encrypted. Fees, authentication, quotas, and push latency belong to the selected relay, not SMTP itself. As a concrete existing-account example, [Google documents SMTP settings, account requirements, and daily limits](https://knowledge.workspace.google.com/admin/gmail/send-email-from-a-printer-scanner-or-app). Retry temporary SMTP 4xx; stop on permanent 5xx. Email remains less predictable for urgent attention.

### Signal and unofficial relays

Signal's [published developer documentation](https://signal.org/docs/) is protocol/library documentation, not an official hosted bot-send API. `signal-cli` explicitly describes itself as unofficial. For an owner-operated bridge, install and maintain `signal-cli` or `signal-cli-rest-api`, link it as a device from the phone, and protect its persistent account keys. Keep receiving regularly and update promptly as Signal changes. Existing bridge users reuse that linked device. See [signal-cli](https://github.com/AsamK/signal-cli) and [REST bridge setup](https://github.com/bbernhard/signal-cli-rest-api).

The REST wrapper accepts POST `/v2/send` with `number`, `recipients`, and `message`. Put an authenticated local proxy or automation adapter in front of it; do not expose an unauthenticated sending endpoint. CodeATC stores only the bridge destination/authentication, not Signal account keys. There is no official bot API rate contract; handle bridge failures and service throttling conservatively. Self-hosting costs and maintenance remain the owner's. The bridge sees plaintext before Signal encrypts delivery to its normal phone app, which works off-tailnet.

CallMeBot advertises a no-app personal relay: authorize its contact in Signal, obtain an API key, then GET `https://signal.callmebot.com/signal/send.php` with `phone`, `text`, and `apikey` query parameters. Its [Signal instructions](https://www.callmebot.com/blog/free-api-signal-send-messages/) describe the service; availability was not tested and no dependable rate/SLA guarantee was established. This introduces another plaintext processor, phone-number disclosure, credentials in request URLs, and dependence on an unofficial integration. Do not make it a built-in or recommended default.

### WhatsApp Cloud API and relays

The official path requires developer registration, a Meta app with WhatsApp, a business portfolio/account, a sending number, an access token with messaging permission, and recipient opt-in. A test number/token is not durable production setup. Existing owners reuse their approved app, number ID, persistent credentials, and templates. See [Meta setup](https://developers.facebook.com/documentation/business-messaging/whatsapp/get-started).

POST `https://graph.facebook.com/<version>/<phone-number-id>/messages` with Bearer auth, `messaging_product: "whatsapp"`, recipient `to`, and a message/template object. Store token, number ID, destination, and template references. Plan for approved templates for unsolicited alerts outside the 24-hour customer-service window; arbitrary free-form alerts cannot be assumed there. Meta's current [service-message guide](https://developers.facebook.com/documentation/business-messaging/whatsapp/messages/send-messages) states the window rule. Pricing is per delivered message according to category and recipient market, with exceptions; account throughput and messaging limits also apply. See [pricing](https://developers.facebook.com/documentation/business-messaging/whatsapp/pricing) and [platform limits](https://developers.facebook.com/documentation/business-messaging/whatsapp/about-the-platform).

WhatsApp mobile receives off-tailnet; the business sender/bridge processes our selected text. CallMeBot's [personal WhatsApp relay](https://www.callmebot.com/blog/free-api-whatsapp-messages/) avoids app creation by authorizing its contact, receiving an API key, then using `https://api.callmebot.com/whatsapp.php` with `phone`, `text`, and `apikey` query parameters. It advertises free personal use, not a production SLA. The relay sees text and phone number; URLs can leak through logs. No reliable quota was verified. Keep official Cloud API or unofficial relays behind a separately operated bridge, with their trust and terms clearly disclosed.

### Generic signed JSON webhook

Let the owner supply an HTTPS URL and a signing secret, optionally a separate authorization credential. Reuse any owned automation endpoint. POST a versioned JSON envelope with `id`, `occurred_at`, `kind`, `project`, `sender`, `title`, `body`, `url`, and `count`; Private alert omits identifying fields. No external account or developer app is required by CodeATC. Costs, throughput, mobile delivery, and text disclosure depend on that endpoint and its downstream services. Default to at most one request/second per destination.

Propose `X-CodeATC-Id`, `X-CodeATC-Timestamp` (Unix seconds), and `X-CodeATC-Signature: v1=<hex>` containing HMAC-SHA256 over `<timestamp>.<exact request body bytes>`. The receiver verifies in constant time, rejects timestamps outside five minutes, and deduplicates IDs for at least the retry window. Sign each retry with its current timestamp and the same delivery ID. TLS protects transport; HMAC authenticates the request, not its confidentiality. Use an established crypto library, never custom primitives.

For [Home Assistant](https://www.home-assistant.io/docs/automation/trigger/#webhook-trigger), create a POST webhook automation and route it to the phone notification action. Its webhook ID is a secret; default local-only access can work when the console shares that network. For [n8n](https://docs.n8n.io/integrations/builtin/core-nodes/n8n-nodes-base.webhook/), publish a production Webhook node workflow and map fields to its sender. Neither endpoint automatically implements this proposed signature protocol: verify it in an adapter/proxy before forwarding.

An [Apprise API server](https://github.com/caronc/apprise-api) has its own contract: save destinations there and POST `title` and `body` to `/notify/{KEY}`. The generic CodeATC envelope is not a drop-in Apprise payload. Use an adapter that verifies HMAC and translates it; leave service URL credentials at Apprise. Document this path rather than claiming compatibility with arbitrary webhook schemas.

## Secret storage and outbound security

Today's [security spec](../specs/security.md#secrets-in-data) keeps bootstrap secrets in a mode-0600 environment file and stores digests for owner sessions, join grants, and machine authentication. Runtime settings hold no secrets. [internal/console/access](../../internal/console/access/access.go), [internal/console/auth.go](../../internal/console/auth.go), and [internal/console/daemon.go](../../internal/console/daemon.go) implement those authentication boundaries. There is no existing general-purpose encrypted runtime credential store to reuse. A one-way digest cannot send a webhook or authenticate to an external API.

**Proposed change, subject to N5:** introduce an owner-only destination store and an encrypted secret store. Use a standard authenticated encryption implementation such as AES-GCM, with a fresh nonce per write and the destination ID/provider/version as associated data. Keep a versioned master key outside the database, in a 0600 file inside the protected 0700 console data directory, optionally injected by the service manager's credential facility. Generate it locally; never derive it from the owner token hash. Back up and restore the key separately, define rotation/re-encryption, and fail closed when the key is missing. Reuse the existing file-permission and bootstrap-secret conventions, not a plain runtime setting.

Encryption protects a database-only backup leak; it does not protect against an agent or administrator running as the console's OS user and reading both key and database. Preserve that explicit existing trust-model limitation. Do not put credentials into session briefs, tool results, desired state, events, metrics, browser storage, or logs. Store the VAPID key and subscription records under the same protection.

Require the existing owner session, access-provider gate, and exact Origin check for destination creation, replacement, deletion, subscription registration, and Test. No daemon/MCP route reads or changes destinations. After saving, return only a label, provider, and “configured” indicator; never return the full URL/token again. Offer replacement and revocation, not reveal/copy. Do not expose URL paths, query strings, or recipient IDs in summaries. Account secrets must also be scrubbed from HTTP client errors, proxy traces, and provider response bodies.

Outbound URLs are an SSRF surface. Fixed-provider adapters build endpoints internally. Browser-supplied Web Push subscription URLs also need provider-host allowlisting and connection-time address validation; an authenticated subscription request must not turn the console into an arbitrary URL fetcher. Generic endpoints and custom ntfy hosts require an explicit owner-approved host/port; refuse URL userinfo and fragments, unsafe schemes, metadata addresses, and redirects. Validate resolved addresses at connection time, including IPv6, and do not follow redirects with credentials. Private LAN/loopback destinations need a separate explicit per-host opt-in for owned bridges; cloud metadata destinations stay refused. Bound request/response sizes and timeouts, verify TLS certificates, and do not execute a shell command or fetch an agent-supplied attachment/link.

## Delivery, settings, and cost

A small console-owned worker claims durable outbox jobs; nothing sends from `atcd`. Persist source references rather than copying message bodies into the outbox. Store a fixed encrypted payload only once a batch is ready, and purge it with the job. Keep SQLite and Postgres behavior equivalent. Notification failure never rolls back a message, approval, or answer.

Use a ten-second request timeout and retry transient transport failures, 429, and 5xx with jittered exponential backoff starting at five seconds, capped at one hour. Honor a longer valid `Retry-After` or provider retry interval. Stop after eight attempts or 24 hours, whichever comes first; a quiet-hours hold does not count as an attempt. Provider-specific permanent errors stop delivery: revoked credentials, invalid destination, or Web Push 404/410. An HTTP 2xx is insufficient for APIs such as Slack that also return an application error. A lost acknowledgement can produce duplicate phone alerts; generic webhook IDs, Matrix transaction IDs, and stable Web Push notification tags reduce duplicates where supported. Do not promise exactly-once delivery.

The owner's **Settings → Notifications** lists devices and destinations, enable switches, content previews, kinds, batching, quiet hours, last result, and **Test** per channel. A project has an inherited Notifications section with explicit overrides. Show prerequisite hints, including Slack's app requirement, Chat's Workspace requirement, and self-hosted reachability. The Test button sends a fixed synthetic line and configured console link, never a real inbox preview; rate-limit it and record the result. Removing a Web Push device revokes its server subscription independently of sign-out. Explicit sign-out offers “also stop notifications on this device”; shared-device users must be able to revoke it.

A 30-day owner-only delivery log records delivery ID, source kind/reference, destination label, time, attempts, status (`held`, `skipped_seen`, `accepted`, `retrying`, `failed`, `expired`), HTTP status, and a bounded internal error code. It records no destination URL, recipient, text, token, raw request, or raw provider response. Show pending/failed counts in Settings; do not notify through a failed channel about its own failures. Test success proves provider acceptance only.

Database cost is one outbox insert per eligible source/destination, one bounded claim/update per attempt, and a bounded delivery record. Configuration writes occur only on edits, attention acknowledgements only on actual views. No polling of inbox bodies, new daemon heartbeat traffic, or recurring provider subscription is required. The worker sleeps until a due job or event; startup recovers pending jobs. Apply per-destination rate limits before provider limits, and cap queued jobs to prevent an agent's notices from causing unbounded cost.

## Libraries and compatibility

Prefer a shared internal `Sender` interface with a handful of small HTTP senders and a maintained Web Push implementation. Centralize URL validation, secret handling, rendering, pacing, and retries. The provider adapter returns a sanitized result and optional retry delay; it does not own the durable queue. Do not implement Web Push encryption or VAPID signing from scratch.

| Option | Interface and coverage | Maintenance evidence on read date | License and fit |
|---|---|---|---|
| [containrrr/shoutrrr](https://github.com/containrrr/shoutrrr) | Go, multiple services through URLs such as `slack://` and `discord://`; inspired by Apprise | [Release page](https://github.com/containrrr/shoutrrr/releases) still marks v0.8.0 latest; old dependency/toolchain notes warrant a fresh maintenance and provider audit before adoption | MIT; compatible with Apache-2.0 with notices. Convenient URL import, but not our delivery/security policy |
| [nikoksr/notify](https://github.com/nikoksr/notify) | Go service constructors and receivers; not one universal notification-URL parser | [v1.6.0 release](https://github.com/nikoksr/notify/releases) includes dependency/tooling updates; project warns external services can break reliability | MIT; compatible with notices. Useful breadth, but brings provider SDK/dependency lifecycle |
| [Apprise](https://github.com/caronc/apprise) and [Apprise API](https://github.com/caronc/apprise-api) | Python notification URL parser behind an optional separately operated HTTP server | [v2.4.0 release](https://github.com/caronc/apprise/releases), December 6, shows new integrations and fixes | Both BSD-2-Clause; compatible with notices. Keep optional bridge, avoiding Python in the Go console |
| Small native senders | Explicit typed settings for the MVP and generic JSON | CodeATC owns vendor contract updates and tests | Repository Apache-2.0; few dependencies, direct control of errors and secrets |

Shoutrrr being inspired by Apprise does **not** guarantee matching schemes, parameters, escaping, service coverage, or semantics. Do not label its parser “Apprise compatible.” Do not accept arbitrary Apprise URLs in native settings. An Apprise API bridge is the compatibility boundary; it parses its own URLs. A later import feature needs a declared supported subset and cross-parser fixtures. License compatibility does not remove attribution requirements or replace a transitive-dependency audit. Release activity is evidence, not a maintenance guarantee; recheck exact versions and advisories when implementing.

## MVP, later work, and acceptance

The MVP includes Web Push, ntfy, Discord, Telegram, Google Chat, Slack incoming webhooks, and generic signed JSON. They cover the installed app, a dedicated notification client, common existing chat accounts, and arbitrary automation. They send outbound only. Typed setup forms avoid asking users to learn a notification URL dialect. Default to Web Push; offer ntfy.sh when the owner wants a separate client, or Discord when already using it. Google Chat is appropriate only for an eligible Workspace owner.

N3 adds Pushover, SMTP with STARTTLS, Gotify, and unencrypted Matrix rooms. Teams Workflows and Slack bot-token/workflow-specific senders remain later work. Their accounts, formats, connectivity, or client state add setup beyond the initial coverage. Document owner-operated Signal/WhatsApp bridges later, with their key custody and service terms. No built-in personal relay, account signup, inbound reply handler, or remote approval action belongs in the MVP.

Before implementation, resolve the decisions below and update the affected specs first, including a new notification data/API contract, schema changes, canonical URL, attention acknowledgement, secret rotation/backup, SSRF policy, and retention. This documentation task adds no migration or product code.

Acceptance must cover these independent guarantees:

1. Real Android Chrome and iOS 16.4+ Home Screen subscriptions over trusted tailnet HTTPS; receive while off-tailnet and signed out, then tap through offline/reconnect/sign-in. Record OS/browser versions and screenshots. Verify worker updates preserve subscriptions without caching private pages.
2. Real opt-in test destinations, supplied by the owner in a later task, for each shipped adapter; no production message during development. Test protected ntfy topics and iOS origin-fetch failure separately from Web Push.
3. Fake HTTP endpoints for payload escaping, signatures, clock skew/replay, 429, `Retry-After`, timeouts, 5xx, permanent errors, revoked endpoints, application-level errors, and credential-free logs.
4. SQLite and Postgres restart recovery, claim races, duplicate source events, batching, quiet hours across daylight saving changes, deletion/revocation, and bounded retention.
5. Read before initial dispatch or retry, closed request/approval, no request/inbox duplicate, and a read concurrent with provider acceptance. Verify the documented race, not an impossible recall guarantee.
6. Owner/Origin enforcement, daemon denial, secret replacement, database-only backup disclosure, key loss/rotation/restore, DNS rebinding/redirect/metadata refusal, and explicit private-bridge host permission.

## Owner decisions

The owner accepted all nine recommendations as written on 2026-12-24. Each recommendation below is the accepted decision.

1. **N1 — Which channels ship first?** Accepted: the seven MVP channel types above, counting Web Push and generic webhook; one primary destination with explicit optional fan-out. Do not require configuring any chat service.
2. **N2 — What alerts initially?** Accepted: inbox messages, requests entering `at_owner`, and pending launch approvals. Operational notices are opt-in per project; no coordinator-only requests or recurring reminders.
3. **N3 — How much text leaves the console?** Accepted: the 240-character short preview plus link, with an explicit preview during setup and Private alert offered alongside it. No attachments or actionable approval buttons.
4. **N4 — How much interruption?** Accepted: a 15-second collection window, at most one batch/minute/destination, optional immediate decisions, and quiet hours off until configured. Unseen-only digests follow quiet hours.
5. **N5 — Where do recoverable secrets live?** Accepted: authenticated encryption in the database, a separately protected versioned local master key, separate key backup, and no reveal after saving. Accept that same-OS-user access remains outside this protection.
6. **N6 — What happens at sign-out?** Accepted: retaining device subscriptions so alerts work signed out, with an explicit stop-on-this-device choice and a device revocation list.
7. **N7 — Which integration implementation?** Accepted: small typed HTTP senders and a maintained Web Push package, with Apprise through an optional external adapter. Do not adopt a universal URL parser in the MVP.
8. **N8 — Signal and WhatsApp?** Accepted: documentation for owner-operated bridges later. No built-in CallMeBot or other hosted personal relay; official WhatsApp is disproportionate for personal inbox alerts.
9. **N9 — Delivery and privacy retention?** Accepted: an eight-attempt/24-hour retry window, seven-day maximum quiet-held jobs, a 30-day metadata-only log, and explicit owner host permission for private bridges. Keep the console private and require a canonical URL for notification links.
