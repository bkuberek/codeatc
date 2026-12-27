# Proposal 0010: the command center

- **Status:** accepted on 2026-12-27 with the three recommendations below; a prototype runs on the branch `design/command-center`
- **Date:** 2026-12-27
- **Builds on:** the radar ([console-api.md, "The radar"](../specs/console-api.md#the-radar)), the Work page's radar ([work.md, "The Work page"](../specs/work.md#the-work-page)), the conversation and the broadcast composer ([messaging.md](../specs/messaging.md)), and the brand's tokens ([console-api.md, "Web UI"](../specs/console-api.md#web-ui))
- **Affects:** [console-api.md](../specs/console-api.md) ("The radar", "Tests of the UI"), [work.md](../specs/work.md) ("The Work page"), [demo.md](../specs/demo.md) (the recorder's radar scenes)

**Recommendation in one paragraph.** Treat the radar as one instrument, not a canvas with controls pinned to it. Give the circle the whole square at every size by moving the bar (a live readout of the states and the four controls) into the square's corners only where they are empty, and beside the square everywhere else. Make the blip say three things and only three: **what** the session is by its shape (a worker's dot, a project role's hexagon, a coordinator's station), **how** it is doing by its colour, fill and motion, and **whose** it is by the ring in its project's colour. Make coordinators the anchors of their projects: twice a worker's size, a turning beacon, a soft light in the project's colour, an always-visible label on a plate, and hovering one lights its team. Fold the page's banners into the panel, put what needs a person at the top of it, and draw the legend with the radar's own blips. Ship it in five slices, each a pull request that changes the spec with the code.

## Why

The radar is the selling point of the console, and it grew one request at a time: a toolbar, then display toggles, then a panel, then a drawer, then a conversation, then chosen sessions, then a composer, then a Message control, then rules for when the controls reach the circle and where the Filters button moves to when they do. Each addition was reasonable. Together they read as a page where things were added rather than designed. The owner asked for the radar to be redesigned on purpose, on desk and phone, with the blips (and coordinators above all) designed as a system.

The owner's recent reports are symptoms of the same cause: the broadcast list as a small inner scroll box with empty space below it (G25), the Broadcast button that did not toggle, a phone on its side where the header ate a third of the screen, the toolbar covered blips and labels were clipped (G24), and the panel's messages without expand and collapse or newest first (G26).

## Audit of today's page

Screenshots of `atc-tower demo` at 390×844, 844×390, 768×1024, 1024×768, 1440×900 and 2560×1300, light and dark, normal and full screen, are kept with the review material outside this repository.

| Element | What it is for | What is wrong |
|---|---|---|
| Page head (Sessions, List \| Radar, Broadcast, Launch) | Switch view, act on the fleet | Fine on a desk. On a phone it repeats the top bar's title and costs a line the scope needs |
| Two banners ("2 messages wait for your answer", "1 launch waits for your approval") | What waits on the owner | 170 px of full-width amber above the scope on a desk, more on a phone. They push the radar below the fold on a laptop and onto a second screen on a phone on its side, and they repeat what the navigation's badges say |
| Scope frame | The instrument | A bordered box around a Night square, inside a page of the other theme. On a desk the square is smaller than it could be: its height is what the banners leave |
| Four control buttons (Filters, Message sessions, Details, Full screen) | Options and modes | Four separate bordered squares. On a phone they cross the circle, so the rules bound the circle's radius by them and move Filters alone to the opposite corner: the circle shrinks and the controls split, on the screens that can least afford either |
| Sector names along the rim ("orion · 3 · 2/6") | Which machine, how many sessions, how many workers of its cap | Three numbers with no units; "2/6" reads as a ratio of sessions. Lower-case mono at 9.5 px is faint on a phone |
| Runway arcs | Machine capacity | Thick 4 px arcs inside the rim compete with the blips at the edge, where starting sessions sit |
| Range rings, spokes, ticks | Scale | Four rings, dashed spokes and ticks every 10° at one weight: texture without hierarchy |
| Blips | A session | Shape means provider (circle Claude Code, diamond Codex), which matters least; role is a second ring or a P or R badge; project is a ring; context is the same ring; state is the fill. Five encodings on 9 px, three of them rings. A coordinator is a double ring of the *state's* colour, so it reads as "more state", not "anchor" |
| P and R badges | Planner, reviewer | 14 px white-on-Night circles with a letter, the largest text on the scope, offset from their blip so they collide with neighbours |
| Labels | Names | Up to 22 labels of full handles (`move-stock-reservations-to-a-single-transaction`) overlap blips and each other, run under the controls and off the circle. Coordinator labels are "exempt" and pushed anywhere free, without a line back to their blip |
| Sweep | Liveness | A strong 20% trail that dims blips it has not reached: the picture flickers by position rather than by meaning |
| Panel caption | Summary | A paragraph ("17 sessions on 6 machines: 1 waiting, 5 working, 11 idle. The closer to the centre, the less work is left. 2 paused project sessions. atlas: 4/8 workers — available. kepler: …") that is a screen reader's text shown to everyone |
| Panel prompt, Needs attention, Items, Reading the radar | Detail, triage, list, key | Items and the key collapsed by default, so a desk panel is mostly empty space under three headings. The key is CSS dots that do not match the canvas's drawing |
| Drawer | Panel when there is no room | Chosen at 1024×768, where a 22 rem panel fits beside a smaller square; it covers the right of the scope |
| Phone on its side, normal mode | Glance | The header, page head and banners leave a 260 px strip: the scope starts below the fold |
| Full screen | Focus | Good on a desk. On a phone it is the only usable mode on its side, and nothing says so |

The pattern: every control and mark was placed where it fit at the time, and space was given to whatever arrived first. Nothing is wrong in isolation; the hierarchy is.

## Purpose and the owner's jobs

The command center is where the owner runs the fleet. In order of how often:

1. **Watch.** At a glance: is anything waiting on me, is anything in trouble, is work moving. Seconds, often on a phone.
2. **Triage.** Go to what needs a person: a session waiting for input, a stalled or unreachable one, a message to answer, a launch to approve.
3. **Talk to a session.** Pin it, read the conversation, answer.
4. **Broadcast.** Tell a set of sessions (a project's workers, the coordinators, a hand-picked few) the same thing.
5. **Launch.** Start work.
6. **Drill in.** Open the session's page, its terminal or its pane.

The page serves 1 and 2 without a tap, 3 and 4 with one, and 5 and 6 with one tap from the card.

## Principles

1. **The circle owns the square.** Nothing sits on the circle. Controls use the square's empty corners where they are large enough, and the leftover dimension (a row above, a rail beside) everywhere else.
2. **One encoding per question.** Shape answers who, colour and motion answer how, the ring answers whose. Provider, role letters and the rest go to the card.
3. **Anchors first.** A coordinator is the most important blip of its project; it is drawn as such and is always named.
4. **Motion means attention.** Only what needs a person moves on its own (a ping); working is calm, and the sweep is a quiet clock.
5. **What needs a person comes first,** in the readout, at the top of the panel, and in the label order.
6. **One source of truth for the look.** The scope, the legend and the card's glyph are drawn by the same function, so the key cannot drift from the picture.
7. **Every pixel on purpose.** Each element answers one of the six jobs, or it goes.

## Layout

One measured rule picks the layout (radar.js `fitLayout`), the same in normal and full-screen mode, on Sessions and on Work. W is the frame's width and H the height from its top to the bottom of the window (all of the window in full screen and on a phone on its side).

| Layout | When | Scope | Panel |
|---|---|---|---|
| **Below** | H ≥ 0.85 W (an upright frame) | The full width | Under the scope, at least 20 rem, scrolling inside; the page scrolls to it |
| **Beside** | A square of at least 85% of min(H, 480 px) fits beside a 22 rem panel | min(H, the width left) | Beside, the scope's height, scrolling inside |
| **Drawer** | Otherwise | min(H, W) | A drawer over the scope's right, opened with Details |

The **bar** (the readout and the controls) has three places, chosen by the square's size:

| Bar | When | Where |
|---|---|---|
| **Over** | The square is 640 px or more | The readout in the top-left corner as a column, the controls in the top-right as one group: the corners of a large square are empty |
| **Top** | Below, and the square is under 640 px | A row above the square |
| **Side** | Beside or drawer, and the square is under 640 px | A rail at the square's left |

What this gives at each size:

| Size | Layout | What is always visible | One tap away |
|---|---|---|---|
| Phone upright, 390×844 | Below, bar on top | The readout (dots and counts), the four controls, the whole circle at the full width, the panel's head and Needs attention below | The card (tap a blip), Items and the key (scroll), filters (funnel), full screen |
| Phone on its side, 844×390 | Beside, bar as a rail; the page's bar scrolls away so the frame takes the screen | Rail, a full-height circle, the panel | Same |
| Android phone in Chrome on its side, 1040×300 visible (the browser's bars take the rest) | Beside, bar as a rail, the frame filling the 300 px | A 290 px circle (today: 85 px) and the panel beside it | Same |
| The installed app on its side, 1040×420 | Beside, bar as a rail | A 410 px circle (today: 190 px), the panel | Same |
| Android phone upright, 480×860 in Chrome, 480×990 in the app | Below, bar on top | The circle at the full width, the panel below, its last rows clear of the floating Launch | Same |
| Tablet upright, 768×1024 | Below, bar over the corners | The readout with words, the circle at the full width, the panel | Same |
| Tablet on its side, 1024×768 | Beside, bar as a rail (today: a drawer) | Circle, panel beside | Same |
| Laptop, 1440×900 | Beside, bar over the corners | Everything, the panel in one column | Items and the key are open by default |
| Wide desk, 2560×1300 | Beside, the panel in two columns | Everything, Items in the second column | |

On a phone the page head drops its "Sessions" title (the top bar has it), and the page's banners are gone in Radar view: they are the first rows of Needs attention.

**Real devices.** The owner's Android phone (1440×3120 at 3×, so 480×1040 CSS px) showed what emulated sizes missed: in Chrome on its side only about 1040×300 px are left after the browser's bars, a 1040 px width gets the desk's header, and today's scope shrank to about 85 px under it; the installed app had about 1040×420 and a 190 px scope; upright, the drawer covered the scope and the floating Launch covered the panel. The rule above answers by height, not by device: any frame of 500 px or less on its side is immersive (the page's bar scrolls away once and the frame takes the window's height, following Chrome's bars as they show and hide), and an upright frame is never a drawer. The prototype's screenshots include these four viewports, and slice C5's browser tests run at them.

## Information hierarchy

1. **Needs a person:** waiting and blocked blips ping; trouble blips are hollow, dashed and red; the readout lists waiting first; Needs attention lists the inbox and approvals, then those blips.
2. **The projects:** coordinators as stations with plates, their teams around them.
3. **The flow:** where work is (distance) and on which machine or project (sector).
4. **Capacity:** each machine's workers against its cap on the rim.
5. **Detail:** the card, the conversation, the list.

## The blip system

A blip answers three questions. Everything else is on its card.

### Who: the shape

| Role | Shape | Size (desk, crowded) | Why |
|---|---|---|---|
| Coordinator | **Station:** a disc with a dark core, the project ring, and a beacon of four arcs around it; a soft light of the project's colour behind | 7.5 px (5.5 px) radius | The anchor of its project. Twice a worker; the beacon turns while it works |
| Project role (planner, reviewer, any role of the project) | **Hexagon** | 5.2 px (3.6 px) | A specialist: distinct at 9 px where a letter badge is not |
| Worker | **Dot** | 4.5 px (3 px) | The common case, the quietest |
| Nested session | **Satellite:** a 2.4 px dot on a short tether, orbiting its parent at an angle its ID fixes | | It is part of its parent's work, not a separate place on the scope |
| Work item (Work radar) | Dot | 4.5 px (3 px) | |
| Owner item (Work radar) | Rounded square | | A decision only the owner can make |

The provider moves from the shape to a small dot of its brand colour on the ring at the top right. Codex is no longer a diamond.

### How: colour, fill and motion

| State | Colour | Fill | Motion |
|---|---|---|---|
| Waiting for input, blocked | Beacon | Solid | Two rings ping outwards every 1.8 s: the strongest motion on the scope |
| Working | Radar | Solid | None of its own; the sweep brightens it as it passes |
| Starting, pending | Sky | Hollow | A short arc turns round it, as a scope acquires a target |
| Idle | Ink 300 | Solid | None |
| Unreachable, stalled | Ground stop | Hollow, dashed, with a cross | None: a lost signal does not blink |
| Done | Radar, faint | Hollow | None; at the centre |
| Ended | Ink 400, faint | Solid | None; at the centre, with Show ended |
| Paused project | The state's, at 35% | | Two Beacon bars at the top left |

Hollow means "no body yet or any more", which is true of all three hollow states, and it keeps colour from being the only signal (WCAG 1.4.1): a red-green reader tells working from lost by fill and dashes.

### Whose: the ring

The ring is the project's colour (its chosen colour, else its hue), and it fills clockwise from the top with the context the session used, in Beacon from 80%. A coordinator's ring is thicker. The beacon arcs and the light behind a station take the project's colour too, so a project reads as a colour gathered round its anchor.

### Marks the owner adds

- **Selected:** a lock-on reticle of four white brackets, instead of a fourth ring.
- **Chosen** (broadcast): a dashed Beacon ring outside everything else, as today.

### Coordinators

- Always named, on a **plate**: Night, edged in the project's colour, with a key bar of it, the handle, and under it the project and its team ("harbor · 5 workers"). One line on a scope under 520 px.
- When the plate cannot sit beside the station, it moves along the station's column and a thin line in the project's colour leads back.
- Hovering or pinning a coordinator **lights its team**: its workers, roles and satellites stay, everything else dims to 20%, and only the team is named.
- Drawn last, above workers, so an anchor is never under a crowd.

## Labels

- **Order:** coordinators (always), the selected blip, waiting and trouble, then the most recently active.
- **Caps** for ordinary labels: 3 on a phone, 8 on a scope under 720 px, 18 on a desk, 12 with more than 300 blips.
- **Done and ended** blips are not named unless selected: they gather at the tower, where names only collide.
- **Length:** handles cut at 24 characters (30 for a coordinator) with an ellipsis; the selected blip shows its full handle. The sub-line is cut at 32.
- **Colour:** a waiting blip's handle is Beacon, a lost one's red; the rest Ink.
- A label never covers another label, another blip's body, a control, or the band outside the rim where the sectors' names are. One that would is tried on the other side of its blip, then left out; a coordinator's plate is moved along its column with a leader line, and left out too when no place is free, rather than piled with others at the edge (the station still stands out by its shape, and the panel names it). Only the selected blip's label is always drawn.
- A label at the left of its blip is set flush right, so the handle sits next to its own blip.
- On a scope under 520 px a coordinator's plate names its project in capitals ("HARBOR"), which is what it anchors, on one line; other labels are cut at 20 characters.

## Sectors and rings

- Sectors are alternating faint bands, with hairline spokes, instead of dashed lines.
- Three range rings: the inner ring (near done) and the outer ring dotted, the idle ring solid; the rim is the strongest line, with ticks at 5°, 10° and 30° in three weights.
- **Runways** move outside the rim: a 3 px rounded arc of the machine's workers against its cap, Ground stop when it cannot take a launch. Starting blips at the edge no longer sit on them.
- **Sector names** are upper case with letter spacing, along the rim as today.
- The tower is a Beacon light in a ring at the centre, red while hands-off holds the fleet; the sweep's trail drops from 20% to 13% and its line from 1.5 to 1.25 px.

Open for a later slice: the sector name says "ORION · 3 · 2/6", whose last part is the runway. Writing it "ORION · 3 sessions · 2 of 6 workers" is clearer but long; the proposal keeps the short form and puts the long one in the sector's tooltip, caption and screen-reader list, as today.

## The readout

A row of counts, one per state present, each a dot drawn like the blip and the number, with the word where there is room (a container query hides the words on a stage under 560 px). It is the live key to the colours. **Pressing a count spotlights that state**: the other blips dim to 20% and only that state is named; pressing again, or Escape on the scope, ends it. It is the fastest triage on a phone: tap "1 waiting", see where it is, tap it.

## The panel

From the top:

1. **Head**, sticky: "20 sessions · 6 machines" and under it "4 coordinators · 2 paused · Hands off". The long caption stays as the figure's caption for screen readers.
2. **The card** of the selected blip: its glyph (drawn by the radar), its state badge and role, the handle large, the title, the work and its bar, the note, the facts, and the actions (Open, Message, Terminal, Clear input).
3. **Conversation** of a pinned session, under its card.
4. **Needs attention:** the inbox and approvals first, as links (the page's banners), then the blips that need a person, each with its glyph, handle, project and reason.
5. **Items:** every blip by state, open by default.
6. **Reading the radar:** the key, drawn with the radar's glyphs in three groups (who, how, whose).

In a panel at least 48 rem wide, Items takes the second column. Headings are small upper-case labels so the content leads. In full screen the panel takes the screen's Night colours.

## The options

The funnel drops a sheet over the scope from the bar: the page's filters, the sector mode and the display toggles, on a blurred, translucent Night, at most the scope's height, scrolling inside. Its behaviour (remembered per mode, T, the count badge) is unchanged.

The display toggles stay, with one change proposed for a later slice: **Teams** becomes the default behaviour of hovering a coordinator (above), so the toggle can go.

## Broadcast

Unchanged in behaviour: the composer replaces the overview below the panel's head, opened by the header's Broadcast (which toggles), the Message sessions control or M. Two changes of form: the chosen blips' dashed ring is outside the reticle, and the Message sessions control's badge is Beacon, matching the ring.

## Full screen

Unchanged in behaviour. The same layout rule applies, so a phone on its side in full screen is beside with a rail, and a tablet is no longer a drawer. On a phone on its side, normal mode now scrolls the page's bar away and fills the screen, so full screen is a choice there rather than the only usable mode.

## Keyboard and touch

- The scope stays one tab stop and a listbox; arrows, Home, End, Enter, Space, Escape, T, F and M as today. Escape ends a spotlight first, then clears the selection.
- The readout's counts and the controls are buttons in the tab order after the scope, with `aria-pressed` and names ("Spotlight 1 waiting").
- Touch targets are 44 px on a coarse pointer (the readout's counts 36 px, rising with them is a later slice if testing shows misses); a tap reaches 24 px to the nearest blip, as today.

## Motion

- Only waiting and blocked blips move on their own (the ping). Starting turns a short arc; a working coordinator's beacon turns once every 25 seconds: slow enough to read as alive, not busy.
- The sweep is a 5.5 s clock that brightens what it passes by 30%.
- The card fades in over 0.2 s.
- With `prefers-reduced-motion: reduce`: no sweep, no ping (two still rings stand for it), no turning, no fade; one still frame, drawn again when the data changes.

## Accessibility

- **Contrast.** The scope is Night in both themes; every tone is the brand's 400 shade on Night (Radar 12.3:1, Beacon 11.2:1, Sky 7.9:1, Ink 300 7.0:1, Ground stop 7.1:1; the faint Ink 400 of ended blips 3.7:1), above 3:1 for shapes and 4.5:1 for text. Labels are #e8edf7 and #8d9bb8 on Night (16.8:1 and 7.0:1). The readout's words are #c2cbdd (12.1:1). The panel uses the theme's tokens, which `theme.test.js` already checks.
- **Not colour alone.** Shape says the role, fill and dashes the hollow states, motion the waiting ones.
- **Focus.** The scope keeps its focus ring; the controls and counts have a Beacon outline on Night.
- **Screen readers.** The listbox options, the caption and the sector list are unchanged; the panel's head is an `h2`; the counts' names carry their words when the words are hidden; glyphs are `aria-hidden` beside their text.

## Performance

- One canvas for the moving picture over a cached layer of the static one, as today. Blips are drawn in one pass, ordered so anchors are last; a station's light is a radial gradient for at most a handful of coordinators and none when crowded.
- With more than 300 blips: smaller bodies, no lights, 12 labels.
- Labels test their place against a grid of 32 px cells of blip bodies, and an ordinary label is tried at most four times the cap, so a crowded scope stays cheap.
- Items is open by default, so its rows use `content-visibility: auto`: a ledger of a thousand items lays out only the rows in view, and an update restores the list's scroll only when it moved (setting it forced a layout of every row).
- The scope's colours are read once (they are the brand's tokens in both themes), not on every update.
- The thousand-blip budget (`TestTheRadarDrawsAThousandBlips`) is the gate for each slice. On the prototype it passes with a median of 130 ms where main measured 175 ms on the same host; its first version failed at 292 ms until the three changes above.
- **Considered and not used now:** `OffscreenCanvas` in a worker. The radar's drawing is a few milliseconds for a thousand blips on the main thread; moving it would add a message protocol for hit-testing and labels for no visible gain. It earns its place if a profile shows the frame budget broken on a phone.

## Web technologies, on purpose

| Technology | Where | Why |
|---|---|---|
| Canvas 2D, a cached static layer | The scope | A thousand blips redrawn each frame; SVG would restyle a node per blip |
| One drawing function for scope, legend and card (`drawBlip`, `LabRadar.glyph`) | radar.js | The key cannot disagree with the picture |
| `:has()` | Hiding the page's banners while the radar shows; un-sticking the top bar on a phone on its side | A state of the page, without JavaScript toggling classes on ancestors |
| Container queries (`container: radar-stage`) | The readout drops its words on a narrow stage | The stage's width, not the viewport's, decides: the same stage is narrow in a drawer on a wide screen |
| `content-visibility: auto` | The Items rows | A thousand rows open by default lay out only where they are seen |
| `backdrop-filter` | The controls' group and the options' sheet over the scope | Legible over moving blips without hiding them |
| `ctx.letterSpacing`, `roundRect` | Sector names, plates | Native, with fallbacks where missing |
| Custom properties set by the layout | `--radar-size`, `--radar-bar`, `--radar-rail`, `--radar-height` | One measured rule; CSS lays out from it |
| `prefers-reduced-motion` | Everywhere motion is | |
| View transitions | Not used yet | A candidate for the panel's card and composer swap in a later slice; not needed for the redesign |

## Migration in slices

Each slice is one pull request with its spec change, its tests and a task record.

| Slice | Changes | Specs |
|---|---|---|
| **C1. The blip system** | `drawBlip`, shapes by role, provider as a dot, hollow states, the station, plates, team light, satellites, labels; `LabRadar.glyph`; the key drawn with glyphs | console-api.md "The radar": "A blip", "Session roles", "Context fill"; work.md's blip sentence; replace the P and R badges and the Codex diamond |
| **C2. The scope** | Sector bands, rings, ticks, runways outside the rim, upper-case sector names, the tower, the quieter sweep | console-api.md "Runways", "Motion" |
| **C3. The stage and its bar** | `fitLayout`'s three layouts and three bar places; the readout and spotlight; `radar.css` as the radar's one stylesheet | console-api.md "Size and full screen", "Options toolbar", "Layout and panel", "Frame controls"; "Tests of the UI" (the circle-clearance and options tests change their geometry) |
| **C4. The panel** | Sticky head, the caption as a screen reader's, the card's glyph and facts, Needs attention with the owner's items, Items and the key open, the banners folded in | console-api.md "Layout and panel", "Panel items", "The card"; "Broadcasts in the UI" for the Sessions page's banners |
| **C5. Phone on its side and the page head** | The immersive frame on short landscape screens, the page head's title on a phone, the readout's targets, the panel clear of the floating Launch; browser tests at the real Android viewports (1040×300, 1040×420, 480×860, 480×990) beside the emulated ones | console-api.md "The header", "Size and full screen", "Tests of the UI" |

C1 and C2 change no layout, so they can ship first and quickly. C3 is the largest and changes the most tests.

## The prototype

The branch `design/command-center` implements C1 to C5 far enough to judge on the real app with `atc-tower demo`. It does not update the specs or the tests yet: the specs move slice by slice once the owner approves the design. The radar's browser tests were run on the prototype (headless Chromium, SQLite). These fail, each on an assertion of the old design rather than on a broken behaviour, and change with the slice named:

- `TestRadarControlsClearTheCircle` (C3): it expects Filters to move alone to the left corner where the controls reach the circle; the bar now never reaches it.
- `TestRadarCornerControlsAvoidCanvasLabels` (C1, C2): it hooks the canvas's text and looks for the sector names and a label as they were written; sector names are now upper case and long labels are cut.
- `TestRadarRolesAndProjectTeamColors` (C1): it looks for the P and R badges and the team line's old opacity; roles are hexagons now.
- `TestRadarPhoneLandscape` (C3, C5): it expects the drawer and the old paddings at 844×390 to 1280×590; those sizes are beside with a rail now.
- `TestRadarToolbarDoesNotCoverCaption` (C3, C4): it measures the visible caption against the options; the caption is the screen reader's and the options are a sheet under the bar.
- `TestTheSessionsRadarInABrowser` (C3, C4): its layout expectations (a drawer at the medium size, the caption's box) are the old rule's.
- `TestRadarCommandCenter` (C1, C3): it computes each blip's place and the rim from the old drawing to click blips; satellites and the rim's new stroke move them.
- `TestTheWorkViewInABrowser` (C3, C4): the caption and the panel's layout, as above.

The run's other radar tests did not fail: `TestRadarOptionsFitTheScreen`, `TestRadarBroadcastGuards`, `TestRadarClickPinsSelection`, `TestRadarComposerKeepsTheFocus`, `TestRadarContextAndActions`, `TestRadarDesktopBroadcastPanel`, `TestRadarKeepsTheComposerThroughAFailedRead`, `TestRadarOperations`, `TestRadarShowsHostileMarkupAsText`, `TestRadarToastsShowInFullScreen`, `TestWorkLanes`, and `TestTheRadarDrawsAThousandBlips` (see Performance).

The unit tests (`node --test web/app`) pass: `radar.test.js` expects Items open by default, and `theme.test.js` reads the display toggles' colours from `radar.css`, where the radar's rules now live.

## Decisions for the owner

1. **Provider as a dot, not a shape.** Codex's diamond becomes a circle with a green dot; shape now means role. *Recommended:* yes; the provider rarely changes what the owner does next, the role always does.
2. **Banners into the panel.** In Radar view the two banners leave the page and become the first rows of Needs attention. *Recommended:* yes; the navigation's badges still count them on every page.
3. **Hovering a coordinator lights its team, and the Teams toggle goes.** *Recommended:* yes; the team is wanted exactly when the owner looks at its coordinator.

## Decision

Accepted by the owner on 2026-12-27, with all three recommendations: the provider becomes a dot on the ring, the banners fold into Needs attention in Radar view, and hovering or pinning a coordinator lights its team in place of the Teams toggle. The slices ship in order C1 to C5, each as its own pull request with its spec change.
