# Fleet mode on Tailscale: one console and several machines

Fleet mode runs the console (`atc-tower`) on one machine and a machine daemon (`atcd`) on every machine where your Claude Code and Codex sessions run. Each `atcd` connects out to the console over your tailnet, so the console never connects to a machine. `tailscale serve` publishes the console over HTTPS on the tailnet and tells it who is calling; the owner token proves that it is you.

This guide walks through a fleet from the console's setup to its last machine. The commands and their exact behavior are specified in [deployment.md](../specs/deployment.md#setup-and-teardown); the access rules are in [security.md, "The `tailscale` provider"](../specs/security.md#the-tailscale-provider). For a single machine, use [local mode](./local.md) instead.

The examples use three machines on the tailnet `example.ts.net`:

| Machine | System | Role |
|---|---|---|
| `alpha` | Linux | The console machine; also runs agent sessions |
| `beta` | Linux | A worker machine |
| `gamma` | macOS | A worker machine, and the owner's laptop |

The owner's Tailscale login in the examples is `owner@example.com`.

## Before you start

**The tailnet.**

- MagicDNS and HTTPS certificates are on for the tailnet (Tailscale's admin console, DNS page). `tailscale serve` needs both.
- Every machine of the fleet, and every device you browse from, is on the tailnet.
- The tailnet's access rules let your own devices and the fleet's machines reach the console machine on port 443, and nothing else reach it. A request from a tagged machine carries no identity headers, which is fine for `atcd`: it authenticates with its own credential, never with the header.

**The console machine** needs no database server: the console keeps its data in a SQLite file. If you already run Postgres (the suite runs on version 16), you can give it a database there instead (see [Postgres](#postgres)).

**Every machine that runs agent sessions** needs:

- macOS or Linux. On Linux, a systemd user session: you are logged in, or lingering is on (see [Keep the services running after logout](./local.md#keep-the-services-running-after-logout)).
- tmux.
- Claude Code (`claude`), Codex (`codex`), or both, signed in on that machine. CodeATC never copies a login between machines.
- The binaries `atc-tower`, `atcd` and `atc` in one directory on your `PATH`, installed with Homebrew (`brew trust bkuberek/tap`, then `brew install bkuberek/tap/codeatc`), from a release archive, or with mise (an install script is planned) ([deployment.md, "Releases"](../specs/deployment.md#releases)). Only the console machine runs `atc-tower`.

Run every command below as yourself, not as root, except `tailscale serve`.

## 1. Set up the console on alpha

```bash
atc-tower setup console --base-url https://alpha.example.ts.net --owner-login owner@example.com
```

`--base-url` is the console machine's MagicDNS name, the address you will open in a browser. It is optional: without it, the console takes its address from each request `tailscale serve` sends, and setup prints no join string for the first machine, so you make one in the Machines page after you sign in ([deployment.md, "The address of each request"](../specs/deployment.md#the-address-of-each-request)). `--owner-login` is your Tailscale login, in email format: the console lets a browser in only when the `Tailscale-User-Login` header that `tailscale serve` adds equals it.

Expected output, abridged:

```text
the console's time zone is America/Chicago; change it in Settings before the first night if it is wrong
the console was started at https://alpha.example.ts.net

The owner token, shown this once (`atc-tower setup console --new-token` makes a new one):

    3f9c2a...(64 hexadecimal characters)...e71b

Sign in at https://alpha.example.ts.net
Publish it on the tailnet with this command, as root (setup never runs it):

    tailscale serve --bg --https=443 http://127.0.0.1:8741

On the first machine, alpha, run:

    atcd setup lab-join-1.eyJjb25zb2xl...
```

Copy the owner token into your password manager now. Setup prints it once and writes only its SHA-256 digest to disk.

Setup writes the console's env file (`~/.config/atc-tower/env`, mode 0600) with `ATC_TOWER_MODE='fleet'`, the base URL when you gave one, the access provider (`tailscale`), your login and the token's digest, prepares the SQLite database in `~/.local/share/atc-tower/`, and installs and starts the console as a user service. It takes the same `--listen`, `--data-dir`, `--database-url`, `--time-zone` and `--new-token` flags as local mode ([local.md](./local.md#quick-start)); the time zone works as in local mode ([local.md, "Time zone"](./local.md#time-zone)). `--machine` names the machine the first join string is for: by default the console machine's short host name.

## 2. Publish the console on the tailnet

The console listens on `127.0.0.1:8741` only. Publish it with the command setup printed:

```bash
sudo tailscale serve --bg --https=443 http://127.0.0.1:8741
```

`tailscale serve` needs root unless you make your user a Tailscale operator. Prefer `sudo`: an operator lets every process of your user change the machine's Tailscale settings without a password, and every agent session runs as your user.

`--bg` keeps the setting across reboots. `tailscale serve status` shows it.

## 3. Sign in

From one of your devices on the tailnet, open `https://alpha.example.ts.net` and paste the owner token. The session lasts 12 hours.

A request that does not come through `tailscale serve` with your login is refused with `403 forbidden`, so the sign-in page itself only opens from your own devices.

### On a phone

To get alerts on a phone, install the console as an app. On Android, open the console in Chrome and choose **Install and create shortcut** in Chrome's menu, then **Install**, not **Create shortcut**. A shortcut opens in Chrome, and its alerts show as Chrome, with Chrome's icon. The installed app shows CodeATC's name and icon on its alerts and in Recents. It installs even though the console is reachable only on your tailnet: Chrome sends the app's name and icons to Google's installer itself. On iOS 16.4 or later, use Safari's **Add to Home Screen**.

Then open the installed app and sign in if it asks. On the Settings page, under Web Push devices, press **Enable on this device** and allow notifications. If you enabled alerts from Chrome or from a shortcut before, remove the shortcut and enable the device again from the app.

While the app is open, Android may show a notification from Chrome that says "Tap to copy the URL for this app". It belongs to Chrome, not to CodeATC. You can turn it off under that notification's category in Chrome's notification settings. CodeATC's alerts do not depend on it.

## 4. Join alpha

On alpha, run the command setup printed:

```bash
atcd setup lab-join-1.eyJjb25zb2xl...
```

```text
joined https://alpha.example.ts.net:443 as alpha (machine 01JZ8XKQ2M4V6N7P8R9S0T1U2V)
atcd was started: the machine alpha reports to https://alpha.example.ts.net:443
```

A join string works once and expires after one hour. `atcd setup` joins the console, writes `atcd`'s service env file, and installs and starts `atcd` as a user service. alpha appears on the console's Machines page within a few seconds, with the tmux sessions it finds.

If the console machine runs no agent sessions, skip this step. A later run of `atc-tower setup console` makes no new join string; make one on the Machines page.

## 5. Join beta and gamma

For each other machine:

1. On the console's Machines page, make a join string for the machine's name (`beta`). The name is the machine's short host name, in lowercase: a letter, then up to 31 letters, digits or hyphens.
2. On that machine, run:

   ```bash
   atcd setup <join-string>
   ```

   If the host name does not give the name you chose, add `--name beta`.

3. Check that the machine appears on the Machines page.

On gamma, `atcd` runs as the LaunchAgent `com.codeatc.atcd`, which logs to `~/Library/Logs/atcd.log`. On alpha and beta it runs as the systemd user unit `atcd.service` (`journalctl --user -u atcd`).

## 6. Settings

A fleet starts careful: new machines run no workers until you say so. On the console's Settings and Machines pages:

| Setting | Default in a fleet | What to do |
|---|---|---|
| Whether a machine runs workers (`allow_workers`) | Off | Turn it on for each machine where coordinators may launch workers |
| New machines run workers | Off | Turn it on if every machine you join later should take workers |
| A machine's worker cap | The default cap, 2 | Raise it for a machine with room for more sessions |
| Default coordinator machine | None | Choose the machine where coordinators start when a project names none. Until you do, a coordinator start is refused while more than one machine is enrolled |
| Time zone | The console machine's zone, stored by setup | Check it before the first night: once the console has counted days, the zone cannot change |
| Memory floor | 4 GiB | A machine with less free memory takes no new launch |

The settings live in the console's database, so they survive a reinstall and need no restart ([data-model.md, "Settings"](../specs/data-model.md#settings)).

## 7. Per-machine settings of the agent CLIs

These live in each machine's own configuration, which CodeATC does not write. Apply them with your own configuration management, or by hand:

- **Telemetry.** Claude Code and Codex send OpenTelemetry to `atcd`'s receiver on `127.0.0.1:7319`. The settings are the same on every machine: [metrics.md, "Native telemetry settings"](../specs/metrics.md#native-telemetry-settings).
- **Claude subscription windows.** One step in your Claude Code status line script writes the rate limits for `atcd`: [metrics.md, "Claude status line drop file"](../specs/metrics.md#claude-status-line-drop-file).
- **Messages to Claude Code sessions.** Set `"crossSessionInbound": "accept"` in `~/.claude/settings.json`, so that a session that bypasses permission prompts takes a message without asking: [messaging.md, "Claude Code"](../specs/messaging.md#claude-code).
- **Secrets for launched sessions.** Managed sessions run in tmux, not in your login shell. Variables they need, such as an API token, go in `~/.config/atcd/env` (mode 0600): [terminal.md, "Environment"](../specs/terminal.md#environment).
- **Lingering** on each Linux machine, so the services run while you are logged out: `loginctl enable-linger`.

## Postgres

To keep the console's data in Postgres, create a database and a user for it, and pass the URL at setup:

```bash
atc-tower setup console --base-url https://alpha.example.ts.net --owner-login owner@example.com \
  --database-url 'postgres://codeatc:<url-encoded password>@db.example.internal:5432/codeatc?sslmode=prefer'
```

The console applies its migrations at start. Backups are then yours (`pg_dump`). To move between SQLite and Postgres later, stop the console and use `atc-tower db copy` ([deployment.md, "The other commands"](../specs/deployment.md#the-other-commands)).

## Upgrade

Install the new release's binaries on each machine, then restart the services: `systemctl --user restart atc-tower atcd` on Linux (`atc-tower` on the console machine only), and `launchctl kickstart -k gui/$(id -u)/com.codeatc.atcd` on macOS. The units run the binaries by the path setup was started with, so an upgrade needs no new setup. Restarting `atcd` stops no agent session.

The console and `atcd` agree on a protocol version when `atcd` connects, so machines can be upgraded one at a time. Read the upgrade notes of the release first: [deployment.md](../specs/deployment.md#upgrading-an-existing-install-to-phase-a) lists the steps some releases need.

## Remove a machine or the fleet

- To remove a machine: on that machine, `atcd teardown` (add `--purge` to remove its state too), then revoke the machine on the Machines page.
- To remove the console: on the console machine, `atc-tower teardown` (add `--purge` to remove its env file, its SQLite database and backups, and the files of messages; a Postgres database is never dropped), then remove the `tailscale serve` setting (`sudo tailscale serve reset` clears every serve setting of the machine).

Teardown removes only files that setup wrote. Your tmux sessions keep running.
