# X170 Approvals before Machines

Branch `fix/x170-approvals-before-machines`. Specs: console-api.md ("Web UI"), owner-requests.md ("The badge").

## Scope

Approvals is the section the owner returns to most, so it moves ahead of Machines in the navigation.

- On a phone the tab bar is Sessions, Projects, Inbox, Approvals and More. Approvals carries its pending count as a badge, as Inbox does, with a tooltip ("N pending"); the More tab no longer carries a badge. Machines leads the More sheet, and More is the active tab on the Machines pages.
- On a desk Approvals sits immediately before Machines: Sessions, Projects, Approvals, Machines, Inbox, Schedules, Usage, Switches, Settings. Its tooltip is "Approvals, N pending".
- Routes, deep links and keyboard behaviour are unchanged.

## Decisions

- Inbox keeps its place after Machines on a desk; only Approvals moves.
- The More sheet's Approvals row and its count are gone, since Approvals is a tab; nothing else in the sheet has a count.

## Tests

`TestApprovalsComeBeforeMachines` (`internal/integration/browser/nav_order_test.go`), a desk and a phone in both schemes, checks the order of the links, the Approvals badge and tooltip, the absence of a badge on More, Machines leading the sheet, and More active on the Machines page. It fails on the code before this change (desk order `Machines,Inbox,Approvals`; phone tabs `Inbox,Machines,More`) and passes after.

## Not done

Nothing.
