# G53-S1 Inbox

Branch `feat/0016-s1-inbox`. Specs: messaging.md ("Owner inbox"), console-api.md ("Web UI", "Settings", "Messages", "Tests of the UI"), data-model.md ("Settings"), notifications.md ("The unread count outside the page"), demo.md ("Live story"). Slice S1 of proposal 0016 (messaging and approvals).

## Scope

The Inbox becomes a list of conversations beside the open conversation, replacing the page of message cards.

- `web/app/inbox.js` (`LabInbox`) and `web/app/inbox.css`. On a desk (1024 px and wider) one frame holds the list (400 px) and the open conversation; narrower, the list is the page and a row opens `#/inbox/<thread>`, a page of its own with the top bar's back button. The head says how many conversations wait and how many are unread, and holds the search, the project filter, Broadcasts (in the More sheet on a phone) and New message.
- A row: the sender's mark (the role's shape in the project's colour), the handle, the age, the subject (the thread's first line, or a request's question), the latest message without its subject line, the project chip, the item chip (the session's work item), "Waits for you", the file count, and thumbnails of the latest two images. Unread and waiting rows carry a dot at the edge.
- All, Waiting on you and Unread, with counts, and a list menu: select to answer together (the old selection bar, per conversation), Mark all read, All threads.
- The console's notices fold into one digest row, collapsed, last in All, absent from Waiting on you, Unread and a search, with each notice's Reply kept inside.
- The conversation: head with Session, Mark answered and a menu (Dismiss, Open as a thread, Copy link), the project and item, the thread oldest first with the owner's messages at the right, a request's message as one row that links to Approvals, and a composer (attach, text, Send or Cmd+Enter) that replies to the newest message of the session.
- The runtime setting `notices_in_inbox` (Settings → Console, on by default) hides the digest; while it is off the inbox's `unread` (the badge, `POST /v1/inbox/read`'s answer and a Web Push payload's count) leaves the notices out (`store.CountInboxBadge`), and they stay unread.
- The demo's Lumen and Quill workers message the owner with drawn screenshots; the demo's owner replies to the Lumen one, which answers with a second version.

X170's navigation order and X171's notification actions are untouched; X172's `approvals_in_inbox` only decides which messages the inbox route returns, and the Inbox draws what it returns.

## Decisions

- A conversation is the inbox's messages grouped by thread, read from `GET /v1/inbox` 200 at a time; the open conversation reads its thread in full (`GET /v1/threads/{id}`), so its row then shows the thread's first message as the subject. No route changed.
- The Inbox marks read only what the owner opens: a conversation's messages when it opens, the notices when the digest opens. A row in the list only names its messages. The old rule (mark what a card shows) would read every row the list draws.
- Notices hidden by `notices_in_inbox` leave the count but stay unread, so turning the setting on again shows them as they were (the owner's decision: a count must not point at a place that shows nothing).
- Rows are kept across a refresh (`LabPlace.placeChildren`), so a live update keeps the keyboard's focus and a press on an unchanged row.
- File tiles and the viewer belong to S3 (`LabViewer`) and the task chip to S5 (`LabTaskConversation.chip`): the Inbox uses them when they are on the page, and today's `LabFiles.node` and its own item chip otherwise.
- The first draw, before the inbox is read, keeps the conversation the address names; it used to fall back to none and lose `?thread=`.

## Tests

- `node --test web/app/*.test.js`: `inbox.test.js` covers the grouping, counts, filter and search, the digest's rule, the conversation that opens, the reply's target, the address, the snippet, and the read rule (opening a conversation or the digest reads only that). The `?thread=` case fails before its fix.
- Go: `TestNoticesInInboxLeavesNoticesOutOfTheBadge` (store), `TestTheInboxCountLeavesHiddenNoticesOut` (messaging), `TestUnreadCountLeavesHiddenNoticesOut` (notifications); none builds on the base, which has neither the setting nor `CountInboxBadge`.
- Browser (Chrome stable): `TestTheInboxInABrowser` at desk and phone, light and dark; updated for the new page: `TestANoticeOfTheConsoleTakesAReplyInTheInbox`, `TestTheOverrideDialogAndTheInboxInABrowser`, `TestInboxRowKeepsFocusAndPressAcrossARemoval`, `TestMessageLinksOpenInANewTab` (now on the thread page), `TestMessageFileDrawer`, `TestAttachmentPreviewOverflow`, `TestTheUnreadCountShowsOnTheTabAndIcon` (with the setting).

## Not done

- Versions ("v2 of 2"), notes on files and the artifact cards of the prototype are slices S3, S6 and S7.
- A thread's item comes from the sending session's work item until S5 adds `messages.item`.
- Mute thread, from the prototype's menu, has no route and is left out.
