# G15 Radar roles and project-coloured team links

Branch `feat/sessions-project-sectors`. Spec: [console-api.md](../../docs/specs/console-api.md), "A blip," "Session roles," and "Teams."

## Scope

Team connections use their source project's ring colour at the existing lower opacity. If the source has no colour, they use the destination's colour, then neutral Ink. Radio transmissions keep their Sky colour.

Coordinators use a larger provider-shaped blip with two state-coloured outer rings. Their labels take priority, remain visible with Titles disabled, and are exempt from the ordinary label cap. Crowded coordinator labels move vertically to available positions. Planners and reviewers carry readable P and R badges; workers retain their existing shape. Provider shapes, provider dots, state colours, context fill, and project rings retain their meaning. The legend, selected card, and accessible session option name the role.

## Tests

`node --test web/app/*.test.js` passes all 292 tests, including role normalization, distinct markers, and team-colour fallbacks. `golangci-lint run` reports no issues.

`TestRadarRolesAndProjectTeamColors` passes on desktop and phone in both themes. It checks real canvas calls for P/R markers, double coordinator rings, a team line's project colour and lower opacity, coordinator labels with Titles disabled, and six crowded coordinator labels without overlap. It also checks accessible role names, the legend, and the selected card, with screenshots for each size and theme. The G13 project-filter and G14 click-selection browser regressions pass alongside it.

Final combined-branch validation passes: all 292 Node tests; `go test -race ./...` on SQLite; `go test ./...` on disposable Postgres 16 with tmpfs storage and a required database; the full browser suite with `ATC_BROWSER_TESTS=1`; and golangci-lint. The full Go checks use the installed ShellCheck binary ahead of the broken environment shim. Post-commit `make hygiene` passes with the private denylist.
