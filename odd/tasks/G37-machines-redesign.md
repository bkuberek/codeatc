# G37 Machines page redesign

Branch `feat/machines-redesign`. Specs: console-api.md ("Web UI": Versions, Health in the UI, The Machines list, the UI's browser tests), metrics.md ("Subscription names", "When the Health panel reads", "Tests of machine health").

## Scope

The Machines list was a ten-column table whose health reasons wrapped inside a narrow cell, so rows grew five or six lines tall and uneven. It showed reachability, a warning count and health as three badges for one idea, resources as a run-on line of text, and full account emails. This task redesigns the list and fixes a stale version comparison:

- One status per machine: a dot and a word from reachability and health together (healthy, warning, critical, unknown, unreachable), with the number of its notes. The status is a button; a press, Enter or the pointer resting on it opens a popover with the health's reasons and the report's warnings. The popover stays open across a refresh of the list and closes on Escape or a press elsewhere.
- CPU, memory and disk as meters: the share used and a thin bar, coloured by the reason of its metric, muted while the state is unknown. Load shows beside CPU only while a reason has the load's metric; otherwise it is in CPU's title.
- Workers as live workers against the cap ("2 / 4") with a bar, and the live sessions under it.
- Providers as chips in the brand's colour with the account's domain or a short name and the weekly window's use as a bar along the chip's foot. The full account is the chip's title and its screen-reader text; no email shows in the row.
- The system as an OS glyph with the OS's name and the architecture, under the machine's name. atcd muted when it matches the console, flagged otherwise. Heard as a relative time, red when stale.
- A fleet line under the title: machines, sessions, workers against the caps that take them, and a count for each status that is not healthy (critical, warning, unknown, unreachable, revoked).
- On a phone each machine is a card: name and status, the three meters side by side, workers and Heard, the chips, atcd.
- The Machines list and a machine's page read the console's version again with each read, so a tab left open across a console upgrade no longer flags every atcd as "newer than console".

The list is `web/app/fleet.js` (`LabFleet`). The old Health and Resources cells and their key-numbers function leave `health.js`. A machine's page is unchanged except for the version read.

## Decisions

- **Disk is shown as used, not free.** All three meters fill toward trouble, so the columns compare at a glance; the free share of the fullest volume stays in the disk meter's title.
- **Workers are `live_workers` against `effective_worker_cap`**, the numbers the cap applies, with `live_sessions` under them, so the session count the list showed before stays.
- **The fleet's worker capacity counts reachable machines that take workers.** A machine that is unreachable or not taking workers adds its workers but not its cap.
- **The status's notes include the report's warnings** (for example `otlp_unavailable`), which the old list showed as "1 warning"; they count toward the number beside the status but do not change the status word, which follows health.
- **The chips' weekly use comes from `GET /v1/usage/windows`**, read with the list. A failed read leaves the chips without bars rather than failing the list.
- **A chip's label is an email's domain or the display name cut to 18 characters.** Two accounts on one domain share a label; the title tells them apart.
- **The console version is read again with each read of the Machines pages** instead of being invalidated on the live feed's reconnect: it is one small request per read, and it is testable without dropping the event stream.
- **Heard turns stale after a minute**, twice the heartbeat's 30 seconds of grace, or as soon as the machine is unreachable.
- **The fleet line says "all healthy" only when every machine's status is healthy.** A reachable machine with no report, or a stale one, is counted as "N unknown", and a revoked machine as "N revoked".
- **The popover is a non-modal dialog.** A press or Enter moves the focus into it, labelled with the machine and status and described by its notes; Escape or Tab gives the focus back to the button. A hover opens it without taking the focus.
- **The popover is bounded to the window.** It takes the side of the button that fits it, or the roomier side with a maximum height, and scrolls its notes.
- **The popover is a manual `popover`** in the top layer, so the table's horizontal overflow cannot clip it, placed under its button and kept inside the window.

## Tests

- `node --test web/app/*.test.js`: 471 pass, with `web/app/fleet.test.js` covering the status, notes, meters, workers, account labels, chips and weekly use, system, heard, atcd and the fleet line. `theme.test.js` checks the new colour pairs in both themes.
- `TestTheMachinesListInABrowser` (new): five machines (healthy, a load warning, critical with a report warning, never heard, reachable with no report), at 1440 by 900 and 390 by 844 in both schemes. It checks every row, the fleet line, that no email shows, one row height on a desk, no sideways scroll and no cell cut off, the popover by press, Enter, Escape, hover and across a refresh, and that a newer console version flags atcd on the next read.
- `TestTheMachinesListInABrowser` also has a reachable machine with no report: the fleet line counts it as unknown, and the dialog's role, label, description and focus, Escape and Tab, and a long list of notes from a status at the foot of the window are checked at both sizes.
- `TestTheMachineHealthInABrowser` reads the new statuses and meters and gamma's reasons from its popover.
- The browser tests that open the Machines pages pass with the headless shell: the two above, `TestTheVersionShowsInTheApp`, `TestTheRadarDrawsAThousandBlips`, `TestSessionsProjectFilterAndSectors`, `TestAMachinesPageEditsItsWorkerCap`, `TestWorktreeRootsInBrowser`, `TestTheCreditsPage`, `TestTheSubscriptionsPanelSignsAProviderIn`, `TestTheCheckoutsInABrowser`, `TestSubscriptionsKeepsUnchangedCards`, `TestSubscriptionsCardKeepsFocusAndPressAcrossARemoval`, `TestHealthTileKeepsFocusAndPressAcrossARemoval` and `TestLaunchQueueInBrowser`. The three changed tests also pass with full Chromium.
- `scripts/stress.sh -tags browser` on the three changed tests: 20 runs each under load with `-race`.

## Not done

- The footer's console version is still read once per page load; only the Machines pages compare versions.
- The machine's page Details panel still lists subscriptions by their full display name.
