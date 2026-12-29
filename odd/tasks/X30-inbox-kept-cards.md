# X30 Inbox kept cards

Branch: `fix/x30-inbox-kept-cards`. Spec: console-api.md, inbox refresh.

## Scope

Keep inbox cards by message ID and rendered version across Dismiss, live read events and timer refreshes. Normalize unread state to the displayed new marker, omit elapsed age from the replacement signature, and run the view's reads one at a time so a refresh and an older page never drop each other.

## Decisions

The old signature in web/app/messages.js included raw unread state and relative age. A read acknowledgement changed the signature even when the retained new marker made the card look identical. Time passing also replaced unchanged cards. The existing browser identity assertion is unchanged.

A kept card still updates its age text in place, so the age does not freeze. The view's reads run one at a time (LabSelection.reads in web/app/selection.js): a live refresh started while "Older messages" reads used to cancel that page, so the click did nothing (review MUST). Now a refresh waits for the page and then reads every message the view has, a page asked during a refresh follows it, waiting refreshes join, and a filter change drops page reads asked before it.

## Tests

Node web tests: 416 pass, including the reads orderings (a mutation that runs reads concurrently fails 3 of them). On Linux, TestTheOverrideDialogAndTheInboxInABrowser passed the stress gate (20 runs, -race, two loaded CPUs) on SQLite and Postgres, and every browser test of the files that use the inbox passed. No browser tests or timeouts were changed.
