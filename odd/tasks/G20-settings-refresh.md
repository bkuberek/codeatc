# G20 Settings rebuilt its whole form on every project event

Branch `fix/g20-settings-refresh`. Spec: console-api.md ("Project Settings").

## Scope

The project Settings view rebuilt its entire form on any `project.*` event, a reconnect or the 30 s poll, even when nothing had changed. That dropped transient state such as a Test connection result, focus and a section's scroll.

## Decisions

- `load` remembers what it last drew (the project and machines it read). A refresh that reads the same thing returns without touching the page. Save and Discard pass `force` and always rebuild. A refresh that reads something new still rebuilds the whole form, as before; keeping state across a real change is not part of this task.
- The spec says so next to the existing rule that a refresh never rebuilds dirty fields.

## Test

`TestTheWorkViewInABrowser` in `internal/integration/browser` runs Test connection, triggers the page's project refresh, waits for the project read to complete, and asserts that the same result node is still in the page.

## Coordinator fix

The first version compared the whole of what the page read, the machines' live reports included, so on a real console (where each heartbeat changes a machine's load, memory and last-seen time) nearly every refresh still rebuilt the form. `settingsSignature` now compares only what the form shows: the project without its coordinator's live state, and each machine's ID, name, status, workers mark and home. A node test pins both sides.
