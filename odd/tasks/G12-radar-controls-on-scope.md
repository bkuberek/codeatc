# G12 Radar controls on the scope

Branch `fix/nested-sessions`. Spec: console-api.md ("The radar": "Options toolbar", "Layout and panel", "Frame controls").

## Scope

Move Filters, Details, and Full screen into the square scope's top-right corner for both Sessions and Work. Remove the reserved control row so height-constrained squares regain 52 pixels, or 58 pixels for coarse pointers. Keep the existing icons, accessible labels, control sizes, shortcuts, and per-page preferences.

## Decisions

Position the controls relative to the scope while retaining the existing DOM and keyboard boundaries. Full screen keeps its 12-pixel frame inset. Width-constrained squares keep their width; removing the row gives the space back to the surrounding frame.

The options toolbar overlays only the scope, scrolls within a bounded height, and never changes the square's size when opened. Side panels and panels below remain outside that overlay. An open drawer starts below the controls and expanded toolbar, using the remaining scope height, so the toolbar cannot cover its caption or selected card.

Reserve the controls' measured rectangle when drawing labels. Sector names move along their own arc to avoid it, with a downward fallback for crowded narrow sectors. Blip labels move below the control rectangle when needed, including the selected label.

## Tests

The browser layout matrix covers Sessions and Work, desktop and phone, light and dark themes, normal and full-screen frames, side panels, panels below, drawers, and short windows. It checks controls inside the scope, reclaimed height, unchanged square size when toggling filters, and no toolbar-panel intersection. A separate browser test measures actual canvas text bounds for corner sector names and blip labels, with fine and coarse pointers.

Eighty screenshots cover the matrix with filters expanded and collapsed. Existing radar browser assertions now require the controls inside the scope instead of above it.

- Full browser suite: passes.
- Full `go test ./...` under a temporary home: all packages pass except the documented local `TestInstallScriptShellcheck` failure from the shellcheck shim.
- `node --test web/app/*.test.js`: 286 tests pass.
- `golangci-lint run` with version 2.15.0: passes.

## Not done

No changes to filtering, session discovery, or the list and columns layouts.
