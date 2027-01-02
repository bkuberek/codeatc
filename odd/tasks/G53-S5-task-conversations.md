# G53-S5 Task conversations

Branch `feat/0016-s5-tasks`. Specs: messaging.md, work.md, data-model.md, console-api.md, demo.md.

## Scope

Link messages to tracker items through `atc send --item` and MCP `atc_send.item`. A worker's latest progress item supplies the default only in the project, item and generation that reported it; context changes require fresh progress. Explicit items win, and coordinators name items explicitly. Store nullable message items and their immutable send-time project with migration 0063 and its partial index in both dialects, alongside the progress context. Filter Inbox and threads by their first message's item and requests by their exact item, combined with project and other filters.

The Work item sheet begins with decisions, conversations and files, including decided requests and files on replies. Task chips open its project and item through an encoded deep link. The deep link waits for the tracker snapshot before opening the sheet. Attachments use the shared viewer when available and the existing attachment renderer otherwise. The demo sends a worker's review update to the owner so it appears in its task conversation.

## Decisions

Item IDs are local to a project. Task filters and historical chips use the stored project/item pair; cross-project recipients and later lane reassignment cannot move a conversation. General project-only message filters retain their existing behavior. Project objects and project ID/slug strings are accepted by the shared task-chip helper for the independently implemented Inbox and Approvals surfaces.

## Tests

Regression tests cover validation, CLI/MCP forwarding, progress defaults and coordinator exceptions, idempotence, thread-root filters, request filters, task-link encoding and file deduplication. Browser coverage checks a deep link, decisions, threads, file cards, the file viewer, navigation and overflow at desktop and phone sizes in light and dark.

The validation, CLI forwarding and request-filter regressions fail on the base commit. A wire-level reproduction also demonstrates the missing progress default, and the base browser cannot open the item deep link. The browser fixture on the base omits the new message field so it can compile against the old schema.

Checks use Go 1.26.12 under a temporary home. The complete affected store, messaging, requests, CLI, protocol, daemon, demo and integration packages run with the race detector; packages that use the store run on SQLite and Postgres. Web checks include all Node tests, the existing Work browser tests and the new test in Chrome stable and headless Chromium, plus lint and hygiene. All 600 Node tests pass. The stress gate passes all five new tests 20 times each on SQLite and Postgres with the race detector on two loaded CPUs, including the desktop/phone and light/dark browser scenarios.

Review regressions reproduce stale implicit items after project, task and generation changes; duplicate item IDs across projects; cross-project recipients; and historical inbox/chip reassignment. All three top-level reproductions fail before the review fixes. Fresh identical progress reports restore eligibility after a context change. Older-schema migration fixtures temporarily add and remove the new session columns through their existing compatibility helpers, so the migrations still run against their original schemas. The review fixes pass the complete eleven affected store/console/integration packages with the race detector on SQLite and Postgres 16. Four messaging tests, the four-layout browser test and all six affected migration tests each pass 20 loaded race runs on both backends. Chrome stable also passes the existing Work view and sheet coverage on both backends; all 600 Node tests and lint pass.

## Not done

Verification used local, uncommitted migration 0062 placeholders while the preceding parallel migration was unavailable; migration 0062 must land before 0063. The dedicated artifact viewer, Inbox and Approvals redesigns ship in their respective proposal slices. Annotation and file retention changes belong to later slices.
