# X127 Work page: a request asked just after a read reached the view late; the owner strip's choice survived a redraw badly

Branch `fix/x127-owner-blockers-pg`. Spec: work.md ("Owner requests on an item", "Owner items").

## Scope

`TestOwnerBlockersOnTheWorkPage` failed now and then under load (CI16: the page showed no items, or an owner request never appeared). Two causes, both in the product:

1. **A wake inside the sessions interval was dropped.** The work stream reads the project's sessions and requests when a change wakes it, at most every `SessionsEvery` (5 seconds). A wake inside that interval returned without reading and was never retried, so a request asked just after a read reached the view only at the next commit or heartbeat (30 seconds in the browser test, which waits for it with a 30 second deadline). The stream now arms a timer for the rest of the interval and reads again when it fires. work.md says so.
2. **The Waiting on you strip kept its choice in the `toggle` event**, which fires after the click's task. A redraw between the click and that event (a snapshot, a filter) rebuilt the strip from the old preference, so the strip showed the old state while the stored preference held the new one. The summary's click handler now stores the choice, from the state the click is about to flip.

## Tests

- `TestTheWorkViewReadsARequestAskedInsideTheSessionsInterval` (`internal/console/work`): a request committed inside the interval, then a poke (a machine revoked, as an ask through the API pokes), reaches the open view. It timed out on `origin/main` and passes now.
- `TestOwnerBlockersOnTheWorkPage` (`internal/integration/browser`) has a new step: the click and a filter redraw run in one task, and the strip must end closed with the preference `closed`. It failed on `origin/main` (the strip stayed open) and passes now. Each viewport of that test took 30 seconds on `origin/main` (the missing read) and takes about 3 seconds now.
