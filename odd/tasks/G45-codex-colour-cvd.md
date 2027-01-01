# G45 Codex gets a colour colour-blind people can tell from Claude Code's

Branch `feat/g45-codex-colour-cvd`. Specs: console-api.md ("Providers in the UI", "A blip", Provider).

## Scope

Claude Code's orange (`#d97757`) and Codex's green (`#10a37f`) look alike under a red-green deficiency, and the green sat next to Radar, the colour of a working session. Codex now has a violet, `#a463f2`, and the provider shows by shape as well as colour.

- `--codex` in `web/usage/usage.css` is `#a463f2`, with inks `#6d2fc0` (light) and `#c4a0ff` (dark) for the label's text.
- The radar draws the provider mark as a round dot for Claude Code and a 4 px square for Codex. The rows of the radar's panel, the `.prov` label, the provider chips, a Work item's session dot and the Subscriptions key follow with a square for Codex.
- No page keeps its own copy of a brand colour: `LabRadar.providerMark(provider)` reads `--claude` and `--codex`, and the Sessions and Work pages and both legends use it. The legends show a round dot for Claude Code and a square for Codex.

## Decisions

- Violet, not blue: Sky (starting, links) is blue, so a blue Codex would sit beside it as it sat beside Radar. Sky stays the closest colour (an Oklab distance of 8 under protanopia, against 12 or more for every other pair), and the shape and the label carry the difference there.
- The CVD simulation is Machado et al. 2009, severity 1, on linear RGB, with the distance in Oklab. It lives in `web/app/theme.test.js` beside the contrast checks, so a later colour change is held to the same bar.
- The radar's marks stay colour strings; the radar derives the square from the Codex colour. The alternative, a shape field on every mark, would have changed the rows, the cards and the Work page for no gain.

## Tests

- `web/app/theme.test.js`: Codex's colour and its 3:1 dot, its CVD distances, the label's text contrast in both themes.
- `web/app/radar.test.js`: the Codex mark is one square and no dot, Claude Code's one dot and no square, and the fallback colours equal the tokens.
- `internal/integration/browser/radar_blips_test.go` expects the new colour.

The theme test and the radar test fail on the base: the first by the old colour, the second because `providerMark` did not exist.
