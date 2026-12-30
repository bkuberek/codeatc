# X19 Claude Code's trust dialog at the start of a launch

Branch `fix/x19-trust-dialog`. Specs: terminal.md ("First-run dialogs", "Launch flow"), session-discovery.md ("Visible prompt fallback"), coordinators.md ("Dialogs at the start"), worker-protocol.md ("Desired state"), data-model.md (`projects.trust_own_worktrees`, `session.dialog_waiting`).

## Scope

Claude Code stops at "Trust this folder?" or "Trust this repository?" in a directory it has not opened. Such a process has written no registry file, so its session showed `starting` for as long as it waited, and nothing told the owner or the coordinator: after a new sign-in, four workers on one machine waited up to two hours.

This change:

- recognizes Claude Code's first-run dialogs (trust, theme, login, API key) on a pane, exactly, from real captures;
- reports a session at one of them as `waiting_for_input` with the new reason `awaiting_dialog`, so `atc answer` reaches it and `atc command` refuses it;
- has `atcd` answer the trust dialog with keys for the launch's own worktree or checkout when the project's new setting "Trust the project's own worktrees automatically" is on (the default);
- reports every dialog it leaves as `session.dialog_waiting`, once per launch, which the console turns into a notice to the coordinator that launched the worker and an inbox notice and operational notification (`worker_dialog`) to the owner.

## Decisions

- **Keys, not pre-trust.** Claude Code has no supported, documented way to trust a directory ahead of time: no flag, setting or variable, and the answer lives in `~/.claude.json`, whose format is private and which `atcd` does not edit. So `atcd` answers the dialog with keys after recognizing it row for row, and presses nothing on a screen it did not read.
- **What counts as the launch's own directory.** A checkout launch's checkout, shown as a folder; a worktree launch's worktree, shown as a folder or as opened from the checkout `atcd` added it to (the repository dialog names the main checkout, then "Opened from" the worktree). A directory launch has none. Paths compare as given and with symbolic links resolved, and with blanks taken out, because a narrow pane wraps a path inside a box at any character.
- **Keys and their checks.** Down, then Enter only once a new capture shows the same dialog with "Yes" selected. A key is pressed again only when the dialog shows unchanged 2 seconds later, at most 3 times each, so a late redraw never sends a key into the next screen. The watch lasts 60 seconds from the launch and ends 5 seconds after Claude Code's prompt shows.
- **Other dialogs are never answered.** The theme, the login method and the API key are the owner's choices, the last one about a credential.
- **The setting is per project** (owner decision, 2026-12-30; placement confirmed by the coordinator): `projects.trust_own_worktrees`, migration 0049 on SQLite and Postgres, default true, shown in Settings → Workers. The launch item carries it as the optional `trust_own_dirs`; an older `atcd` ignores it, and a newer one takes it absent as off.
- **Back to `starting`.** When the dialog goes and the provider has still said nothing, discovery reports `starting` again, dated after the dialog, rather than keeping a stale `waiting_for_input`.

## Tests

The captures in `internal/tmux/testdata/first-run` are Claude Code 2.1.353 in a disposable tmux server under a temporary home with an invented API key and an unreachable model endpoint, in scratch repositories: a worktree, a main checkout, a plain folder, a 50-column pane that wraps the paths, the theme picker, the login menu and the API key question. The same run checked that Down moves the selection to "Yes", that Enter dismisses the dialog, and that the answer is recorded for the repository, so its other worktrees are not asked. The real CLI's processes and tmux server were stopped afterwards.

- `internal/tmux`: the recognizer reads every capture, names exactly the captured paths, and refuses lookalikes: a dialog quoted above a composer, a changed title, choice, footer or warning, two selection markers, no rule, and the existing idle, busy and permission captures.
- `internal/discovery`: a fake Claude Code in a real disposable tmux pane, with no registry file, shows each first-run capture and is reported `waiting_for_input` with `awaiting_dialog`, then `starting` again once Claude Code's prompt shows.
- `internal/daemon/terminal`: a fake Claude Code that draws the trust dialog row for row and reads keys one at a time. With the setting on, a worktree launch and a checkout launch go on past the dialog in the same process, and nothing is reported. With the setting off, a dialog naming another folder or another repository, and the theme picker, each produce one `session.dialog_waiting` with the right cause, and the selection stays on "No, exit". A unit test refuses directory launches, another checkout and another worktree.
- `internal/console/coordinators`: a project trusts its own worktrees by default and its launch items say so, and not once it is turned off; a `session.dialog_waiting` tells the coordinator (with `atc screen` and `Down Enter`) and the owner once, and a repeat or a report about another launch tells no one.
- `internal/integration/browser`: the Settings → Workers checkbox, checked by default, turned off and on again with Save, on a desktop and a phone viewport.

Validation, with Go 1.26.12 and `-race` under temporary homes: `internal/tmux/...`, `internal/protocol/...`, `internal/discovery/...`, `internal/daemon/...`, `internal/store/...`, `internal/console/...`, `internal/integration/...` and `cmd/...` on SQLite; `internal/store/...`, `internal/console/...` and `internal/integration` on a disposable Postgres 16 in tmpfs; `node --test web/app/*.test.js`; the project settings browser tests; `make stress` for the new tests; `make lint`; `make hygiene`. Three partial-migration tests in `internal/store` add and drop the new column by hand, as they already do for `machines.worktree_root`.

## Not done

Claude Code's terms dialog was not seen in this run and is not recognized; a session stopped at it stays `starting` as before. A dialog that first shows after the 60-second watch is shown as `awaiting_dialog` by discovery but not reported to anyone. Claude Code releases after 2.1.353 may draw the dialogs differently; an unrecognized dialog is never answered.
