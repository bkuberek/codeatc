# G33 The attention control sits at the end of the bar and always shows its count

Branch `feat/attention-slot`. Specs: console-api.md ("The radar": "Layout and panel" (The bar, Controls, Needs attention); "Tests of the UI").

## Scope

The radar's attention control ("N need your attention", `.radar-attention-toggle`, from G27-C4) kept a reserved slot between Message sessions and Details while nothing was off screen: hidden, it was drawn invisible (`visibility: hidden`) so the bar never jumped, which left an empty gap in the group. The owner asked for no empty slot.

- **The control is the last of the group.** Filters, Message sessions (Sessions Radar), Details, Full screen, then the attention control, in every place of the bar (over the corners, a row, a rail) and last of the controls in the tab order.
- **It always shows, in one of three looks** (`attentionState`, pure and tested):
  - **Nothing waits** (`radar-attention-none`): a dim 0 on no fill, never amber, named "Nothing needs your attention". Pressing it opens the panel when it is hidden and brings Needs attention, which says "Nothing needs attention.", to the middle of the screen.
  - **A row is on screen**: the count in the controls' own style, not amber. Pressing it brings the first row to the middle and focuses it.
  - **Rows wait off screen** (`radar-attention-waiting`): the count in amber, as before, while the panel is hidden or no row is on screen. Pressing it opens the panel if needed, centres the first row and focuses it.
- **The name** is `attentionLabel(n)`, with "Nothing needs your attention" at 0; the `hidden` attribute and the `[hidden]` visibility rule are gone. The control is still built once and changes its text, class and labels in place.
- **The bar's place** already counted the control as one of the page's controls whether it showed or not, so the worst-case layout is unchanged and nothing jumps.

## Decisions

- **"On screen" keeps C4's rule** (coordinator, asked during the task): the count is plain when at least one row of Needs attention is on screen (90% of a row, `IntersectionObserver`), and amber otherwise. "Every row on screen" would make it amber almost always on a phone, where up to 20 rows cannot all show, and a press would centre a first row already in view.
- **The dim 0 is `#7d8aa3` at normal weight**, on the controls' translucent Night group in both themes: dimmer than the other controls' ink and still above 4.5:1 against the stage's Night, which is dark in both themes.
- **With nothing waiting the focus stays on the control**: Needs attention then holds only the note, which is not focusable.

## Tests

- `node --test web/app/*.test.js`: 449 pass. New: `attentionState` for the three looks; `attentionLabel(0)`.
- Browser tests of the radar area, `go test -tags browser -run 'Radar|Work|Conversation|Sessions|Inbox|Broadcast|OwnerBlockers|Kept|ViewToggles|Header' ./internal/integration/browser/` on the headless shell of Chromium 1248: pass (377 s).
  - New helper `attentionControlIs(state)`: the control is the bar's last child and shows, its text, name and title follow the rows, and its class and fill match the look (amber or not; the dim ink off hover).
  - `TestRadarAttentionControlOnAPhone`: the control is last, after Full screen, and last in the tab order; amber while the rows are below the fold; a tap focuses the first row and turns it plain; a second tap with the row on screen focuses the row again; amber again when the page scrolls back; with Details off a tap opens the panel and does the same.
  - `TestTheSessionsRadarInABrowser` and `TestTheWorkViewInABrowser`: plain with the first row on screen and amber with the panel hidden, in the same node; on Work, a state filter that leaves only done items gives a dim 0 named "Nothing needs your attention", and a press with the panel hidden opens it on Needs attention saying "Nothing needs attention.".
  - `TestRadarControlsClearTheCircle`: the controls are one group ending in Full screen and the attention control, and the tab order includes the control (`tabOrder` no longer leaves it out, and waits on the focused element rather than its label).
- Stress gate, `scripts/stress.sh -tags browser -run '^(<test>)$' ./internal/integration/browser` (`-race`, two CPUs beside two busy loops, 20 runs each, four groups on separate pairs of CPUs): 20 of 20 for `TestRadarAttentionControlOnAPhone` (48 s), `TestRadarControlsClearTheCircle` (219 s), `TestTheWorkViewInABrowser` (618 s) and `TestTheSessionsRadarInABrowser` (1,037 s).
- `golangci-lint run`: 0 issues. `make hygiene`: pass.
- Chrome stable is not installed on the machine that ran these; CI runs the browser tests on it.

## Not done

Nothing.
