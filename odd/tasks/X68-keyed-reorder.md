# X68 Keyed redraws that remove stale nodes last

Branch `fix/x68-keyed-reorder`. Spec: console-api.md ("Kept nodes").

## Scope

Every list of the console that a refresh draws again from the nodes it kept is placed by one function. The radar's Needs attention reconciler had been the only one that took out the nodes that go before it moved the kept ones (G27 C4's `stayingPlaces` and `placeChildren`); the other lists inserted the wanted nodes first and removed the stale ones afterwards, so each kept node after a removed one moved with `insertBefore`, the focus fell to the page's body and a press held on the node lost its click. This task moves the two functions to `web/app/place.js` (`LabPlace`, with `web/app/place.test.js`) and uses them in:

- the Subscriptions cards of a machine's page (`accounts.js`);
- the tiles of the Health panel (`health.js`, `tileSet`);
- the messages of a session's conversation (`conversation.js`, `reconcile`);
- the chosen sessions of the broadcast composer (`broadcast.js`, `drawChosen`);
- the radar's Items sections and their rows, and its Needs attention rows (`radar.js`, `drawItems` and `drawAttention`);
- the inbox's cards (`messages.js`), found by searching for node moves: `draw` put every kept card back into the list with `replaceChildren`, which detaches and attaches each of them.

The search covered every `insertBefore`, `appendChild` and `replaceChildren` in `web/app`. The other lists are built again from new nodes on each draw (the thread and approval cards, the files list, the radar's option list) or keep their tiles by position and only append or drop the last ones (`stats.js`).

Each view's identity and signature logic is as it was.

## Decisions

`LabPlace` is its own script, loaded after `util.js` in `index.html` and listed in `embed.go`, so the radar and the other views share one copy. The radar reads it when a scope is built, as it reads `LabUtil`.

The inbox's `draw` still captures and restores the owner's focus and scroll; the restore stays for a card that changed and was built again.

## Tests

`node --test web/app/*.test.js`: 446 tests pass; the tests of `stayingPlaces` and `placeChildren` moved from `radar.test.js` to `place.test.js`.

Browser tests (`kept_order_test.go`): one per list, `TestSubscriptionsCardKeepsFocusAndPressAcrossARemoval`, `TestHealthTileKeepsFocusAndPressAcrossARemoval`, `TestConversationMessageKeepsFocusAndPressAcrossARemoval`, `TestBroadcastChosenRowKeepsFocusAndPressAcrossARemoval`, `TestRadarItemRowKeepsFocusAndPressAcrossARemoval` and `TestInboxCardKeepsFocusAndPressAcrossARemoval`. Each focuses a node after the one that goes, redraws, and checks that the same node is in the page and has the focus; then it holds a press on a node after the one that goes while a node of the same size takes its place (so that the pointer stays over the node), and checks that the click lands once and the node is the same. `pressAcross` now compares the radar's square only when the page has a radar.

With the lists' old code, the Subscriptions, Health, Items and inbox tests fail (a lost focus, or a click that never lands). The conversation and the broadcast composer already took out the stale nodes first, so their tests guard that behavior.

The press phase first moves the pointer over the node and waits for the page to settle: a radar row selects its blip when the pointer comes over it, which shows its card and moves the list. The stubs of the page's own requests (the inbox, a conversation, a machine's subscriptions) answer only the view under test and pass the page behind to the real function; the page's inbox badge asks for the count with `API.inbox(1)` and took the stub's answer under load, which the first stress run showed.

The stress gate (`scripts/stress.sh`: 20 runs in a row, `-race`, two loaded CPUs) passed for the six new tests (120 runs) and for `TestARadarPressSurvivesARedraw`, which reaches the changed `pressAcross`. The six new tests and `TestRadarAttentionRowKeepsFocusAndPressAcrossARemoval` also pass in the full Chromium build of the same release as the headless shell, and every radar, Subscriptions, Health, inbox and Work browser test passes.
