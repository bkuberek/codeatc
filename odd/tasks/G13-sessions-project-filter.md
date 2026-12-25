# G13 Sessions project filter and project sectors

Branch `feat/sessions-project-sectors`. Spec: [console-api.md](../../docs/specs/console-api.md), Sessions filters and "The radar."

## Scope

Add a remembered project filter beside machine and provider on Sessions. All projects and No project apply to both the list and radar, including its shown count and active-filter badge. Project pages keep their fixed scope.

Add a remembered Machines or Projects sector choice to the radar toolbar. Project sectors group the filtered sessions in project name order, with a colour dot and count. Lane IDs still determine angles within sectors. Project mode hides machine runway arcs, keeps machine details on session cards, and updates the caption, legend, and accessible sector list. Team links, radio transmissions, and ground stop retain their existing lane-based behavior.

## Decisions

Project sectors include projects represented by the filtered sessions, including No project when present. An unavailable project's ID supplies its fallback name. Sector mode has its own per-page storage key so switching views or changing filters preserves it independently.

## Tests

The Node suite checks project grouping, counts, name ordering, unknown projects, No project, empty inputs, equal sectors, and stable lane angles. Browser coverage checks the project filter in both views, mode and filter persistence, accessible project sectors and caption counts, and No project on desktop and phone in both themes. Screenshots cover the filtered list and both radar modes.
