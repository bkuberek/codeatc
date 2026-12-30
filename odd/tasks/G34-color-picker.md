# G34 Colour picker in project settings

Branch `feat/project-color-picker`. Specs: console-api.md ("Project settings", the Colour field).

## Scope

The Colour field of a project's Settings gains the browser's own colour picker (`<input type="color">`, named "Pick a colour") between the preview dot and the `#rrggbb` box. It stays in step with the box, the swatches' pressed state and the preview, both ways. The API, the stored colour and the other fields are unchanged.

## Decisions

- Picking writes lowercase `#rrggbb` into the box (on `input`, so the dot follows while the owner drags, and on `change`, which also tells the settings form something changed). Typing a valid hex, or choosing a swatch, moves the picker. An invalid hex leaves the picker where it was.
- With no colour the picker shows the slug's hue as a hex (`LabUtil.hueHex`: the dot's lightness 0.6 and chroma 0.17 of the light theme, lowered until the colour fits sRGB), so it opens on what the pages draw. That hex is only a display value: `get()` reads the box, so **None** and an empty box still save no colour.
- The picker is a plain input with no name, so it adds nothing to the settings patch by itself.

## Tests

- `node --test web/app/*.test.js`: `hueHex` returns an in-gamut hex at the dot's lightness and the slug's hue, and equals colours computed by a separate OKLCH to sRGB implementation (lightness 0.6, chroma 0.17) for fixed hues, including hues whose chroma is lowered to fit sRGB, and for the hues of the slugs `example-repo` and `alpha`.
- `TestTheColourPickerInProjectSettings` (browser, light and dark): picking `#ff8800` fills the box and clears the swatches' pressed state; a typed hex and a swatch move the picker; saving stores `#ff8800`; a typed `#zzzzzz` is refused with the field's error and stores nothing; a valid colour saved and reloaded shows in the box, the picker, the pressed swatch and the dot; **None** shows a hue in the picker, and saving stores no colour, and after a reload the box is empty and the picker shows the hue.

## Not done

Nothing. The picker's popup is the browser's, so its look is not tested.
