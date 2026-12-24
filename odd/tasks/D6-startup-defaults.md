---
status: landed
---
# D6 Startup defaults

Branch `fix/startup-defaults`. Specs: deployment.md ("atc-tower serve", "The time zone", "The address of each request", "Old directories", "Exit statuses of setup and teardown", "Upgrading an existing install to phase A"), security.md, console-api.md ("Settings"), architecture.md ("Configuration").

## Scope

What kept an install of Lab Console from upgrading to v0.3.x without edits, or put it at risk:

- The old directories moved before the command line was read, so `--help` or a wrong flag moved a live install's directories. They now move only once a command starts its work.
- `-h` on setup, teardown and the other subcommands said only `flag: help requested`. It now prints the usage and the flags and exits 0; a wrong flag prints them on standard error and exits 2.
- A database with daily rollups and no stored time zone refused to start. It now stores `America/New_York`, the zone every release before phase A counted in, and logs it.
- Fleet mode with `tailscale` access refused to start without `ATC_TOWER_BASE_URL`. The console now takes its address from each request.
- The Homebrew formula cited a document that does not exist, and its caveats now name `brew trust`.
- The docs say what the time zone is for, how the first start picks it, how to see and change it, and that no variable is required.

## Decisions

- **Migrate after the environment is read.** `serve` reads its configuration, moves the directories, then reads it again: the default SQLite file is found in the data directory, which the move may have just renamed. A join string that does not parse is refused before the move too.
- **Help on standard output.** `-h` prints to standard output and exits 0, as `atcd help` already did; errors go to standard error with the flag list, as Go's `flag` package prints them.
- **One transaction for the default zone.** `store.SettleTimeZoneByDefault` takes the time zone's lock, reads the stored zone, checks for a `rollup` row and stores the pick only when nothing is stored. The policy (upgrade zone, machine zone, UTC) stays in `console.DefaultZone`, which setup shares. No migration changes.
- **The scheme of a request.** `X-Forwarded-Proto` when sent once; else https when the console terminated TLS; else http for a loopback `Host` and https for any other, because a request for another name reached the loopback listener through `tailscale serve`, which serves https only.
- **What stays required.** `ATC_TOWER_OWNER_TOKEN_HASH`, the credential, and `ATC_TOWER_OWNER_LOGIN` with `tailscale` access, whom the login header check admits. No default can stand in for either. `atcd` requires no variable.
- **Local access keeps a base URL.** Its Host check compares with it, so fleet mode with `local` access now takes the local default instead of refusing.

## Tests

- `go test -p 4 ./...` on SQLite and on Postgres 16.
- `node --test web/app/*.test.js`, `golangci-lint run ./...`, `make hygiene`, and the browser tests.
- New: nothing moves for `version`, `help`, `-h` and refused command lines of `atc-tower` and `atcd`; `-h` and wrong flags of each subcommand; an upgraded database (daily rollups, no zone) starts and stores `America/New_York`; a fleet console with no base URL signs in with a `Secure` cookie, checks `Origin` against the request, and makes join strings with the request's address; `setup console` without `--base-url`.

## Not done

- The `atc` subcommands still discard the flag package's help output; they move no directory.
- `atc-tower setup console` without `--base-url` cannot print a join string for the first machine, because nothing names the address before a browser request; the Machines page makes it.
