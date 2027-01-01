# X127 Work page: a request asked just after a read reached the view late; the owner strip's choice survived a redraw badly

Branch `fix/x127-owner-blockers-pg`. Spec: work.md ("Sessions on an item", "Owner requests on an item", "Owner items").

## Scope

`TestOwnerBlockersOnTheWorkPage` failed now and then under load (CI16: the page showed no items, or an owner request never appeared). The causes were in the product:

1. **A wake inside the sessions interval was dropped.** The work stream reads the project's sessions and requests when a change wakes it, at most every `SessionsEvery` (5 seconds). A wake inside that interval returned without reading and was never retried. X127 first fixed this with a timer per wake; main fixed the same throttle separately (CI16, `21d6fcca`, `hub.readAfter`). The merge keeps main's mechanism, because it remembers which change a deferred read is for and skips the read when another viewer's read already began after that change. The X127 timer is gone.
2. **A wake during a read was lost.** The stream took a new wake channel at the top of each loop, after the read, so a poke that landed while a read ran closed a channel nobody held any more. The stream now takes its first wake before its first read and the next one as it consumes a wake, before reading: a poke during a read causes one more read after it.
3. **The Waiting on you strip kept its choice in the `toggle` event**, which fires after the click's task, and also after `d.open = open` while the strip is being built, and on a strip a redraw has already replaced. Now only the summary's click stores the choice, from the state the click is about to flip. The toggle listener is gone.

## Tests

- `TestTheWorkViewReadsARequestAskedInsideTheSessionsInterval` (X127) and `TestAChangeInsideTheReadIntervalShowsAtItsEnd` (main) (`internal/console/work`): a request committed inside the interval reaches the open view. Both kept.
- `TestAChangeDuringAReadIsReadAfterIt` (`internal/console/work`): a test option (`WithAfterRequestsRead`) holds a read after it reads the requests. The test commits a request and pokes during that read, releases it, and waits for the request on the view. It times out when the wake is taken after the read, and passes now.
- `TestViewersDeferringOneChangeReadItOnce` (`internal/console/work`): eight viewers defer one change inside the interval and read nothing. When the interval ends, exactly one of them reads it. A change after that read is deferred again, not lost.
- `TestOwnerBlockersOnTheWorkPage` (`internal/integration/browser`): a click and a filter redraw in one task leave the strip closed with the preference `closed`. A toggle without a click, on the live strip and on a strip a redraw replaced, leaves the preference unchanged.
