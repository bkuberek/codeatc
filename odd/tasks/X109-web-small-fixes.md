# X109 Small web UI fixes

Branch `fix/x109-web-small-fixes`. Specs: console-api.md ("Web UI", "The unread count", "Settings", tests of the UI), work.md ("The Work view", "Settings"), notifications.md, owner-requests.md, schedules.md.

## Scope

The low-severity bugs a web UI hunt found in the notification, Settings, request, schedule, role, Work and offline-page code. Each had a failing test on `origin/main` before its fix.

| Bug | Cause | Fix | Test |
|---|---|---|---|
| A double submit of a notification destination creates two | the form's submit never stopped while the POST ran | a `saving` flag; the Save button is off until the call settles, and on again after a refusal | `web/app/small-fixes.test.js` |
| A refused Settings edit and its message vanish on the next refresh | the only guard against a redraw was the field's focus | each form reports whether it holds an unsaved edit (changed Console fields, a worker cap that differs from the saved one); `load()` leaves the page alone while one does | `TestSmallWebFixesInBrowser` |
| "Test connection" can show an earlier test's result | no sequence on the answers | a counter per panel; an answer that is not the latest is dropped | `TestSmallWebFixesInBrowser` |
| A redraw while a request's answer is sent turns its options back on | the lock lived only in the old card's buttons | `state.sending` records the answer in flight; a card drawn meanwhile is drawn locked and answers with the sender | `web/app/small-fixes.test.js` |
| An unparseable worker cap clears the machine's cap | `input.value` is `""` for text a number field cannot parse | Settings and the machine page refuse the save when `validity.badInput` | `TestSmallWebFixesInBrowser` |
| List shows canceled items by default | `drawItems` drew the filtered items as they came | `listShown` drops canceled unless the state filter names it, as Columns and the radar do | `web/app/small-fixes.test.js` |
| The Work page never reads the project again | `workView` read it once and nothing called `work.update` | it watches `project.` events and updates the panel; an autonomy change redraws the page, as an archive-limit change redraws the items | `TestSmallWebFixesInBrowser` |
| The Work stream opens in a hidden tab | `open()` never checked `document.hidden` | it returns when the tab is hidden; `onVisibility` opens it when shown | `TestSmallWebFixesInBrowser` |
| A failed badge read zeroes the Inbox badge | the failure handler had no staleness check and set 0 | a failed read keeps the count the page shows | `TestSmallWebFixesInBrowser` |
| The offline page's logo never loads offline | the worker cached `/ui/brand/` at install but never answered from it | `brand` joins the directories the worker answers (network first, kept copy on failure) | `web/app/small-fixes.test.js` |

## Decisions

- The offline logo is served from the kept `/ui/brand/` files, not inlined: the offline page's content-security policy allows only `'self'` images, so a `data:` logo would need a looser policy. The spec's list of directories the worker keeps gains `/ui/brand/`.
- A failed inbox read keeps the count the page shows instead of showing 0; the hunt's fix offered both, and 0 on a failed read told the owner nothing was waiting.
- The hunt's items 18 (Escape on the radar closes the broadcast composer), 19 (Files), 27 and 28 (radar) and 29 (pane) belong to other tasks and are not touched here. Item 30 (the byte limits of a role description and a sent prompt) is done in X105, which ports the console's part rule.

## Tests

- `node --test web/app/*.test.js` passes.
- `TestSmallWebFixesInBrowser` fails on `origin/main` at each of its checks and passes with the fixes, at desk (1440x1000) and phone (390x844) sizes.
- The existing browser tests of the Work page, the tracker settings, Settings, roles, notifications and the unread badge pass at both sizes.

## Review fix

A review found that item 30's `MAX_SENT_PROMPT` counted bytes, which is not the console's rule (it cuts a part after a newline in the second half of the part): 14 lines of 4089 `a` and a newline, then 2000 `a` (59,260 bytes, `if_running` `send`) passed the check, and the console split it into 14 parts and answered `413`. X105 (`fix/x105-pane-double-send`) fixes item 30 with the console's own rule (`promptPartCount`), so X109 drops it entirely to avoid a conflict: the hunks in `web/app/schedules.js` and `web/app/roles.js`, the wording in `docs/specs/schedules.md`, and the two node tests (`MAX_SENT_PROMPT`, the `roleBody` byte test). Every other item is unchanged.
