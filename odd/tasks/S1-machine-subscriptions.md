# S1 Machine subscriptions and provider sign-in

Branch `feat/machine-subscriptions`. Specs: console-api.md ("Subscriptions and provider sign-in", "Subscriptions in the UI", "Tests of the UI"), worker-protocol.md ("Heartbeat", "Open a session and negotiate", "On-demand relay WebSocket"), terminal.md ("Provider sign-in"), security.md ("Provider sign-in"), data-model.md ("Event catalog").

## Scope

The owner asked for two things on the Machines page. First, a view of each machine's provider accounts: for Claude Code and Codex, whether the CLI is signed in, the subscription it uses with its plan and current windows, the sessions that run on it there, and when it was last checked, with a refresh. Second, signing a provider in from the browser, with no SSH and no terminal: the console has the machine's `atcd` run the CLI's own login and shows the link; for Claude Code the owner pastes back the code the provider's page shows.

- A machine's page has a Subscriptions panel after Details (`web/app/accounts.js`), one card per provider, with Refresh, Sign in or Switch account, and a running sign-in's Continue.
- New owner routes in `internal/console/logins`: the view, a refresh, and start, read, code and cancel of a sign-in. Logins live in the console's memory only.
- Two relay kinds, `providers` and `login`, with the frames `providers_result`, `login_prompt`, `login_code`, `login_cancel` and `login_result`, behind the feature `provider_login`.
- `internal/daemon/login` runs `claude auth login --claudeai|--console` or `codex login --device-auth` in a private PTY, reads the link (and Codex's device code), types the code once with one Enter, and reports how it ended. Every end kills the CLI's process group.
- After a sign-in or a refresh, `atcd` asks the CLIs again at once, keeps the answer for the next heartbeat, and wakes subscription detection. Each provider of the heartbeat report gains `checked_age_ms`, so the console shows when it was checked.
- Events `provider.login_started` and `provider.login_finished`, without the code, link, device code or the CLI's message.

Nothing changes in the schema: no migration.

## Decisions

- **A relay, not desired state, carries the code.** The console already reaches a machine only through relays that `atcd` opens. A `login` relay lives for the whole sign-in, so the code goes once in a WebSocket frame and is never part of desired state, the journal or the database. A dropped relay kills the CLI, so a console restart or a lost link leaves nothing running.
- **Only three things leave the PTY:** the link, Codex's device code, and one status line that `atcd` sanitizes (no code, link, email address or token-looking run, at most 200 characters) and the console redacts again with its message redaction. The PTY echoes the pasted code, so the raw output never leaves `atcd`.
- **The link must be one of the provider's hosts.** `atcd` takes only an `https` link of `claude.ai`, `claude.com` or `anthropic.com` (Claude Code), or `openai.com` or `chatgpt.com` (Codex), and the console checks it again. Anything else is `unparsed`.
- **One Enter, no retries.** `atcd` types the code, waits 300 milliseconds, and sends one carriage return. If the CLI asks for the code again (a code of the wrong shape), the sign-in fails as `rejected` and the CLI is killed, rather than typing anything more. This follows the single-Enter rule of slash commands.
- **No browser on the machine.** The CLI runs with `BROWSER=true` and without `DISPLAY` or `WAYLAND_DISPLAY`, so it opens nothing on the machine's own screen.
- **Codex uses `--device-auth` only.** Plain `codex login` waits for a callback on the machine's `localhost`, which a browser elsewhere cannot reach.
- **Outcome from the exit status and a fresh check.** Exit 0 followed by a signed-in `auth status` or `login status` is `signed_in`. Exit 0 with a signed-out check is `not_signed_in`. Success messages are not parsed.
- **Limits.** One sign-in per machine and provider, a hard limit of 10 minutes (the console waits 15 seconds more for `atcd`'s answer), 60 seconds for the CLI to print its link, and finished logins kept 10 minutes for the views.
- **The confirm step.** It names the sessions that use the provider on the machine and says they keep their current sign-in until they restart. The route refuses a start without `confirm: true`.
- **A text field, not a password field, for the code.** A password field invites the browser's password manager to keep the code. The field has autocomplete off and is cleared as soon as the request leaves.
- **Switch account.** A provider that is already signed in shows "Switch account" instead of "Sign in". The flow is the same.

The CLIs' output was checked in a disposable PTY under a temporary home directory, never the real one, with Claude Code 2.1.353 and Codex 0.172.0. Claude Code prints an OSC 8 link and `Paste code here if prompted >`. A code without its `#` makes it print "That doesn't look like the full code…" and prompt again. A well-shaped wrong code prints "Couldn't log in: That code wasn't accepted…" and exits 1. Codex prints `https://auth.openai.com/codex/device` and a code like `XXXX-XXXXX` that expires in 15 minutes.

## Tests

- `internal/daemon/login`: fake CLIs (`logintest`) in a real PTY cover an accepted code, the Console method's flag, a wrong code, a code the CLI asks for again with no second Enter, a second code that is ignored, a slow CLI, one that exits early or never prints a link (`unparsed`, naming its version), the 10-minute limit, Cancel, atcd's shutdown, a lost relay, Codex's device code, one sign-in per provider, a missing CLI, and the environment. Each test checks that the CLI and its child process are gone, and that the code is not in the log. Parser tests cover the link, the device code, foreign hosts and the sanitized status line.
- `internal/console/logins`: an end-to-end path from the owner's routes through a real relay to `atcd`'s real handler (`loginhost`) and a fake CLI in a PTY. It covers signing in, a wrong code, Codex, Cancel (with the owner as the actor), the limit, a machine that never opens the relay, refusals (`confirm`, provider, method, `cli_missing`, `login_unsupported`, `login_in_progress`, `login_not_waiting`, `machine_unreachable`, unknown machine and login), codes of the wrong shape that are never echoed, owner-only access (no cookie 401, no Origin 403, a machine's bearer refused), refresh, and the view's subscription, windows and sessions. Each flow checks that the code reaches neither the console's log, `atcd`'s log, `atcd`'s journal, nor the events.
- `web/app/accounts.test.js`: the badges, button labels and reasons, windows, subscription text, the sessions sentence, state and reason sentences, the link check and the code check.
- `TestTheSubscriptionsPanelSignsAProviderIn` runs the panel and both flows in headless Chromium at 1440×1000 and 390×844, in light and dark, with screenshots of each step.
- `go test -race ./...` passes on SQLite and on Postgres 16 (data in tmpfs), 62 packages each, under a temporary home directory. `node --test web/app/*.test.js` passes 303 tests. `make lint` with golangci-lint 2.15.0 reports no issues. The whole browser suite (`-race -tags browser`) passes on Playwright's headless shell. The new browser test also passes three times in a row on Chrome for Testing 159 stable, which CI uses. A first run there failed once, because a click landed during the dialog's opening animation, so the test now waits for the dialog's animations to end before each click.
- `make hygiene` passes after the commit.

## Not done

- Claude Code's `--sso` and `--email` are not offered.
- Whether `BROWSER` stops Claude Code from opening a browser on macOS is unverified. At worst it opens the link on the machine's own screen.
- The panel shows the sign-in a heartbeat reported. Right after a sign-in it shows the login's result until the next heartbeat, within 10 seconds, carries the new check.
