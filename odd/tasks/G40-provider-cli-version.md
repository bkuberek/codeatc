# G40 Provider CLI version on the Machines page

Branch `feat/g40-provider-cli-version`. Specs: worker-protocol.md ("Heartbeat"), terminal.md ("Environment"), console-api.md ("Machines", "The Machines list", the UI's browser tests).

## Scope

The Machines list showed each machine's subscriptions as chips but not which provider CLI each machine runs, and the weekly limit only as a thin bar. `atcd` already sent each CLI's `--version` in its reports, unbounded and run with its whole environment, and the console kept it only inside the raw report. This task:

- Reads the version from the binary `atcd` launches with only the base variables, `LANG` and the tool directories as `PATH`: never the env file, the SSH agent or the rest of `atcd`'s environment. The tmux check runs the same way.
- Keeps a version while the binary is the same (its path after symbolic links, its size and its modification time) for up to an hour, so rechecks and relays do not start the CLI again. A version that cannot be read is unknown, not an error, and is asked for again on the next pass.
- Bounds the version, which the CLI prints and is therefore untrusted: at most 32 characters, a digit first, then ASCII letters, digits, `.`, `+` and `-` (`protocol.CLIVersion`). `atcd` drops anything else, and the console drops it again from a report, a session-open manifest and a `providers_result` before storing or relaying them, and from a stored report when it builds a view.
- Adds `providers` (`provider`, `present`, `version`, `sign_in`) to the machine view. `atc hosts --json` and the Subscriptions panel already carried the version.
- On the Machines list, desk and phone: the weekly limit's share inside each chip after the account ("example.com · 61%"), in the bar's colours; the CLI version under each chip in small muted text, never flagged against other machines; and a tooltip with the chip's details (provider, account, CLI version, the weekly limit with its reset, the subscription's other windows, when they were last read), on hover, focus or a press, which also reaches screen readers as the chip's description.
- Shows the load per core under CPU on every machine that reports it, muted, and in a reason's colour only while a reason has the load's metric.

The machine detail page already showed the CLI version in its Subscriptions panel and is unchanged. No migration: the version travels in the provider JSON the reports already have.

## Decisions

- **The version check gets the base environment, not the agents' one.** The agents' environment includes the env file, which holds secrets; `--version` needs none of it. The base variables still find mise shims and Homebrew binaries, as a launch does.
- **The cache key is the binary, plus an hour.** A mise shim stays the same file when mise switches versions, so the hour bounds how long such an upgrade shows the old version. A failed read is not cached.
- **A bad version drops the version, not the report.** Refusing the report would make one odd CLI hide a machine's resources and health.
- **The console cleans on receipt and again on read.** Cleaning on receipt keeps the store clean; cleaning on read covers reports stored before this change.
- **The chip is a button.** It takes the focus, which is how a tap opens the tooltip on a touch screen and how a keyboard reaches it. The tooltip is `aria-hidden`; the same lines are the chip's `aria-describedby` text, so a screen reader gets them without the tooltip.
- **The tooltip opens under the version line** so it never covers it, and stays open across a refresh while its chip keeps the focus.
- **The bar is the weekly window**, as before (`weeklyOf` picks `window_name` `weekly`); the share in the chip is the same reading, rounded.
- **The list is narrower elsewhere to fit the wider chips at 1440 px:** the meters' minimum width is 5.5rem (it was 6.25rem; the bar keeps its 3rem minimum) and the Machine column's 9rem (its content is about 9rem). Rows keep one height: the version line is 10.5 px with no gap, so a chip and its version are no taller than the Machine cell.

## Tests

- `internal/protocol`: `CLIVersion` keeps short plain versions and refuses long ones, control and markup characters; `CleanProviderVersions` drops only the bad ones.
- `internal/daemon` with fake CLIs: a version longer than 32 characters is unknown; `--version` runs once for one binary within the hour and again after the binary changes or an hour passes; an unreadable version is unknown, still signed in, and asked for again; the version check's environment holds only the base variables, `LANG` and `PATH`, not a variable of `atcd`'s own environment or of the env file. The first, second and fourth fail on the base.
- `internal/console`: a heartbeat with a good and a bad version keeps the report, stores and serves only the good version in `providers` of `GET /v1/machines` and `GET /v1/machines/{id}`; a machine with no report has `providers: []`; a manifest's bad version is dropped. They fail on the base.
- `node --test web/app/*.test.js`: chips carry the version, the share and the details (account, CLI, weekly limit with its reset, the 5-hour window, the last read); the load is always present and marked only by its reason.
- `TestTheMachinesListInABrowser`: the share in each chip with its colour, the version under each chip (a different Claude Code version on `beta`, no flag), each chip's description, its tooltip on a press and the focus, across a refresh, closed by Escape, under the pointer on a desk, not covering the chip or its version; the load under CPU on every reporting machine, marked only on `beta`; one row height and nothing cut off at 1440 by 900; at 390 by 844 as cards. `TestTheMachineHealthInABrowser` reads the unmarked load on `alpha`.
