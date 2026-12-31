# X120 An ask's caller, limit and route are read in the transaction that stores it

Branch `fix/x120-request-routing-races`. Spec: owner-requests.md ("Checks", "Limits", "Database cost", "Tests").

## Scope

`postAsk` checked the caller, counted the limit and chose the route (the live coordinator and its generation) before the transaction that stores the request. Another transaction committed in that window was invisible to the ask, and the ask's request was invisible to it:

- **The coordinator ends or `/clear`s.** The end's (or the new generation's) transaction escalates the requests `at_coordinator` it finds, which did not yet include this one. The ask then stored a request `at_coordinator` whose message was addressed to an ended lane or to a generation the coordinator left. Desired state offers only the current generation's messages, so the message stayed `queued`, was never refused, and the `undelivered` escalation never fired: the request waited until it expired, 24 hours by default.
- **The asker ends.** The end's `cancelForAsker` ran before the request existed, so the ask stored an open request of an ended lane, which a coordinator or the owner could answer into a lane nobody reads.
- **Two asks of one lane.** Both could pass the count of 3 open requests (and 10 an hour), so the lane held 4.

The ask's transaction now reads the caller again (refusing `409 lane_ended`), counts the limit again, and decides the route (with the message's size on it). Every write transaction of the store takes the events lock first, so these reads see every end, `/clear` and ask committed before, and any end, `/clear` or escalation committed after sees the stored request. The early checks stay, in the spec's order, as fast refusals. A limit refusal inside the transaction writes the owner's notice after the rollback, in its own transaction, as the messaging guards do.

## Decisions

- No new lock: the events lock every write transaction takes already serializes the ask with the end, the `/clear` and other asks, so moving the reads into the transaction is enough on both SQLite and Postgres.
- The early caller and limit checks are kept rather than moved, so the refusals keep their order (the limit before the attachments' check); the cost is one key read and one indexed count more per ask. The routing moved and is no longer read outside the transaction.
- A `/clear` in the window routes the request to the coordinator's new generation; it is not escalated, since the coordinator can still answer.

## Tests

`internal/console/requests/ask_race_test.go`, from the hunt's proof: a store clock that fires once, on `postAsk`'s own `expiresAt` read, runs another transaction between the early checks and the ask's transaction. All four failed on `origin/main` on SQLite and Postgres and pass with the fix:

- `TestAskRoutedToACoordinatorThatEndsBeforeTheStoreIsEscalated`: the request goes to the owner.
- `TestAskRoutedToACoordinatorThatClearsBeforeTheStoreReachesItsNewGeneration`: the message goes to the new generation.
- `TestAskOfAnAskerThatEndsBeforeTheStoreIsRefused`: `409 lane_ended`, no request stored.
- `TestConcurrentAsksKeepTheOpenLimit`: the fourth ask is refused `429 limit_reached`; the lane holds 3.
