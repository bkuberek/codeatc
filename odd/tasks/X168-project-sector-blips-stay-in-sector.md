# X168 Sessions radar blips left their project's sector

Branch `fix/x168-in-review-sector`. Spec: console-api.md ("A blip", No overlap and Groups).

## Scope

With the Sessions radar's sectors set to projects, sessions at full progress (all steps done, which the radar draws at the tower) of a big project appeared in the sectors of other projects. The sector assignment of a blip was right (`project_id`); the placement was not. Near the centre, inside the inner ring, a blip that found no free place in its sector's fan took the nearest free place "all round the tower", in any sector. A sector with many blips at the centre fills its fan, and the rest spilled into the small sectors beside it.

This change: a blip near the centre now looks for a place only inside its own sector, like every other blip. When the fan is full it joins its sector's group. The spec says so.

## Decisions

- Only the blips' placement changed (`spread` in `web/app/radar.js`); sector labels and the sector assignment are untouched.
- The group of a sector that is full everywhere still falls back to any free place on the scope, as before; no blip is drawn there.
- Since a sector's own blips now leave its places first, the test of the last-resort group no longer expects other sectors' blips to make room for it, and a group too wide for the scope gathers its blips into at most two groups instead of one.

## Tests

- `web/app/radar.test.js`: two tests (a blip near the centre stays in its sector when the fan is full; a big sector at full progress beside small ones). Both fail on the base.
- `TestRadarBlipsStayInTheirProjectSector` (browser): 21, 7 and 1 sessions at the tower in three project sectors, every drawn blip and group inside its sector's angle. Fails on the base; 20 runs in a row under CPU load with `-race` pass.
