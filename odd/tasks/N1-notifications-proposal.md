# N1 Notifications proposal

Branch `docs/notifications-proposal`. Specs read: messaging.md, owner-requests.md, security.md, deployment.md, and console-api.md (installed app), alongside the PRD, spec index, plan, and proposals 0004 and 0006.

## Scope

Add [proposal 0007](../../docs/proposals/0007-notifications.md) for owner phone notifications when the phone is off the tailnet or signed out. Research vendor documentation and cite each source with the shared read date of December 24, 2026. No product code, migration, account enrollment, or real notification is part of this task. Existing normative specs remain unchanged pending owner decisions.

## Decisions

Recommend Web Push, ntfy, Discord, Telegram, Google Chat and Slack incoming webhooks, and a generic signed JSON webhook. Describe the other requested channels and their setup, credentials, privacy, costs, limits, and existing-integration paths. Separate receiving an alert from opening a private console link.

Call out self-hosted ntfy's iOS content fetch, Slack's incoming-webhook app requirement, Google Chat's Workspace eligibility, and unofficial Signal/WhatsApp bridge risks. Compare Go notification libraries and an external Apprise adapter without promising URL syntax compatibility.

The console currently uses bootstrap environment secrets and authentication digests rather than a general runtime vault. Propose authenticated encryption with a separately protected key, owner-only configuration, explicit destination permissions, and sanitized delivery records. Define unread suppression, request deduplication, batching, quiet hours, retries, and nine numbered owner decisions for review. These are proposals; implementation must update the affected specs first after acceptance.

## Tests

Relative-link and anchor checks, all 14 channel sections, and all nine numbered decisions pass review. `node --test web/app/*.test.js` passes all 254 tests. `mise x golangci-lint@2.15.0 -- golangci-lint run` reports zero issues. `git diff --check` and the staged hygiene check validate the documentation before committing. Repeat `make hygiene` after the commit and check its exit code, including the private denylist when configured; report that result in the coordinator handoff.

## Not done

No implementation, database migration, UI screenshots, device delivery experiment, or live vendor account test. Go/database/browser integration tests exercise unchanged product behavior and are not notification acceptance evidence. The proposal lists the real-device, adapter, queue, and security checks required before a future implementation ships.
