# G9 Radar communications and capacity

Branch `feat/board-links`. Specs: console-api.md ("The radar"), messaging.md, coordinators.md, roles.md.

## Scope

Add transient radio lines for new messages, optional team links, machine runway capacity arcs, and visible hands-off and project-pause state to Sessions Radar.

## Decisions

Subscribe to the existing body-free event stream without debounce for radio metadata. Keep four-second lines, at most 64, deduplicate message IDs with bounded memory, and skip stale events and hidden views. Owner and console endpoints use the tower; broadcasts use their existing per-recipient events. Reduced motion uses still lines and expiry timers.

Team links use launching coordinator IDs and resolved served-lane IDs. Preserve the latter in console-only launch JSON and across relaunches, exposing an optional owner session-view field. Existing launches without this metadata remain compatible. No migration is needed.

Read worker-cap counts from the machine API so filters cannot change runway occupancy. Reuse the cap's definition, including role sessions and pending managed workers, excluding coordinators and driven sessions. Reuse settings, project views, and the hands-off route for capacity and switches. The radar shows blocking reasons in its caption, tooltip, and screen-reader sector list.

## Tests

The Node suite passes, including raw subscription cleanup, fresh metadata validation, endpoint mapping, team selection and filtering, capacity reasons, and display defaults. Targeted Go console, coordinator, and terminal tests pass, including cap-counted views, served-lane API metadata, and relaunch retention. Browser tests pass on desktop and phone in both themes for owner messages, broadcasts, expiry, Radio and Teams toggles, selected links, runways, project pause, hands-off, and reduced motion. Screenshots cover communications, broadcast fanout, reduced motion, and ground stop.

## Not done

The website's reference component was unavailable in the checkout. The implementation uses the specified dashed lines, travelling dots, fading, and existing brand colours.
