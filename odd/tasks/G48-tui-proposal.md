# G48 Terminal UI proposal

Branch `design/tui`. Proposal: [0014-tui.md](../../docs/proposals/0014-tui.md). Specs read: console-api.md ("Rules of every route", "Sign-in and the pages", "Sessions", "Events", "Messages", "Terminals", "Projects, approvals and switches"), security.md ("Access to the console", "Sign-in and sessions", "Local socket", "Machine terminals"), terminal.md ("Attach relay", "Pane view"), owner-requests.md, work.md (routes), and `cmd/atc`.

## Scope

A design for the owner's approval, no code: a terminal client of the console for an owner with no browser at hand (SSH from a phone, a tmux pane beside the coordinator, a headless machine). It covers who uses it, which views come first and which stay in the browser, three architectures, the choice of a Go TUI library, how attach reuses the existing relay, screen mock-ups at laptop and phone sizes, what the API lacks, risks, slices T1 to T6 with estimates, and open questions. The build is a separate backlog task; the specs change slice by slice once the owner decides.

## Decisions

- Recommend `atc tui`, a client of the existing owner API: an SSH server in `atc-tower` would add a listener to a console that listens on loopback only, and routing through `atcd`'s local socket would make the agents' door an owner door.
- The TUI signs in with the owner token typed at its terminal and keeps the cookie in memory only, so no file an agent could read holds an owner session; it sends the `Origin` and, in local mode, the `Host` the console already checks, so no route rule changes.
- Attach hands the whole terminal to the existing `lab.attach.v1` WebSocket, so the local terminal is the emulator and the relay is unchanged; a local `Enter ~ .` escape leaves an attach, because tmux's detach key is taken by an outer tmux.
- Bubble Tea and Lip Gloss over tview and plain tcell, because their model-update-view loop gives deterministic tests and golden files at phone widths.
- Sign-in from a tagged machine under `tailscale` access is left to the owner: the identity header that `tailscale serve` adds is missing there, and the options trade a layer of the access check for the phone-over-SSH case.

## Tests

None: the change is one proposal document and this record. `make hygiene` passed.

## Not done

The specs and the code, which follow the owner's decisions in slices T1 to T6 (backlog task G49).
