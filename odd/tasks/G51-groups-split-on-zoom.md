# G51 Groups split on zoom

Branch `feat/g51-groups-split-on-zoom`, on G50. Specs: console-api.md ("Zoom and pan", Groups follow the zoom; "A blip", Groups).

## Scope

The owner asked that zooming in on a group (the "+N" marker of blips that found no free place) gives its members room to show on their own, and that zooming out shows the group again. Before, the places and the groups were worked out for the unzoomed scope, so a group stayed a group at any zoom.

The radar now works the places out on the screen's scale: `spread` runs with the rim and the tower at the placement zoom (the scope's radii times it) and every disc at its own size, so the "no free place" rule is measured in screen pixels. The easing and clash checks of each frame use the same scale. A member leaving a group eases out from it; a group that forms comes from the middle of its members' drawn places and fades in. With reduced motion, neither happens.

## Decisions

- **Hysteresis on the placement zoom, not on each group.** `LabRadar.placementZoom(zp, z)` keeps the zoom the places were worked out for unless the view leaves a band around it. It never goes above the view's zoom, so discs never come within 3 px on the screen. A zoom below it places for the zoom divided by 1.15, or for the control step at or below it, whichever is more. A zoom of at least 1.15² times it places for the zoom. A zoom held still, or a pinch that trembles, therefore never splits and merges a group over and over. The + and − steps (1, 1.5, 2, 3, 4) place for the step itself in both directions.
- **Selection and lists follow the existing group rules.** Group IDs are per sector, so a group that only shrinks keeps its list, which updates. A group that dissolves closes its list, and the focus goes back to the scope. A selected member stays selected, and its group's list shows again with it pressed when the group returns.
- **Cost.** Placement runs only when the placement zoom changes. That is at most once per control step, and about every 15% to 32% of a pinch.

## Tests

- `node --test web/app/*.test.js`: two new radar tests. The first covers `placementZoom`'s steps, the trembling pinch, and that the placement zoom never exceeds the view's zoom. The second shows that a full sector's group is gone on the 4x screen scale with no overlaps, and that the same group returns at 1x. The first fails on the base (`placementZoom` is missing).
- `TestRadarGroupsSplitOnZoom` (new, `radar_zoom_groups_test.go`) runs at a desk's and a phone's size with reduced motion, and at a desk's size with motion. It zooms to 4x (no groups, no overlaps, the picked member still selected, the list closed), then fits (the same groups and members, the list back with the member pressed). With motion it also checks that no frame overlaps. It fails on the base: at 4x the groups remain.
- `TestTheRadarDrawsAThousandBlips` now also times zoom steps to 4x and back with 1,000 blips, and checks that they re-place. Locally the median was 5.5 ms against a 100 ms budget.
- The radar browser tests (`-run Radar`), `go vet`, lint and `make hygiene`.

## Not done

Nothing.
