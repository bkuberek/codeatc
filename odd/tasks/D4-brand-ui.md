---
status: landed
---
# D4 Brand UI

Branch `feat/brand-ui`. Specs: console-api.md ("Web UI": the installed app, "Themes and the brand", providers),
security.md (the sign-in page's policy).

## Scope

Brings the CodeATC brand into the console's web UI, with a light and a dark theme that follow the system. Done in
steps, each a green commit:

1. Tokens and the theme: the brand's palette and semantic roles for both themes in `web/usage/usage.css`, the fonts,
   the logo, favicon, app icons and manifest, the `theme-color` meta tags, the sign-in page, the terminal's colours,
   the chart colours, and a contrast test of every pair.
2. Components and pages: navigation, tables and cards, buttons, fields, badges, dialogs, empty states and loading
   skeletons, page by page on a desk and a phone.
3. The demo recorder's fixes, varied start times in the demo, browser tests and screenshots in both themes, and the
   demo recorded in both themes.

## Decisions

- **Screens stay Night in both themes.** The brand draws every screen (the radar, a terminal) on Night, and the
  agents' TUIs assume a dark screen. The terminal page's bars follow the theme; the xterm.js screen and the pane's
  text are Night with a brand-tuned ANSI palette, written once as CSS custom properties (`--screen-*`, `--ansi-*`)
  that `terminal.js` reads, so a light screen would be a change of tokens alone.
- **No toggle.** The owner asked for the system's scheme; the UI follows `prefers-color-scheme` and offers no switch.
- **The three fonts are self-hosted.** The Latin subset of each variable font (Inter 48 KB, Space Grotesk 22 KB,
  JetBrains Mono 40 KB) under `/ui/brand/`, beside its OFL text. The bytes earn their place: the recordings and a phone
  without the brand's fonts render in DejaVu or Roboto, and the terminal's cells need a known monospace. The terminal
  waits up to 1.5 s for JetBrains Mono before it measures a cell.
- **Fonts, the wordmark and the licences need no session**, like the icons: the sign-in page uses them.
- **Light shapes take Radar and Beacon a third of the way toward 800.** Radar 600 and Beacon 600, the brand's shape
  colours on light, are 2.8:1 and 2.6:1 on Paper, short of the 3:1 a state dot or a focus ring needs.
- **Field borders get their own role,** `--field-line`, at 3:1, so a field is visible without its label; the
  dividers stay light.
- **The artifact frame stays white** in both themes: its page is its author's, and nothing of the console's styles
  crosses the sandbox.
- **`render-icons.sh` falls back to CairoSVG through `uvx`** when `rsvg-convert` is missing.
- **A list is a card on a desk** and stays the phone's cards on a phone; a table inside a panel, a dialog or a message
  keeps no card of its own. A row's actions are quiet (no border) until the pointer reaches them, so a list of twenty
  sessions reads as titles and states, not as eighty buttons.
- **Loading is a skeleton** of three shimmering rows with a hidden "Loading…" for screen readers.
- **The demo records both schemes, and the index stays backward compatible.** Each item gains an optional `scheme`;
  the light items keep their IDs and file names, and a dark item is its light twin's name with `-dark` at the end.
- **Posters come from the encoded clip** (ffmpeg at the scene's moment, the first frame by default), durations from
  `ffprobe`, and the four clips of Harbor's page open on their own part of it (a `prepare` step runs before filming).

## Tests

- `go test -p 4 ./...` on SQLite, and again with `ATC_TEST_DATABASE_URL` on a Postgres 17 on tmpfs: both pass.
- `node --test web/app/*.test.js`: 199 pass. `theme.test.js` resolves both themes from the style sheets and checks
  text at 4.5:1 and meaningful shapes at 3:1 (states, badges on their tints, the tab bar, chart series, ANSI colours
  on Night, every project hue from 35 to 324 degrees, the preset colours, the providers' labels).
- `go test -tags browser ./internal/integration/browser/` with `ATC_BROWSER_TESTS=1`: all pass, among them
  `TestTheThemeFollowsTheSystemScheme`, which proves the dark theme under an emulated `prefers-color-scheme: dark`
  and the light one under light, on the sign-in, UI and terminal pages.
- `golangci-lint run ./...` (2.15.0), with and without the `browser` tag: no issues. `make hygiene`: no match.
- Screenshots of every page in both themes at 1440×900 and 390×844, looked at; the demo recorded in both schemes,
  with every clip at its planned length by `ffprobe` and its poster checked.

## Not done

- **Varied start times of the demo's sessions.** A session's "running" age is its process's start time, and the
  console sends that time with every stop, which the machine checks against the process table before it signals the
  process. Backdating it in the demo would make the demo's stops fail, or need a fake process table that the launch,
  the upkeep and the stops all agree on; that is more than a cosmetic change should touch, so the demo's sessions
  still start together.
