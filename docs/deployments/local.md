# Local mode: the console and atcd on one machine

Local mode runs the console (`atc-tower`) and one machine daemon (`atcd`) on the machine where your Claude Code and Codex sessions run, with your browser on the same machine as the only client. It needs no database server, no Docker, and no network setup: the console keeps its data in a SQLite file, both services run as user services of your account, and nothing listens on anything but loopback.

This guide walks through a local install from the first command to teardown. The commands and their exact behavior are specified in [deployment.md, "Setup and teardown"](../specs/deployment.md#setup-and-teardown); the access rules are in [security.md, "The `local` provider"](../specs/security.md#the-local-provider). The examples use the machine name `laptop` and the default port 8741.

## Before you start

Local mode is for a machine with one user account. The console listens on loopback, and every account on the machine can reach loopback, so another user on a shared machine could reach your console's sign-in page. Do not use local mode on a machine that other people log in to.

The machine needs:

- macOS or Linux. On Linux, a systemd user session: you are logged in, or lingering is on (see [Keep the services running after logout](#keep-the-services-running-after-logout)).
- tmux.
- Claude Code (`claude`), Codex (`codex`), or both. Setup refuses to run without at least one, and warns when one of them is missing.
- The three binaries `atc-tower`, `atcd`, and `atc` in one directory on your `PATH`, for example installed with Homebrew (`brew trust bkuberek/tap`, then `brew install bkuberek/tap/codeatc`) or by mise.

Setup looks for tmux and the agent CLIs on your `PATH`, then in `~/.local/share/mise/shims`, `~/.local/bin`, `/opt/homebrew/bin`, `/usr/local/bin`, `/home/linuxbrew/.linuxbrew/bin`, `/usr/bin`, and `/bin`, the same places `atcd` looks.

## Quick start

Run setup once, as yourself, not as root:

```bash
atc-tower setup local
```

Expected output, on a machine whose host name is `laptop`:

```text
the console's time zone is Europe/Berlin; change it in Settings before the first night if it is wrong
the console was started at http://codeatc.localhost:8741
joined http://codeatc.localhost:8741 as laptop (machine 01JZ8XKQ2M4V6N7P8R9S0T1U2V)
atcd was started: the machine laptop reports to http://codeatc.localhost:8741

The owner token, shown this once (`atc-tower setup local --new-token` makes a new one):

    3f9c2a...(64 hexadecimal characters)...e71b

Sign in at http://codeatc.localhost:8741
```

Copy the owner token into your password manager now. Setup prints it once and writes only its SHA-256 digest to disk, so it cannot show it again.

Open the address it printed, `http://codeatc.localhost:8741`, and paste the token into the sign-in page. Your machine appears on the Machines page within a few seconds, with the tmux sessions it finds.

Setup takes these flags, all optional:

| Flag | Default | Meaning |
|---|---|---|
| `--listen ADDR` | `127.0.0.1:8741` | The loopback address and port the console listens on |
| `--data-dir DIR` | `~/.local/share/atc-tower` | The directory of the console's files: the database, its backups, and the files of messages |
| `--database-url URL` | SQLite in the data directory | A `postgres://` URL, or `sqlite:///absolute/path` for a SQLite file elsewhere |
| `--time-zone ZONE` | The machine's zone | The console's time zone, an IANA name such as `America/Chicago` ([Time zone](#time-zone)). Setup stores it once; later you change it in Settings |
| `--machine NAME` | The short host name | The machine's name in the console: a lowercase letter, then up to 31 letters, digits, or hyphens. Required when the host name does not give one, for example a host name that starts with a digit |
| `--new-token` | off | Make a new owner token (see [Replace the owner token](#replace-the-owner-token)) |

Setup checks every flag before it writes anything, with the console's own configuration rules. A wrong value exits with status 2 and names the flag or the variable it sets, never the value.

## Time zone

The console's time zone sets where each day of usage starts and ends (the daily totals, the usage page and its 7- and 30-day views), when the nightly backup and cleanup run (03:30), and when schedules fire. No variable is required:

- **The default.** The first start stores one zone and logs it, and setup prints it: `--time-zone` (or `ATC_TOWER_TIME_ZONE` for a console started by hand), else `America/New_York` for a database upgraded from a release before phase A that has counted days, else the machine's zone (`TZ`, else `/etc/localtime`), else `UTC`.
- **Seeing it.** The Settings page, the usage page, and `GET /v1/settings`.
- **Changing it.** In the Settings page, until the first night's count at 03:30. A change moves the day boundaries from then on and the next run of each repeating schedule. Once a day is counted, the zone is fixed and the page refuses a change: counted days keep the zone they were counted in. Setting `--time-zone` or `ATC_TOWER_TIME_ZONE` later changes nothing.

## What setup does and writes

Setup runs these steps in order, and stops at the first that fails:

1. Finds tmux and the agent CLIs.
2. Finds itself and `atcd` beside it, or on `PATH`.
3. Writes the console's env file, with a new owner token's digest when the file has none.
4. Prepares the database when it is new or when `atcd` has not joined: it applies the migrations, stores the time zone, and makes a join token for this machine.
5. Installs and starts the console's user service.
6. Waits until the console answers `GET /healthz`, for at most 30 seconds.
7. Runs `atcd setup`, which joins the console with the join token, writes `atcd`'s service env file, and installs and starts `atcd`'s user service. The join string goes to `atcd` in its environment, never on a command line that other processes can read.
8. Prints the owner token and the address to sign in at.

It writes these files:

| File | Holds |
|---|---|
| `~/.config/atc-tower/env` | The console's settings: `ATC_TOWER_MODE='local'`, the listen address, the data directory, the owner token's digest, and the database URL when you gave one. Mode 0600 |
| `~/.config/atcd/service.env` | The `ATCD_` variables that were set in setup's environment, such as `ATCD_LOG_LEVEL`, so they reach the service. Mode 0600 |
| `~/.local/share/atc-tower/atc-tower.db` | The console's database, with its WAL and lock files |
| `~/.local/state/atcd/` | `atcd`'s identity, credential, and journal |
| Linux: `~/.config/systemd/user/atc-tower.service` and `atcd.service` | The systemd user units |
| macOS: `~/Library/LaunchAgents/com.codeatc.tower.plist` and `com.codeatc.atcd.plist` | The LaunchAgents |

Every file setup writes starts with a comment that says which command wrote it, for example `# Written by atc-tower setup`. Setup never overwrites a unit or an env file without that comment, and teardown never removes one: both exit with status 1 and ask you to move the file away first. In an env file, setup changes only the variables it owns and keeps every other line, so you can add your own settings below its lines.

The units run the binaries by the path you started setup with, without resolving symbolic links. A mise shim or a Homebrew link therefore stays in the unit, and an upgrade of the binaries needs no new setup: restart the services after the upgrade.

## Signing in

The console's address is `http://codeatc.localhost:<port>`, a host name of its own. Browsers send a session cookie to every port of a host, so a cookie set for `127.0.0.1` or `localhost` would also reach any development server an agent runs on those hosts. A name that nothing else serves keeps the cookie to the console.

The console refuses every request whose `Host` is not that name and port, including requests to `http://127.0.0.1:8741` and `http://localhost:8741`. It answers `403 forbidden` with the message `open the console at http://codeatc.localhost:8741`. This check also stops a web page on another site from reaching the console through a DNS name that points at `127.0.0.1`.

Names that end in `.localhost` resolve to loopback by definition. Chrome, Firefox, and systemd-resolved resolve them without any configuration. Safari on macOS has not been verified. If your browser cannot open `codeatc.localhost`, add this line to `/etc/hosts`:

```text
127.0.0.1 codeatc.localhost
```

`atcd` does not need this line: it connects to `127.0.0.1` for any `.localhost` name.

Sessions last 12 hours. After that, the console asks for the owner token again.

## Keep the services running after logout

On Linux, systemd stops your user services when you log out, unless lingering is on for your account. Setup prints a reminder when it is off. Turn it on with this command:

```bash
loginctl enable-linger
```

If your system refuses, run `sudo loginctl enable-linger "$USER"`. On macOS, LaunchAgents run while you are logged in, and start again at login.

## Logs

Both services log to standard error, which goes to the service manager:

| System | Console | `atcd` |
|---|---|---|
| Linux | `journalctl --user -u atc-tower` | `journalctl --user -u atcd` |
| macOS | `~/Library/Logs/atc-tower.log` | `~/Library/Logs/atcd.log` |

Neither service logs a token, a credential, a request header, or a request body.

On Linux, `systemctl --user status atc-tower atcd` shows whether the services run and their last lines of log.

## Run setup again to repair an install

Setup is safe to run again with the same flags. On a working install it writes nothing, restarts nothing, and prints no token:

```text
the console runs at http://codeatc.localhost:8741
atcd runs: the machine laptop reports to http://codeatc.localhost:8741
Sign in at http://codeatc.localhost:8741
```

After a failure, a second run finishes what the first did not: it writes a missing unit, starts a service that is stopped, or joins `atcd` again after you removed its state. A unit that hit systemd's start limit is reset and started. When the console's database must be prepared while the console runs, setup stops the console, prepares the database, and starts it again.

### Join atcd again after removing its state

If you removed `atcd`'s state, for example with `atcd teardown --purge`, and kept the console's database, the console still lists the machine under its name. Run `atc-tower setup local` again with the same flags. Setup waits until the console has seen that no `atcd` runs for that machine, at most 40 seconds, then revokes it as you would on the Machines page, and joins `atcd` again under the same name:

```text
waiting up to 40s for the console to see whether a atcd still runs for laptop
stopping the console to prepare its database
revoked the earlier machine laptop (01JZ8XKQ2M4V6N7P8R9S0T1U2V): no atcd runs for it
the console was started at http://codeatc.localhost:8741
joined http://codeatc.localhost:8741 as laptop (machine 01JZ9B3D5F7H9K1M3P5R7T9V1X)
atcd was started: the machine laptop reports to http://codeatc.localhost:8741
Sign in at http://codeatc.localhost:8741
```

If a `atcd` still reports for that name, for example a second `atcd` with another state directory, setup revokes nothing and exits with status 2 and the message `another machine holds the name "laptop": revoke it in the console first`.

If a step after the env file fails, setup still prints the owner token it made, before the error. Keep it: the next run sees the token's digest in the env file and makes no new one.

### Change the port

The port is part of the console's address, and `atcd` keeps the address it joined. To move the console to another port, for example 9000:

1. Run `atc-tower setup local --listen 127.0.0.1:9000`. The console restarts on the new port.
2. Run `atcd teardown --purge` to remove `atcd`'s old identity.
3. Run `atc-tower setup local --listen 127.0.0.1:9000` again. Setup revokes the earlier machine, which no `atcd` reaches any more, and `atcd` joins the console at its new address under the same name.

## Replace the owner token

If you lost the owner token, or it may have leaked, make a new one:

```bash
atc-tower setup local --new-token
```

Setup writes the new token's digest to the env file, restarts the console, and prints the new token once. The old token stops working at once. Browsers that are already signed in stay signed in until their session ends, at most 12 hours after its sign-in.

## Back up and restore

On SQLite, the console copies its database every night at 03:30 in its time zone to `backups/atc-tower-YYYY-MM-DD.db` beside the database file, and keeps the newest 7 copies. A failed copy is logged and stops nothing else.

To restore a copy on Linux:

1. Stop the console:

   ```bash
   systemctl --user stop atc-tower
   ```

2. Copy the backup over the database, and remove the WAL files of the current one:

   ```bash
   cd ~/.local/share/atc-tower
   cp backups/atc-tower-2026-12-20.db atc-tower.db
   rm -f atc-tower.db-wal atc-tower.db-shm
   ```

3. Start the console:

   ```bash
   systemctl --user start atc-tower
   ```

On macOS, stop the console with `launchctl bootout gui/$(id -u)/com.codeatc.tower`, restore the file the same way, and start it again with `atc-tower setup local`.

The console refuses to start when another process holds the database's lock file, `atc-tower.db.lock`, so a second console never writes the same file. If you set `--database-url` to a Postgres database, backups are yours to make with `pg_dump`.

## Remove the install

To stop and remove both services and keep your data, run:

```bash
atc-tower teardown
```

A later `atc-tower setup local` installs the services again, with the same data, token, and machine.

To remove everything setup wrote, add `--purge`:

```bash
atc-tower teardown --purge
```

It removes the units, both env files, the console's database with its WAL, lock, and backup files, the files of messages, and `atcd`'s state. It removes files one by one, never a whole directory it did not make, and then each directory it emptied. It never removes `~/.config/atcd/env`, which holds your own secrets for launched sessions, and it never drops a Postgres database.

Stopping `atcd` stops no agent session: your tmux sessions keep running after teardown.

## Next steps

- Read [security.md, "Threat model of each provider"](../specs/security.md#threat-model-of-each-provider) for what an agent on the same machine can and cannot do with your console.
- Read [deployment.md, "Setup and teardown"](../specs/deployment.md#setup-and-teardown) for the exact rules of setup and its exit statuses, and [fleet-tailscale.md](./fleet-tailscale.md) for a console and several machines on a tailnet.
