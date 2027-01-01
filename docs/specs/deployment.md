# Deployment

This spec defines how CodeATC is installed and run: the release archives, the commands of each binary and their defaults, the service units, setup and teardown, the names kept from before the rename to CodeATC, the upgrades that need a step of the owner's, and the hygiene check that keeps any one owner's deployment out of this repository.

CodeATC runs in one of two modes, from the same binaries ([proposal 0001](../proposals/0001-portable-deployments.md)):

- **Local:** the console and one `atcd` on one machine, reached only from that machine's browser, with the database in a SQLite file. [docs/deployments/local.md](../deployments/local.md) walks through an install.
- **Fleet:** one console and an `atcd` on each of several machines, reached over a private network that proves who the caller is: Tailscale or an authenticating reverse proxy ([proxy fleet example](../deployments/fleet-proxy-header.md)). [docs/deployments/fleet-tailscale.md](../deployments/fleet-tailscale.md) walks through an install with placeholder machines.

Each machine that runs agent sessions needs tmux and at least one of Claude Code and Codex. The console needs no other service: its database is a SQLite file unless the owner gives it a Postgres database ([data-model.md](./data-model.md#storage)). Metrics are built into the console and `atcd`, so no observability stack is needed; an owner who runs an OpenTelemetry collector can have `atcd` forward to it ([metrics.md](./metrics.md#optional-forwarding)).

## Releases

This repository publishes with GoReleaser from GitHub Actions on manual dispatch and daily at 06:17 UTC. The workflow selects the newest first-parent commit on `main` with successful required push-CI jobs (`tests`, `lint`, `hygiene`, and `setup-local`, in any one attempt; a failed non-required quarantine job does not disqualify it), no older than the current tag, and batches every commit since that tag into one svu version when a `feat`, `fix`, `perf`, or breaking commit warrants it ([versioning.md](./versioning.md)). Open ledger issues labeled `ci-failure` AND (`untriaged` OR `bug`) with failing commits at or before the candidate block publication; the summary links the blockers. Dispatch can bypass named issues, recorded in release notes, or preview with `dry_run` without tagging or publishing. With no new tag, scheduled runs publish nothing; a non-dry manual run from main republishes the newest tag to repair publishing. The workflow tags the commit `v<version>`, and GoReleaser builds the release from that tag:

- Archives for `darwin/arm64`, `darwin/amd64`, `linux/amd64`, and `linux/arm64`, named `codeatc_<version>_<os>_<arch>.tar.gz` (`<version>` without the tag's `v`), each holding `atc-tower`, `atcd`, `atc` and `lab` (a symbolic link to `atc`, [Renamed from Lab Console](#renamed-from-lab-console)) at the archive root, plus `checksums.txt`.
- The web UI is embedded in `atc-tower`, so there are no separate assets.

The Homebrew formula and the install script install these archives ([packaging/README.md](../../packaging/README.md)); so can any tool that installs GitHub release assets at a pinned version, such as mise's `github:` backend. A service runs its binary by the path setup was started as ([Units](#units)), so an upgrade replaces the binaries and restarts the services, and needs no new setup.

### Go version

The whole module builds with Go 1.26.12, pinned in `go.mod` (`go 1.26.12`), in `mise.toml` for development, and in CI through `setup-go` reading `go.mod`. The `darwin` archives start on macOS 12 Monterey and later, which matters for Intel Macs that cannot upgrade past macOS 12, and the Go release notes set each release's minimum macOS:

- Go 1.25: "Go 1.25 requires macOS 12 Monterey or later." (<https://go.dev/doc/go1.25#darwin>)
- Go 1.26: "Go 1.26 is the last release that will run on macOS 12 Monterey. Go 1.27 will require macOS 13 Ventura or later." (<https://go.dev/doc/go1.26#darwin>)
- Go 1.27: "Go 1.27 requires macOS 13 Ventura or later; support for previous versions has been discontinued." Its linker also defaults the Mach-O minimum macOS to 13.0.0 (<https://go.dev/doc/go1.27#darwin>), so a `darwin/amd64` binary built with Go 1.27 does not start on macOS 12.

Go 1.26 is therefore the newest release whose binaries start on macOS 12. A snapshot build of the `darwin/amd64` binaries with Go 1.26.12 reports `minos 12.0` in `otool -l` (`LC_BUILD_VERSION`). One toolchain for every target is simpler than a split build, so all four platforms use it. Go 1.26 stops receiving fixes when Go 1.28 ships. Before then, either drop macOS 12 or build only the `darwin/amd64` archive with Go 1.26 and the rest with a newer Go.

## Commands and defaults

The services run each binary with exactly these commands and no flags. Everything a command needs comes from its environment and its state directory, so a service unit never changes with a release.

### `atc-tower serve`

`atc-tower serve` is the console. It reads nonsecret configuration from the environment and reads `ATC_TOWER_DATABASE_URL` and `ATC_TOWER_OWNER_TOKEN_HASH` directly from `ATC_TOWER_SECRETS_FILE` (default `~/.config/atc-tower/secrets`). The secrets file contains `KEY='value'` lines, blank lines, and `#` comments; only these two keys are accepted. It must be a regular file owned by the console user with exactly mode 0600; symlinks, malformed lines, unknown keys, and unreadable files are refused without echoing their contents. An explicitly named missing file is refused. A missing default file permits the one-release environment fallback: each secret present in the environment produces a startup log warning naming the variable and migration step, even if the file overrides it. File values win. The next release will refuse environment secrets. Never source the secrets file into the service environment.

The environment holds the **bootstrap settings**: what the console needs before it can read its database. Everything else the owner can change is a **runtime setting**, stored in the database and changed in the console's Settings page ([data-model.md](./data-model.md#settings)). No hostname, tailnet, user, home path or time zone is a default in the code.

| Variable | Default | Meaning |
|---|---|---|
| `ATC_TOWER_SECRETS_FILE` | `~/.config/atc-tower/secrets` | Absolute path of the private secrets file, read by the console itself |
| `ATC_TOWER_MODE` | `fleet` | `fleet` (a console and an `atcd` on each of several machines) or `local` (the console and one `atcd` on one machine). The mode picks the defaults marked below and nothing else: no build flag, no other behavior. Any other value is a configuration error. An existing install leaves it unset |
| `ATC_TOWER_DATABASE_URL` | none: SQLite | The database ([data-model.md](./data-model.md#storage)). Unset, the console uses SQLite in the file `atc-tower.db` of `ATC_TOWER_DATA_DIR`, or `lab-console.db` there from before the rename ([Old directories](#old-directories)). `sqlite:///absolute/path/atc-tower.db` names another SQLite file. A `postgres://` or `postgresql://` URL selects Postgres, for example `postgres://codeatc:<url-encoded password>@db.example.internal:5432/codeatc?sslmode=prefer`; an existing install keeps its URL and stays on Postgres. Any other scheme, or a relative SQLite path, is a configuration error |
| `ATC_TOWER_OWNER_TOKEN_HASH` | none, required | SHA-256 of the owner token: 64 hexadecimal characters, in either case (kept in lowercase) |
| `ATC_TOWER_ACCESS` | `tailscale` in `fleet` mode, `local` in `local` mode | The access provider: who may use the console ([security.md](./security.md#access-to-the-console)). `tailscale`, `local`, or `proxy-header`; any other value is a configuration error |
| `ATC_TOWER_PROXY_IDENTITY_HEADER` | none | Required with `proxy-header`: an `X-` HTTP token, excluding `X-Forwarded-*` and `X-Real-IP`; the proxy replaces client copies with one authenticated owner identity |
| `ATC_TOWER_PROXY_TRUSTED_ADDRESSES` | none | Required with `proxy-header`: comma-separated literal loopback IPs, no ports, zones, CIDRs, host names, or empty entries. Only actual connection peers establish trust; all routes reject other peers |
| `ATC_TOWER_OWNER_LOGIN` | With `tailscale` or `proxy-header` access: none, required. With `local` access: the OS user (`USER`, else the name `os/user` gives for the process's user ID) | The owner's login: what events, join tokens and sessions record as the owner. With `tailscale` access it is the owner's Tailscale login name, in email format, and the `Tailscale-User-Login` header must equal it, compared case-insensitively after trimming whitespace. It holds no space or control character |
| `ATC_TOWER_BASE_URL` | With `tailscale` access: none, and the console takes its address from each request ([The address of each request](#the-address-of-each-request)). With `local` access, in either mode: `http://codeatc.localhost:` and the port of `ATC_TOWER_LISTEN` (`http://codeatc.localhost:8741`), a host name of the console's own, so its session cookie reaches no other server on the machine ([security.md](./security.md#the-local-provider)) | With `proxy-header`, an explicit HTTPS URL is required and pins Origin and Secure cookies. The console's public address. Join strings carry it, the `Origin` check compares with it, the `local` provider's Host check compares with it, and the session cookie is `Secure` when it is `https://`. An `http://` value is accepted for a loopback host only (a loopback address, `localhost`, or a name that ends in `.localhost`), as the join string requires. Optional with `tailscale` or `local`: set it when the address the console's requests arrive with is not the one machines should join, or to pin it |
| `ATC_TOWER_LISTEN` | `127.0.0.1:8741` | Where the console listens: a loopback address and a port (or `localhost`). Any other address is refused in every mode and with every provider. Port 0 picks a free port, for tests |
| `ATC_TOWER_DATA_DIR` | `~/.local/share/atc-tower` (below `HOME`) | An absolute path (mode 0700): the console's files. On SQLite, the database `atc-tower.db` (0600) with its WAL files and its lock file `atc-tower.db.lock`, and the nightly copies in `backups/` ([data-model.md](./data-model.md#sqlite-file)); the console makes the directory at start. The files of messages, in `attachments/` (mode 0700, each file 0600, kept 7 days; [messaging.md](./messaging.md#attachments)), made at the first upload. Without it and without `HOME`, a Postgres console takes no attachment, and a SQLite console without `ATC_TOWER_DATABASE_URL` cannot start (a configuration error). A relative path is a configuration error |
| `ATC_TOWER_TIME_ZONE` | none: the console picks the zone ([The time zone](#the-time-zone)) | Optional. An IANA zone name, read only while the `time_zone` setting is not stored yet: the start stores it, and from then on the variable is not needed (step 4 below). An invalid name, one that `time.LoadLocation` does not load from the zone data embedded in the binary, is a configuration error |

Two variables are required, because no default can be safe:

- `ATC_TOWER_OWNER_TOKEN_HASH`, always: it is the owner's credential, and a default would be a credential anyone could read in this repository. Setup writes it.
- `ATC_TOWER_OWNER_LOGIN`, with `tailscale` access: it is whom the `Tailscale-User-Login` check lets in, and no default names the owner. Any guess (the OS user, the first login that signs in) would let another member of the tailnet who learns the token in.

Every other variable has a default, so an install that sets only these two starts: `fleet` mode, `tailscale` access, the base URL of each request, `127.0.0.1:8741`, the data directory below `HOME` with its SQLite database, and the time zone of step 4. `ATC_TOWER_DATABASE_URL` is optional too, but an install on Postgres must keep it: unset, the console starts on a new, empty SQLite file, and cannot know that a Postgres database was meant. `atcd` requires no variable: its state directory, receiver address and log level have defaults, and the join string can be an argument.

The constants these variables and the runtime settings replace are listed in [architecture.md](./architecture.md#configuration).

At start the console does these things in this order, and each failure ends the process:

1. It reads and checks the environment. A missing or invalid variable is a fatal configuration error. The message names every variable that is wrong and never repeats a value.
2. It opens the database. On SQLite it makes the data directory (0700), takes the lock file, and stops with exit status 1 when another process holds it ([data-model.md](./data-model.md#sqlite-file)); then it opens the file. On Postgres it connects: an unreachable database (connection refused, a server that is starting up, a timeout) is retried 5 times, waiting 1, 2, 4 and 8 seconds, which is 15 seconds in all, and is then fatal. A refusal the database gives (a wrong password, no such database) is fatal at once, because waiting cannot cure it. A connection string the driver cannot read is a configuration error.
3. It applies the migrations ([Database migrations](#database-migrations)) and logs the backend and the schema version (`the database is ready`). A schema newer than the binary, or an applied file that differs from the embedded one, is fatal, and the message says to run a newer `atc-tower`.
4. It reads the runtime settings into memory ([data-model.md](./data-model.md#settings)) and settles the time zone, in this order:
   - A stored `time_zone` is the zone. When `ATC_TOWER_TIME_ZONE` is also set, the console logs that the variable can be removed, or, when it names another zone, that it is ignored and the zone is changed in Settings.
   - With no stored zone and `ATC_TOWER_TIME_ZONE` set, the console stores it (`console.settings_changed`, actor `system`) and logs it. Step 1 has checked that the binary loads it, which is all the rollup needs: it computes the days in Go ([data-model.md](./data-model.md#storage)).
   - With neither, and daily rollups already counted (`usage_daily` holds a `rollup` row), the database comes from a release before phase A, and every such release counted its days in `America/New_York` (`console.UpgradeTimeZone`). The console stores that zone and logs a warning that names it. Days already rolled up must not move, so no install of that kind takes its host's zone.
   - With neither and no daily rollup, the install has counted no day, and the console stores the zone of its machine: `TZ` when it names a zone `time.LoadLocation` loads, else the zone `/etc/localtime` links to (the part of the link target after `zoneinfo/`), else `UTC`. It logs a warning that names the zone and says to change it in Settings. An install made with `setup` never comes here: `setup` stores the zone before the console's first start ([Setup and teardown](#setup-and-teardown)), so this is what a console started by hand gets.

   The last two cases are one transaction (`store.SettleTimeZoneByDefault`): under the time zone's lock it reads the stored zone, checks for a `rollup` row, and stores the zone only when none is stored, so two consoles starting at once store one zone, and a start with a stored zone writes nothing. No case refuses to start: the time zone needs no variable.
5. It listens on `ATC_TOWER_LISTEN`, logs one line with the address, the version, the mode and the access provider, and serves. Background jobs start with it: the expiry sweep every 5 seconds (machines whose heartbeat is older than 30 seconds, launches no machine took, messages and approvals nobody answered), the retention job every night at 03:30 in the console's time zone ([data-model.md](./data-model.md#retention)), and the sweep of attachments every 10 minutes.

Tests of startup wait for a bound-listener signal from the Serve instance before probing HTTP. A response from a previously released port does not establish that this instance finished its migrations or started listening.

Step 1 also applies the access provider's own checks, and a failure is a configuration error (exit status 2) that names the variable: the `tailscale` provider needs `ATC_TOWER_OWNER_LOGIN`, and the `local` provider needs a loopback host in `ATC_TOWER_BASE_URL` ([security.md](./security.md#what-refuses-startup)).

### The time zone

- **What it is for.** The console's day: where a day of usage starts and ends in the daily rollup, the usage page and the stats ("today", 7 and 30 days), when the nightly retention and backup run (03:30), and when cron schedules fire ([data-model.md](./data-model.md#settings)).
- **No variable is required.** On its first start the console stores one zone and logs it (step 4): the stored zone if there is one; else `ATC_TOWER_TIME_ZONE`; else `America/New_York` when the database holds daily rollups from a release before phase A, the zone those were counted in; else the machine's zone (`TZ`, else `/etc/localtime`); else `UTC`. `setup` does the same, with `--time-zone` in the variable's place.
- **Changing it.** In Settings (`PATCH /v1/settings`) at any time. UTC usage slots are summed into display days. Legacy days retain their original zone and epoch coverage. A change moves the next run of each active cron schedule and the next 03:30 local retention run; once-schedules keep their instant. `ATC_TOWER_TIME_ZONE` changes nothing once a zone is stored. U2 requires a backup and owner approval before a homelab upgrade because migration 0043 backfills retained minutes and changes history reads.
- **Seeing it.** The Settings page, `GET /v1/settings` (`time_zone`), the usage page, which names the zone of its days, and the console's log line at the start that stored it.

### The address of each request

With `tailscale` access and no `ATC_TOWER_BASE_URL`, nothing names the console's public address before a request arrives, and the console takes it from the request, as the release before the rename did with its compiled-in name. The request passed the access provider's gate, and the console listens on loopback only, so it came through `tailscale serve` (or a process on the console machine, which needs no forgery to reach it). `tailscale serve` sends the name it serves the console at in `Host` and the scheme in `X-Forwarded-Proto`. `Config.BaseURLFor`, `OriginFor` and `SecureCookieFor` read them:

- **Scheme:** `X-Forwarded-Proto` when it is sent once and is `http` or `https`; else `https` when the console terminated TLS; else `http` for a loopback `Host` (a browser on the console machine) and `https` for any other (a request for another name reached the loopback listener through the proxy, which serves https only).
- **Join strings** (`POST /v1/join-tokens`) carry `<scheme>://<Host>`, normalized as `ATC_TOWER_BASE_URL` is. An address `atcd` may not reach (`http://` off loopback) makes no join string: `400 invalid`, with a message that says to set `ATC_TOWER_BASE_URL`.
- **The `Origin` check** compares with the origin the request was sent to. A page of another site sends its own origin with a `Host` of the console, so it is still refused.
- **The session cookie** is `Secure` when the request's scheme is `https`.
- **The terminal page's policy** names the WebSocket origin of the request.
- **Settings** shows the address of the request as the base URL, and says whether the variable is set (`base_url_set`).
- **The start's log line** says the base URL comes from each request.

`local` access always has a base URL, its default when the variable is unset, because its Host check compares with it. `atc-tower setup console` without `--base-url` writes none, prints no join string for the first machine, and says to make one in the Machines page.

`GET /healthz` answers `200 {"status":"ok"}` while the database answers, and `503 unavailable` for any failure of the database, whatever its error. It takes no credential (the Host check still applies) and shows nothing else, so a supervisor can use it.

The console logs to standard error in `slog` text form, which the journal collects: one line per request with the route pattern, the status and the duration, and one line per notable event. It never logs a secret, a credential, a join token, a session token, an owner token, a request header or a body.

On `SIGTERM` or `SIGINT` the console stops taking requests, ends its open streams (the watch streams and the browser's event stream), gives requests in flight 10 seconds to finish, stops its jobs, closes the database pool and exits 0. Agent sessions are never touched, because they belong to `atcd` and tmux.

| Exit status | Meaning |
|---|---|
| 0 | Stopped on request |
| 1 | A fatal error at start or at run: the database is unreachable or refuses the connection, the schema is newer than the binary, the address is taken, the server failed |
| 2 | The command line or the environment is wrong: an unknown command, extra arguments, a missing or invalid variable, or a check of the access provider |

`atc-tower version` prints the version and exits 0. `atc-tower` with no command prints its usage and exits 2.

### atcd

| Command | What it does |
|---|---|
| `atcd join <join-string>` | One-time enrollment: exchanges the join string's token for a machine credential, writes it with the machine's identity, and exits. The string may come in `ATCD_JOIN` instead of the argument, never in both. `--name <machine>` gives the machine name when it is not the short host name |
| `atcd run` | The daemon, started by the service unit: opens the link to the console, serves the local socket and the telemetry receiver, and runs until it is stopped (`SIGTERM` or `SIGINT`) |
| `atcd version` | Prints the version |
| `atc send --to <address> [--reply <id>] [--kind k] [--expires-in d] [--attach <file>]... [--json] <body>` | Sends a message through the running `atcd`, as the session the command runs in, or as the owner at a shell with a terminal ([messaging.md](./messaging.md#sending)); `--attach` adds up to 5 files ([messaging.md](./messaging.md#attachments)) |
| `atc sessions [--json]` | Lists the live sessions and the addresses that reach them |
| `atc inbox [--count \| --json]` | Lists the messages that wait for the session it runs in, not yet in a turn ([messaging.md](./messaging.md#waiting-messages)); `--codex-hook` is the hook `atcd` gives the Codex sessions it launches |
| `atc mcp` | Serves the MCP tools `atc_send` and `atc_sessions` on standard input and output, for an agent |
| `atc status [--json]` | Asks the running `atcd` over the local socket what it is doing: its link to the console, its journal, its sessions, its receiver and the caller it took the request for. It exits 1, saying so, when nothing listens on the socket |

**State.** `atcd` keeps everything in `~/.local/state/atcd/`, or in the directory named by `ATCD_STATE_DIR`, which tests use. The directory is mode 0700, and `atcd` makes one that is looser private before it writes anything:

| File | Holds | Mode |
|---|---|---|
| `credential` | The machine credential and nothing else | 0600 |
| `identity.json` | `console_url`, `ca_sha256` (when the join string pinned one), `machine_id` and `name` | 0600 |
| `journal.db` | The durable event queue ([worker-protocol.md](./worker-protocol.md#event-upload)) | 0600 |
| `lanes.json` | The lane assignments the console made to observed sessions, keyed by process key, with each session's generation and last reported provider session. Session discovery writes it and no other part of `atcd` does; it is a cache for restarts | 0600 |
| `offsets.json` | Where the background usage scan of each transcript stands, with the totals and no content | 0600 |
| `launches.json` | The managed sessions this `atcd` launched and what is left to do for them: their process, pane and worktree ([terminal.md](./terminal.md#launch-flow)) | 0600 |
| `terminals.json` | The machine terminals this `atcd` opened ([terminal.md](./terminal.md#machine-terminals)) | 0600 |
| `backfill.json` | When the first ccusage backfill succeeded ([metrics.md](./metrics.md)) | 0600 |
| `claude-limits/<session_id>.json` | The Claude rate-limit drop files the status line writes ([metrics.md](./metrics.md)) | 0600, in a 0700 directory |
| `claude-session-logins.json` | The Claude login of each session with a drop file, as keyed digests and plans ([metrics.md](./metrics.md#claude-status-line-drop-file)) | 0600 |
| `pane-env/env-<random>` | A pane's variables as NAME='value' lines, which the pane sources and removes ([terminal.md](./terminal.md)); `atcd` sweeps leftovers older than a minute | 0600, in a 0700 directory |
| `launch/<launch_id>/prompt.md` | An opening prompt too long for an argument ([terminal.md](./terminal.md#launch-command)) | 0600, in a 0700 directory |
| `attachments/<message_id>/<file name>` | The files of a message `atcd` delivered, which the wrapped message names by these paths; deleted 7 days after the fetch ([messaging.md](./messaging.md#attachments)) | 0600, in 0700 directories |
| `uploads/<delivery_id>/<file name>` | The files the owner sent from the terminal page, whose paths `atcd` typed at the prompt; deleted 7 days after the fetch ([terminal.md](./terminal.md#files-from-the-browser)) | 0600, in 0700 directories |
| `atcd.lock` | A lock that one `atcd` holds for as long as it runs, with its PID | 0600 |
| `atcd.sock` | The local socket of `atc` ([security.md](./security.md#local-socket)) | 0600 |

A path of the socket longer than 103 bytes cannot be bound on macOS, so `atcd` refuses a state directory that makes one with a message that says so.

**`atcd join`.** It reads the join string, refuses one that is not a join string without repeating it, takes the machine name (the short host name: lowercase, the first label, with anything but letters, digits and hyphens turned into a hyphen), generates the machine ID, and registers. A console that does not answer, or answers 5xx, is tried again up to six times with backoff, always as the same registration. It writes the credential and then the identity, each as a file that appears whole or not at all and never over another. A machine that has either file exits with status 2 at once and changes nothing, without calling the console. On success it prints the console, the name and the machine ID.

**`atcd run`.** Its steps, in order, each a reason to exit before the next:

1. It makes the state directory private and takes `atcd.lock`. A second `atcd` on the machine exits with status 4.
2. It loads `identity.json` and `credential`. A machine that never joined exits with status 1 and the message `this machine has not joined a console: run `atcd join <join-string>` with the join string from the console`. Half a join, a credential file that others can read, a console address `atcd` may not reach and a file that holds no credential each exit with status 1 and a message that names the file and never what is in it.
3. It opens the journal. A journal that belongs to another machine (the owner revoked the machine and joined it again, so the console knows it by a new ID) is moved aside as `journal.db.replaced-<time>`, and a new one starts: those events are not the new machine's.
4. It binds the local socket and starts the telemetry receiver on `127.0.0.1:7319` (`ATCD_OTLP_ADDR` overrides the address for tests; the receiver refuses any address off loopback). A receiver that cannot bind does not stop `atcd`: it raises the machine warning `otlp_unavailable`, which the next heartbeat carries.
5. It runs the link to the console, session discovery and the journal's upkeep, until the context ends. Session discovery is the engine of [session-discovery.md](./session-discovery.md#inside-atcd) over `$HOME` (`~/.claude`, `~/.codex`), the tmux sockets of `${TMUX_TMPDIR:-/tmp}/tmux-<uid>` and the state directory, with no setting but those environment variables. It sends no snapshot until it has looked at the whole machine once, so the console never takes the silence of an `atcd` that has just started for sessions that ended; a daemon built with no source (`daemon.NoSource`) never sends one.

`atcd` logs to standard error with `log/slog` (`ATCD_LOG_LEVEL` is `debug`, `info`, `warn` or `error`, and `info` by default). A console that does not answer is not a reason to exit: `atcd` retries for ever with backoff and queues its events on disk. A machine credential that the console refuses stops every call, keeps `atcd` running (its sessions, its socket and its receiver go on), and logs `machine credential refused: join again`. The owner removes `identity.json` and `credential` and runs `atcd join` again; `atcd` notices within 10 seconds and exits with status 0, and the service unit starts it with the new identity.

**Exit statuses of `atcd`:**

| Status | Meaning |
|---|---|
| 0 | A clean stop, or the machine joined again |
| 1 | `atcd run` could not start: not joined, an identity or a state directory it cannot use, a socket it cannot bind. For `atcd join`: the console did not answer, or asks the owner to wait more than a minute |
| 2 | `atcd join`: the join string, the token or the machine name is refused, or the machine joined already. Also a command line that makes no sense |
| 3 | The console accepts none of the protocol versions of this `atcd` (the message names both) |
| 4 | Another `atcd` of this machine holds the lock, or the console said twice within 60 seconds that this `atcd`'s epoch is stale |

**Environment of `atcd`:** `ATCD_PASS_SSH_AGENT=1` explicitly enables SSH-agent forwarding for launches and provider sign-ins; unset or any other value disables forwarding to those processes. The owner’s machine terminals and daemon-owned Git operations keep the SSH agent. The opt-in is read only from the daemon's own environment, never its session env file.

**Other environment of `atcd`:** `ATCD_STATE_DIR`, `ATCD_JOIN`, `ATCD_OTLP_ADDR` and `ATCD_LOG_LEVEL`, as above, and the settings of the metrics part ([metrics.md](./metrics.md)): `ATCD_CCUSAGE` (the absolute path of ccusage; unset turns the scheduled backfill off), `ATCD_OTLP_FORWARD_ENDPOINT` (an external OTLP collector, such as RopeShift's `ropeshiftd` at `http://127.0.0.1:7318` on a machine that runs it; unset forwards nothing), `ATCD_OTLP_FORWARD_PASS_HEADERS` (comma list of headers forwarded besides every `x-*` header; optional), `ATCD_OTLP_FORWARD_REQUIRE_HEADER` (forward only requests that carry this header; a machine that runs RopeShift sets `x-ropeshift-telemetry`; optional), `ATCD_OTLP_FORWARD_LABELS` (`1` adds the labels of metrics.md to forwarded records; off by default) and `ATCD_CODEX_RATE_LIMIT_PROBE` (`1` asks the Codex app-server for the account's limits; off by default). A malformed value stops `atcd run` with status 1 and a message that names the variable, never its value. `atcd backfill [--since YYYYMMDD] [--until YYYYMMDD] [--provider claude|codex] [--dry-run]` runs one ccusage backfill by hand. `atcd` reads nothing else: the secrets of the machine are the credential file and, for launched sessions, `~/.config/atcd/env` ([terminal.md](./terminal.md#environment)).

### The other commands

These complete the commands of the console.

- `atc-tower demo` runs a synthetic console with six invented machines and scripted agents, on a throwaway SQLite file and a loopback port from 18000 up, all under one directory it removes when it stops ([demo.md](./demo.md)).
- `atc-tower db copy --from SOURCE --to DEST` copies the console's database to another backend, or to another database of the same one, with the console stopped ([data-model.md](./data-model.md#moving-between-backends)). Each end is a database URL in the forms of `ATC_TOWER_DATABASE_URL`, with `sqlite:///absolute/path` for a file. Its command line is readable by every user of the machine (`ps`, `/proc/<pid>/cmdline`), so a password never goes there. Each flag names where its URL comes from:
  - `secrets`: `ATC_TOWER_DATABASE_URL` in the console's secrets file (`ATC_TOWER_SECRETS_FILE`, or its default), read with the rules of `serve`, without the environment fallback.
  - `env:NAME`: the value of the environment variable `NAME`.
  - `-`: the first line of standard input, for a pipe from a password manager. The line, its ending included, is at most 64 KiB; its trailing LF or CRLF is dropped, and the rest of the input is ignored. Only one end reads it.
  - The URL itself, when it holds no password: a SQLite URL, or a Postgres URL whose password comes from `PGPASSWORD` or a `~/.pgpass` file.

  It refuses with exit 2, before anything moves or opens, a URL on the command line that holds a password (in its user information, or in a `password` or `sslpassword` parameter) and any other value that is not a `sqlite:`, `postgres://` or `postgresql://` URL, such as a `key=value` connection string or a mistyped form; its message names the flag and the four forms, never the value. It refuses `--from` and `--to` with the same value. It migrates the destination, refuses a source whose migrations are not exactly the binary's and a destination that holds any row, copies every table in one transaction, prints the rows copied per table, and exits 0. It exits 1 with nothing copied on any failure, and 2 for a wrong command line or an end that gives no URL: an unset or empty variable, a secrets file that `serve` would refuse or that holds no `ATC_TOWER_DATABASE_URL`, an empty first line or one longer than 64 KiB, or `-` on both ends. It prints no URL, in its output or its errors, because a URL can hold a password; its messages name the flag and, for `env:NAME`, the variable.

- Owner sign-in is a page of the web UI that asks for the owner token, a 64-hexadecimal-character string that setup printed once and the owner keeps, in a password manager for example. The console compares the SHA-256 of what it is given with `ATC_TOWER_OWNER_TOKEN_HASH` in constant time and sets the session cookie ([security.md](./security.md#access-to-the-console)).
- A release is tagged `v<version>`: `v0.1.0` was the first, `v0.2.0` adds projects with several repositories and the context use of a session (its migrations `0002_repositories.sql` and `0003_session_context.sql` run when the console starts), and `v0.2.3` adds the files of messages and the inbox's unread count and filters (its migration `0004_attachments.sql` runs when the console starts, and the console then needs a data directory, `ATC_TOWER_DATA_DIR` or its default). The archives are those of [Releases](#releases).

## Service units

Two kinds of unit exist. The **templates** in `deploy/templates/` are what `setup` renders and installs on any machine ([Setup and teardown](#setup-and-teardown), [Units](#units)). The **reference units** are examples for an owner who installs units by hand or with a configuration management tool; nothing in this repository installs them, and their paths name the placeholder user:

| File | For | Copied to |
|---|---|---|
| `deploy/systemd/atcd.service` | A Linux machine | `~/.config/systemd/user/atcd.service` |
| `deploy/systemd/atc-tower.service` | A Linux console machine | `~/.config/systemd/user/atc-tower.service` |
| `deploy/launchd/com.codeatc.atcd.plist` | A macOS machine | `~/Library/LaunchAgents/com.codeatc.atcd.plist` |

Both kinds carry the settings this section requires, for the reasons given with each, and `deploy/deploy_test.go` fails when a later edit drops one from either.

`atcd`'s systemd user unit, as setup renders it (the template's comments are left out, and `<…>` marks what setup fills in; the reference unit has no `EnvironmentFile=` and names the mise shim with `%h`):

```ini
[Unit]
Description=CodeATC machine daemon
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=60
StartLimitBurst=10

[Service]
Type=simple
EnvironmentFile=<home>/.config/atcd/service.env
Environment="PATH=<the PATH of Units>"
ExecStart="<the atcd binary>" run
KillMode=process
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
```

- **`Environment=PATH=`** gives the unit a PATH with the directories of the tools and the mise shims; a user unit's own holds none (see [Tools](#tools)).
- **`KillMode=process`** keeps the tmux server of managed sessions alive when the unit stops or restarts (see below).
- **`Restart=always`**, not `on-failure`, because `atcd` exits with status 0 on purpose in one case: when the machine joined again after the console refused its credential, so that the service manager starts it with the new identity ([Commands and defaults](#commands-and-defaults)). The other exit statuses are for the log.
- **`StartLimitBurst=10` in `StartLimitIntervalSec=60`**: an `atcd` that cannot start (not joined yet, or a lock another process holds) exits at once, and the unit would otherwise restart every 5 seconds for ever. With a 5-second pause the limit is reached after about 50 seconds. The unit then stays failed, `systemctl --user status atcd` shows the message that `atcd` printed, and the owner runs `systemctl --user start atcd` after fixing the cause (`atcd join` usually). Nothing in `atcd` ends for a console that is away, so a start limit never meets an outage.

The macOS LaunchAgent runs the same command, through `/bin/sh` so that it loads the env file ([Units](#units)), with `RunAtLoad`, `KeepAlive` set to `true` and `ThrottleInterval` 5 (launchd's `RestartSec`), and sets `AbandonProcessGroup` to true. It has no start limit: launchd keeps starting an `atcd` that cannot start, every 5 seconds, which is harmless and means `atcd join` takes effect without a restart. Its standard output and error go to `~/Library/Logs/atcd.log`, and systemd's journal holds the same lines on Linux (`journalctl --user -u atcd`). launchd expands neither `~` nor `$HOME`, so every path in the plist is absolute. It sets `EnvironmentVariables` → `PATH`, because launchd's default (`/usr/bin:/bin:/usr/sbin:/sbin`) holds neither Homebrew's tmux nor the mise shims.

On Linux both daemon binaries disable core dumps and same-user process inspection with `prctl(PR_SET_DUMPABLE, 0)` before command dispatch, and refuse startup if that fails. This resets on exec, so child tools and sessions are unaffected. Other platforms use a no-op.

### Tools

`atcd` does not rely on the PATH that its service manager gave it. Every external tool it runs (tmux, git for worktrees, `codex queue`, the provider CLIs, `ps`, `lsof`) is looked up in this order: the entries of its own `PATH`, `~/.local/share/mise/shims`, `~/.local/bin`, `/opt/homebrew/bin`, `/usr/local/bin`, `/home/linuxbrew/.linuxbrew/bin`, `/usr/bin`, `/bin`. A found path is remembered and looked for again when it stops being executable; a tool that was not found is looked for again on every use, so installing it needs no restart. When tmux is found nowhere, discovery logs one warning (`tmux was not found on PATH or in the usual tool directories`), not one per socket per cycle, and its snapshot stays incomplete; the terminal part logs `tmux_missing` for launches, and the heartbeat's `tmux.present` is false, which is how the console learns of it, so there is no separate machine warning. A socket whose panes cannot be listed is logged once, and again only when its error changes.

`atc-tower`'s unit has the same shape: it loads the console's env file and runs `atc-tower serve` with no flags, with only nonsecret settings and `ATC_TOWER_SECRETS_FILE` in that environment. The reference unit follows the same rule; the binary reads the secrets file directly. The console starts no tmux server, so its unit keeps the default `KillMode`. Its start limit is 30 starts in 5 minutes, because the console exits after a bounded retry when its Postgres database is away, and a database server can be slow to come up after a reboot.

`atcd` units must not kill tmux sessions on stop, so both settings are required: `KillMode=process` on Linux and `AbandonProcessGroup` on macOS (see [terminal.md](./terminal.md#keep-the-server-alive-across-atcd-restarts)). Spike S4 checks that sessions survive stopping and restarting `atcd` with these settings. The macOS half ran on December 13, 2026 (launchd, tmux 3.8). A test LaunchAgent started a tmux server and session on its own socket, then stayed alive. The tmux session and its pane process survived `launchctl kickstart -k` (restart), `launchctl bootout` (unload), and a second `bootstrap` (reload), both with `AbandonProcessGroup` true and without it. The tmux server daemonizes into its own session and process group, so launchd's process-group kill never reaches it. The LaunchAgent keeps `AbandonProcessGroup` true anyway, so that a `tmux` client `atcd` runs at the moment of a stop isn't killed mid-command. The Linux half ran the same day (systemd user manager, tmux 3.6). A throwaway user unit started a tmux session the same way. With the default `KillMode` (`control-group`), `systemctl --user restart` and `stop` killed the tmux server and its session. With `KillMode=process`, the session survived `start`, `restart`, `stop`, and a second `start` with the same pane process. So `KillMode=process` is required on Linux.

## Setup and teardown

Phase C of [proposal 0001](../proposals/0001-portable-deployments.md#setup-and-services) replaces hand-copied units and hand-placed secrets with commands that install the services, start them, and remove them. `atc-tower serve` and `atcd run` stay the foreground commands that the services run and that development uses. [docs/deployments/local.md](../deployments/local.md) walks through a local install for a new reader.

| Command | Mode | Does |
|---|---|---|
| `atc-tower setup local [--listen ADDR] [--data-dir DIR] [--database-url URL] [--time-zone ZONE] [--machine NAME] [--new-token]` | local | The console and one `atcd` on this machine: checks the tools, writes the nonsecret env file and a secrets file with a new owner token's digest, prepares the database, installs and starts the console's service, then runs `atcd setup` with a join string for this machine, and prints the owner token once and the address to sign in at |
| `atc-tower setup console [--base-url URL] [--access tailscale\|local\|proxy-header] [--owner-login LOGIN] [--proxy-identity-header HEADER] [--proxy-trusted-addresses IPS] [--listen ADDR] [--data-dir DIR] [--database-url URL] [--time-zone ZONE] [--machine NAME] [--new-token]` | fleet | The console half: env file, owner token, database, service. It prints the owner token once, the `tailscale serve` command to run (with `tailscale` access), and, with `--base-url`, a join string for the first machine; without it, the console takes its address from each request ([The address of each request](#the-address-of-each-request)) and the Machines page makes the join strings |
| `atcd setup [--name NAME] [<join-string>]` | both | Joins the console when this machine has not joined, writes `atcd`'s service env file, and installs and starts `atcd`'s service. The join string comes as the argument or in `ATCD_JOIN`, never both, as for `atcd join` |
| `atc-tower teardown [--purge]` | both | Stops and removes the console's service; after `setup local`, also `atcd`'s (it runs `atcd teardown` with the same flag). With `--purge`, also the env file and the console's files |
| `atcd teardown [--purge]` | both | Stops and removes `atcd`'s service. With `--purge`, also its service env file and its state |

`--listen` defaults to `127.0.0.1:8741`, `--data-dir` to `~/.local/share/atc-tower`, and `--time-zone` to the machine's zone (the rule of step 4 of [`atc-tower serve`](#atc-tower-serve)). `--access` defaults to `tailscale`, which needs `--owner-login`. For `proxy-header`, the loopback readiness probe binds to the first configured trusted IP compatible with the listener address, so it passes the same peer gate as other requests. Also give `--base-url` (HTTPS), `--proxy-identity-header` and `--proxy-trusted-addresses`; setup saves and validates these settings before writing. `--machine` and `--name` default to the short host name, as `atcd join` takes it; `setup local` passes its `--machine` to `atcd setup --name`, and a host name that gives no valid machine name (one that starts with a digit, say) needs the flag. With no `--database-url` the console uses SQLite in the data directory. Every flag is checked before anything is written: setup builds the console's environment from its flags and checks it with the console's own configuration rules, so it never installs a unit that `atc-tower serve` would refuse. A wrong flag or value exits with status 2 and names it. Before it writes anything, setup also checks that every unit and env file it would write is its own (`setup local`: the console's and `atcd`'s units and `atcd`'s `service.env`), so a refusal leaves the machine as it was.

### Files

| File | Written by | Holds | Mode |
|---|---|---|---|
| `~/.config/atc-tower/env` | `atc-tower setup` | The console's bootstrap settings ([`atc-tower serve`](#atc-tower-serve)): `ATC_TOWER_MODE`, `ATC_TOWER_LISTEN`, `ATC_TOWER_DATA_DIR`, `ATC_TOWER_SECRETS_FILE`, and the ones its flags set (`ATC_TOWER_BASE_URL`, `ATC_TOWER_ACCESS`, `ATC_TOWER_OWNER_LOGIN`) | 0600, in a 0700 directory |
| `~/.config/atc-tower/secrets` | `atc-tower setup` | `ATC_TOWER_DATABASE_URL` when set and `ATC_TOWER_OWNER_TOKEN_HASH`, read directly by the console | 0600, in a 0700 directory |
| `~/.config/atcd/service.env` | `atcd setup` | The `atcd` variables of setup's own environment that `atcd run` reads ([Environment of `atcd`](#atcd)), so that a value the owner set at setup reaches the service: `ATCD_STATE_DIR` (written as an absolute path), `ATCD_OTLP_ADDR`, `ATCD_LOG_LEVEL`, `ATCD_CCUSAGE`, `ATCD_OTLP_FORWARD_ENDPOINT`, `ATCD_OTLP_FORWARD_PASS_HEADERS`, `ATCD_OTLP_FORWARD_REQUIRE_HEADER`, `ATCD_OTLP_FORWARD_LABELS`, `ATCD_CODEX_RATE_LIMIT_PROBE`, `ATCD_PASS_SSH_AGENT`. Each run writes the ones its environment sets and removes the others. Never `ATCD_JOIN`. Empty but for its header when none is set | 0600, in a 0700 directory |
| Linux: `atc-tower.service`, `atcd.service` in `${XDG_CONFIG_HOME:-~/.config}/systemd/user/` | each `setup` | The rendered systemd user units | 0644 |
| macOS: `com.codeatc.tower.plist`, `com.codeatc.atcd.plist` in `~/Library/LaunchAgents/` | each `setup` | The rendered LaunchAgents, which log to `~/Library/Logs/atc-tower.log` and `~/Library/Logs/atcd.log` | 0644 |
| `~/.config/atc-tower/.pending-apply`, `.pending-apply-unit`; `~/.config/atcd/.pending-apply`, `.pending-apply-unit` | each `setup` | Pending-apply markers: unapplied env or secrets changes, and unapplied unit changes. Removed once the manager applies them, or on teardown | 0600, in a 0700 directory |

The env files are `KEY='value'` lines, which both systemd's `EnvironmentFile=` and a POSIX shell read; a value that holds a single quote, a backslash, a newline or another control character is refused. Setup owns its keys in the file and keeps every other line, a comment or a variable the owner added, as it is. `atcd`'s `~/.config/atcd/env`, the owner's secrets for launched sessions ([terminal.md](./terminal.md#environment)), is a different file, which setup never writes, reads or removes.

Every file setup writes starts with a comment that names the command that wrote it (`Written by atc-tower setup` or `Written by atcd setup`); in a LaunchAgent the comment is the line after the XML declaration, which must come first. Setup never overwrites, and teardown never removes, a unit or env file without that line: it exits with status 1 and says to move the file away first. So a unit of the same name that the owner installed by hand is never replaced by accident; the owner removes it, then runs setup. Every write is a new file renamed into place, so a file is whole or absent.

### Units

The units are rendered from `deploy/templates/` (embedded in both binaries by the `deploy` package) with absolute paths, because launchd expands neither `~` nor `$HOME`, and a rendered path cannot depend on a specifier:

- **The binary** is the path the command was started as, made absolute without resolving symlinks: an `exec.LookPath` of its name when it has no slash. So a mise shim (`~/.local/share/mise/shims/atcd`) or a Homebrew link (`/opt/homebrew/bin/atcd`) stays in the unit, and an upgrade needs no new setup. `atc-tower setup local` finds `atcd` beside itself, else on `PATH`, and exits with status 1 when it finds none.
- **`PATH`** is, in this order and without repeats: the directories where setup found tmux, `claude`, `codex` and the binaries, then the directories of [Tools](#tools) (`~/.local/share/mise/shims`, `~/.local/bin`, `/opt/homebrew/bin`, `/usr/local/bin`, `/home/linuxbrew/.linuxbrew/bin`, `/usr/bin`, `/bin`), then `/usr/sbin` and `/sbin`.
- **systemd** units load the env file with `EnvironmentFile=` and set `Environment=PATH=`. A path is quoted where systemd reads quotes, and `%` is written `%%`.
- **launchd** has no env file, so a LaunchAgent runs `/bin/sh -c 'set -a; . "$0"; set +a; exec "$1" serve' <env file> <binary>` (`run` for `atcd`), and sets `PATH` in `EnvironmentVariables`. The console reads its secrets file directly; the shell loads only the nonsecret env file.

The settings of [Service units](#service-units) hold in the templates, and `deploy/deploy_test.go` checks each in the rendered output:

| Setting | `atc-tower` | `atcd` |
|---|---|---|
| Restart | `Restart=always`, `RestartSec=5`; `KeepAlive` true, `ThrottleInterval` 5 | the same |
| Start limit (systemd only) | `StartLimitBurst=30` in `StartLimitIntervalSec=300` | `StartLimitBurst=10` in `StartLimitIntervalSec=60` |
| Keep tmux alive | default `KillMode`; no `AbandonProcessGroup` (it starts no tmux server) | `KillMode=process`; `AbandonProcessGroup` true |
| Start at login | `WantedBy=default.target`; `RunAtLoad` true | the same |

### `atc-tower setup local`

In this order, each failure ending the command before the next step:

1. **Tools.** tmux must be found, and at least one of `claude` and `codex`, by the lookup of [Tools](#tools); a missing one exits with status 1 and names it. The other agent CLI missing is a warning.
2. **Binaries.** It finds itself and `atcd` (see [Units](#units)).
3. **Env and secrets files.** It reads the env file when one exists (refusing one without its header), takes the existing values, puts over them the values of the flags that were given, and fills in the defaults for keys still missing: `ATC_TOWER_MODE=local`, the listen address, the data directory (always written, as an absolute path), and the database URL only when given. It checks the result with the console's configuration rules. The owner token is made when the file holds no valid `ATC_TOWER_OWNER_TOKEN_HASH`, or with `--new-token`: 32 random bytes as 64 lowercase hexadecimal characters, of which only the SHA-256 is written. The database URL and token digest are saved first in the private secrets file, then removed from the env file, which points at it with `ATC_TOWER_SECRETS_FILE`. An existing digest in the secrets file wins over the old env file. Each file is written only when its content changes.
4. **Database**, only when `atcd` must join (its state directory holds no `identity.json` and `credential`) or the env file is new. It opens the database the env file names; on SQLite it makes the data directory (0700). When the SQLite file's lock is held by the console's own running service, it stops that service first (step 5 starts it again); held by anything else, it exits with status 1 (`another process uses <path>`). It migrates the database, settles the time zone, and, when `atcd` must join, makes a join token for this machine's name with the console's default lifetime, recorded as made by the owner's login (`join_grant.created`).

   When `atcd` must join and an unrevoked machine of that name is in the store (`atcd`'s state was removed, by `atcd teardown --purge` say, and the console's database kept), setup decides whether it is live, meaning an `atcd` is connected for it. The store's `reachable` is that notion, and only a running console keeps it current: a heartbeat sets it, and the console's sweep clears it once the machine missed `protocol.MachineStaleAfter` (30 seconds). So, before it stops the console, setup reads the machine while the console runs (on SQLite without the file's lock, writing nothing) and gives a reachable one 40 seconds, the stale interval and two sweeps, to be marked unreachable, saying that it waits. A machine still reachable then is live: setup exits with `atcd join`'s refusal, status 2 and `another machine holds the name "<name>": revoke it in the console first`, and revokes nothing. With the console stopped, no `atcd` is connected, so no machine is live. A machine that is not live is revoked as the owner's revoke route does (`RevokeMachine`, `machine.revoked` with the owner's login as actor), and setup prints one line, `revoked the earlier machine <name> (<id>): no atcd runs for it`, before it makes the join token. A machine that `atcd`'s `identity.json` names never comes here, because that `atcd` has joined. The time zone is stored when none is: the `--time-zone` value, else the console's own default ([`atc-tower serve`](#atc-tower-serve), step 4): `America/New_York` for a database with daily rollups from a release before phase A, else the machine's zone, else `UTC`. A stored zone is never changed, and a `--time-zone` that differs from it is a warning that says to change it in Settings.
5. **The console's service.** It renders the unit and writes it when it differs from the installed one (`systemctl --user daemon-reload` after a write). It enables the service when it is not enabled, starts it when it is not running, and restarts it when it runs and its unit, env file, or secrets file changed. Before writing changed configuration, setup saves a durable pending-apply marker: `.pending-apply-unit` for a unit and `.pending-apply` for the env and secrets, both beside the service env file (never in the unit directory, which the service manager scans; a `<unit>.pending-apply` an earlier build left there is removed), covering both env and secrets changes even when the secrets file is stored elsewhere. A retry reloads a pending unit and restarts a running service even when this invocation writes nothing. Markers contain no configuration values and are removed only after the manager applies the configuration successfully, or the unit is uninstalled.
6. **Ready.** It asks `GET /healthz` at the listen address, with the base URL's host in `Host` (the `local` provider's Host check covers it), or the listen address with no base URL, until it answers 200, for at most 30 seconds. No answer exits with status 1 and names where the console's log is (`journalctl --user -u atc-tower`, or `~/Library/Logs/atc-tower.log`).
7. **`atcd`.** It runs `atcd setup --name <machine>`, with the join string of step 4 in `ATCD_JOIN` (not in the arguments, which other processes can read), or with none when `atcd` has joined already. Its exit status is setup's.
8. **Report.** It prints the owner token when step 3 made one, once, on standard output, with a line that says it is shown once and how to make a new one (`--new-token`); then the address to sign in at (the base URL, or, without one, the address `tailscale serve` publishes); then, on Linux when lingering is off (no `/var/lib/systemd/linger/<user>`), that user services stop at logout unless the owner runs `loginctl enable-linger`. A failure prints a generated token only after this invocation successfully saved its digest in the secrets file, including when writing the env file then fails. A preflight or secrets-save failure prints no token, even if an older secrets file exists. This lets a run that finishes the work reuse the saved digest.

A second run on a working install writes nothing, restarts nothing and prints no token: it reports that the console and `atcd` run. A run after a partial failure finishes what the last one did not. Setup prints the owner token and a join string on standard output only, never in a log, a file or an error, and never prints the token's digest or a database URL.

### `atc-tower setup console`

The console half of a fleet, with the same steps as `setup local` but these:

- Step 1 requires no tool, because the console runs none; the tools it finds still go first in the unit's `PATH`.
- The env file holds `ATC_TOWER_MODE=fleet` and the base URL (when given), access and owner login.
- Step 4 runs when the env file is new. It makes a join token for `--machine` only when the database has no machine and no open join token, so it never revokes a machine.
- Steps 7 and 8: it runs no `atcd setup`. It prints the owner token (when made), the `tailscale serve --bg --https=443 http://<listen address>` command with `tailscale` access, which needs root and which setup never runs, and the join string as the command to run on the first machine: `atcd setup <join-string>`. A later run, which made no join token, says to make one in the console's Machines page.

### `atcd setup`

Before joining or writing service configuration, setup validates the log level, the HTTP/HTTPS forwarding URL, the absolute ccusage command path, and the OTLP bind address (a loopback IP or `localhost` and a numeric port, or `off`). Metrics settings use the same side-effect-free validation as `atcd run`. Errors name the variable without its value. A bind failure remains a runtime warning; setup does not open a socket to test availability.

1. **Join.** A machine without `identity.json` and `credential` joins as `atcd join` does, and a failure exits with `atcd join`'s status ([atcd](#atcd)). A machine that has joined keeps its identity; a join string given then is not used, and setup says so.
2. **Service env file.** It writes `~/.config/atcd/service.env` when its content changes.
3. **Service.** As step 5 of `setup local`, for `atcd`'s unit.
4. **Report.** It prints the machine's name and the console it reports to.

### Teardown

- **`atc-tower teardown`** stops and removes the console's service the same way, and runs `atcd teardown` with the same flag when the env file says `ATC_TOWER_MODE=local`. With `--purge` it also removes the env file; the SQLite database the env file names (`atc-tower.db` of the data directory unless `ATC_TOWER_DATABASE_URL` names another file) with its WAL, shared-memory and lock files and its matching copies in the `backups/` beside it (the source namespace from [data-model.md](./data-model.md#sqlite-file), keeping unrelated files and other sources); from the data directory, `attachments/`, then the directory when it is empty; and the macOS log file. A Postgres database is never dropped; teardown says it was kept.
- **`atcd teardown`** stops `atcd`'s service (`systemctl --user disable --now atcd.service`, or `launchctl bootout`), removes its unit, and reloads systemd. Stopping `atcd` stops no agent session ([Service units](#service-units)). With `--purge` it also removes `service.env`, the macOS log file and, from the state directory (`ATCD_STATE_DIR`, else the one `service.env` names, else the default), the files of `atcd`'s [state](#atcd) and nothing else (`credential`, `identity.json`, `journal.db` with its WAL files and `journal.db.replaced-*`, `lanes.json`, `offsets.json`, `launches.json`, `terminals.json`, `backfill.json`, `claude-session-logins.json` and its temporary `.claude-session-logins.json-*`, `launch/`, `attachments/`, `uploads/`, `claude-limits/`, `pane-env/`, `atcd.lock`, `atcd.sock`), then the directory when it is empty. It never removes `~/.config/atcd/env`, which the owner wrote, and says so when it exists.
- Removing names files one by one, never a directory tree it did not make, so a data directory set to a wrong path loses nothing else: in `launch/`, `attachments/`, `uploads/`, `backups/`, `claude-limits/` and `pane-env/` it removes files only as deep as their program writes them, and keeps, and names, anything deeper. It never follows a symbolic link: a subtree root that is itself a link or anything else that is not a directory is kept and named; links below the root are removed as links, with their targets untouched. Each directory is opened relative to the one above it and checked to be the one it looked at, so a link swapped in while teardown runs is not followed either. A mount point inside the tree is still walked, subject to the same depth limit. A directory of setup's own (`~/.config/atc-tower`, `~/.config/atcd`) is removed when it is left empty.
- Teardown with nothing installed exits 0 and says so. A unit or env file without setup's header is left in place, and teardown exits with status 1 after doing the rest; with `--purge`, the rest leaves the state or the data that the service of a unit left in place may still use.

### Service managers

| Action | systemd (`systemctl --user`) | launchd (`launchctl`, domain `gui/<uid>`) |
|---|---|---|
| Installed and loaded? | `is-enabled <unit>` | `print gui/<uid>/<label>` |
| Running? | `is-active <unit>` | `print gui/<uid>/<label>` shows a PID |
| After a unit is written | `daemon-reload` | `bootout gui/<uid>/<label>` when loaded, then `bootstrap gui/<uid> <plist>` |
| Enable and start | `enable <unit>` when `is-enabled` fails; `start <unit>` when `is-active` fails, after `reset-failed <unit>` when it says `failed` (a unit that hit its start limit refuses a start until then) | `bootstrap gui/<uid> <plist>` (`RunAtLoad` starts it); `kickstart -k gui/<uid>/<label>` when it is loaded and shows no PID |
| Restart | `restart <unit>` | `kickstart -k gui/<uid>/<label>` |
| Stop and remove | `disable --now <unit>`, then `daemon-reload` after the file is gone | `bootout gui/<uid>/<label>` |

The manager is chosen by the operating system: launchd on macOS, systemd on Linux. Setup runs `systemctl` and `launchctl` by name from `PATH`, which is how the tests replace them. A manager that fails names the command and its output, and exits with status 1. On Linux without a user manager (`systemctl --user` fails to connect), setup exits with status 1 and says that it needs a systemd user session.

### Exit statuses of setup and teardown

| Status | Meaning |
|---|---|
| 0 | Done, or nothing to do; also `-h` or `--help`, which prints the usage line and the flags on standard output |
| 1 | A tool, a binary or the service manager failed, a file is not setup's, the database could not be prepared, or the console did not answer; for `atcd setup`, also the statuses of `atcd join` (1, 2 and 3) |
| 2 | The command line or a value is wrong; an unknown flag or a bad value prints the error, the usage line and the flags on standard error, as Go's `flag` package does |

### Tests

- **Units:** `deploy/deploy_test.go` renders each template for Linux and macOS, checks the table of [Units](#units), and checks that a path with a space or a `%` survives (quoted for systemd, XML-escaped for launchd).
- **Setup:** tests run every command with a throwaway `HOME` and `XDG_*` directories, a throwaway data directory, `TMUX_TMPDIR` in the test's directory, loopback ports from 18000 up for the console and the telemetry receiver, the fake agent CLI of `internal/daemon/terminal/testdata` installed as `claude` and `codex` (each a wrapper that runs it with that `argv[0]` under its own file name, `internal/fakeagent`, so that a real `atcd` on the machine never takes a test's fake for a session), and real tmux. `PATH` starts with fake `systemctl` and `launchctl` scripts (`internal/setup/testdata/`) that record every call and never reach the real managers. The fake `systemctl` also runs a unit's `ExecStart` with its `EnvironmentFile` in the background on `start` and `restart` and stops it on `stop`, so the Linux test goes from `setup local` to a console that answers and an `atcd` that reports, then reruns setup (no write, no restart, no token), then `teardown --purge` (no file left). The fake `launchctl` records only, so the macOS path is tested by its calls and its rendered plists in `internal/setup`; the command tests of `atc-tower` and `atcd` install with systemd on every operating system (`setuptest.SystemdHost`), so they pass on macOS too. Tests read the owner token from setup's standard output. Setup tests use per-test temporary paths and operating-system-assigned loopback ports, rather than scanning from a shared fixed port. Preflight tests select their own ephemeral address too; local setup requires a concrete port to derive its browser URL. The sandbox verifies cleanup of its tmux servers with the same helper as terminal tests.
- **CI:** the `setup-local` job runs `scripts/ci-setup-local.sh` on `ubuntu-latest`, with a real systemd user manager (lingering on for the runner's user) and the fake agent CLI. It builds the binaries, runs `atc-tower setup local` on a loopback port from 18000 up, signs in with the printed token, checks that the machine reports, checks that only loopback listens, reruns setup, restarts both services and checks that a tmux session survives, and runs `atc-tower teardown --purge` and checks that no unit and no file is left.

Of the [local mode release checks](../proposals/0001-portable-deployments.md#local-mode-release-checks), the CI job covers on Linux: setup with no database server and no Docker, only loopback listening, a second console on the same file refused, a restart that kills no session, and `teardown --purge`. The others need a person on clean machines: the five-minute run to a signed-in browser on macOS and Linux, real Claude Code and Codex sessions that message and wake, the browser's Host, Origin and WebSocket refusals, the attempts at an owner session from an agent's shell, and a backup restore, though tests cover parts of the last three.

## Renamed from Lab Console

Phase D renames the product to CodeATC ([proposal 0001](../proposals/0001-portable-deployments.md#name)). An install of Lab Console upgrades in place: every old name below keeps working until v1.0.0, so that no agent session restarts and no owner edits a file before the upgrade. v1.0.0 removes the old names.

| What | CodeATC | Lab Console | Kept until v1.0.0 |
|---|---|---|---|
| Module | `github.com/bkuberek/codeatc` | `github.com/<owner>/lab-console`, the same owner's private repository | — |
| Console | `atc-tower`, `cmd/atc-tower` | `lab-console` | — |
| Daemon | `atcd`, `cmd/atcd` | `labd` | — |
| CLI and MCP server | `atc`, `cmd/atc` | `lab` | `lab`, a symbolic link to `atc`: in the release archive and `make build`'s `bin/`, and made by `atcd setup` in `atcd`'s directory when `atc` is there and `lab` is not |
| MCP tools | `atc_send`, `atc_launch`, … | `lab_send`, `lab_launch`, … | [MCP tools](#old-mcp-tool-names) |
| Environment | `ATC_TOWER_*`, `ATCD_*`, `ATC_*` | `LAB_CONSOLE_*`, `LABD_*`, `LAB_*` | [Environment](#old-environment-names) |
| Console's directories | `~/.config/atc-tower`, `~/.local/share/atc-tower` | `~/.config/lab-console`, `~/.local/share/lab-console` | [Directories](#old-directories) |
| `atcd`'s directories | `~/.config/atcd`, `~/.local/state/atcd` | `~/.config/labd`, `~/.local/state/labd` | [Directories](#old-directories) |
| Local socket and lock | `atcd.sock`, `atcd.lock` | `labd.sock`, `labd.lock` | [Directories](#old-directories) |
| SQLite file and backups | `atc-tower.db`, `backups/atc-tower-YYYY-MM-DD.db` | `lab-console.db`, `backups/lab-console-YYYY-MM-DD.db` | [Directories](#old-directories) |
| tmux | socket `codeatc`, sessions `atc-<handle>` | socket `lab-console`, sessions `lab-<handle>` | [tmux](#old-tmux-socket) |
| Message header | `[atc message …]`, `Reply with: atc send …` | `[lab message …]` | [Message header](#old-message-header) |
| Services | `atc-tower.service`, `atcd.service`; `com.codeatc.tower`, `com.codeatc.atcd` | `lab-console.service`, `labd.service`; the LaunchAgents `<old prefix>console` and `<old prefix>labd`, where the old prefix (`deploy.OldLabelPrefix`) is the reverse-DNS form of the old module path | [Services](#old-service-units) |
| Logs (macOS) | `~/Library/Logs/atc-tower.log`, `~/Library/Logs/atcd.log` | `lab-console.log`, `labd.log` | Left in place, never written again |
| UI | CodeATC | Lab Console | — |

**Names that do not change**, because a running peer, a stored row or the owner's browser holds them: the database (its name, tables and columns, `labd_version` included, and no migration), the worker protocol's fields, headers (`Lab-Epoch`), subprotocols (`lab.relay.v1`, `lab.attach.v1`), join strings (`lab-join-1.`) and error codes (`labd_outdated`, `labd_too_old`), the tmux session options (`@lab_lane`, `@lab_launch`, `@lab_generation`, `@lab_terminal`), the telemetry labels (`lab.provider`, `lab.kind`, `lab.role`), the session cookie (`lab_session`), the UI's `localStorage` keys (`lab-ui-*`), and the default branch of a launch (`lab/<issue>`).

### Old environment names

Every variable a binary reads has its new name, and each is read through one lookup (`internal/compat`, which `setup.Host` and every binary use): when the new name is unset or empty and the old name is set, the old one's value is used, and the binary warns once per variable on standard error, which a service's log holds: `atcd: LABD_STATE_DIR is deprecated: set ATCD_STATE_DIR`. The old name is the new one with its prefix swapped: `ATC_TOWER_` for `LAB_CONSOLE_`, `ATCD_` for `LABD_`, and `ATC_` for `LAB_`. The new name wins when both are set. The tests' variables follow the same rule (`ATC_TEST_DATABASE_URL`, `ATC_TEST_BACKEND`, `ATC_TEST_REQUIRE_DATABASE`, `ATC_HYGIENE_DENYLIST`); the fake agent CLI's and the fixture tools' variables are renamed with no old name.

- **A session's variables** ([terminal.md](./terminal.md#environment)): `atcd` sets each `ATC_*` variable of a launch and, until v1.0.0, the same value under its `LAB_*` name too, so a script in a repository that reads the old name keeps working. No binary reads them: `atcd` knows a session by its process, not by its environment.
- **Env files of setup.** Setup owns an env file whose header the old setup wrote (`Written by lab-console setup`, `Written by labd setup`) and writes its own header in its place. Each `LAB_CONSOLE_*` and `LABD_*` line takes its new name, or goes when the file also sets the new name. Every other line stays, as before.

### Old directories

On its first start, and at the start of every command that uses them, each binary moves its old directories to the new ones: `atc-tower` the console's (`serve`, `setup`, `teardown`, `db copy`) and `atcd` its own (`run`, `join`, `setup`, `teardown`). `atc` moves nothing. A command moves them only once it has read its command line and its environment and starts its work: never for `version`, `help`, `-h` or `--help`, an unknown flag, an extra argument, a join string that does not parse, or an environment `atc-tower serve` refuses.

1. A directory is moved only when it is the default, not named by `ATC_TOWER_DATA_DIR`, `ATCD_STATE_DIR` or their old names, and only when the old path is a directory and the new path does not exist. The move is one `rename`, so it is whole or not done.
2. The old path then becomes a symbolic link to the new one, so a unit, an env file, a running `labd` or `lab`, or a database URL that names an old path still finds its file. A new install makes no link.
3. When both exist, the new one is used, the old one is left as it is, and the binary warns once that it holds files it no longer reads. An old path that is already a link is left as it is.
4. In `atcd`'s state directory, `atcd` makes `labd.sock` a link to `atcd.sock` while it serves, so a `lab mcp` started before the upgrade, which dials `~/.local/state/labd/labd.sock`, reaches it. It takes its lock as `atcd.lock`, and refuses to start while another process holds `labd.lock` in the same directory: a `labd` that still runs.
5. `atc` dials `atcd.sock` of the state directory, and, when `ATCD_STATE_DIR` is unset and `atcd.sock` does not exist, `labd.sock` of the old state directory, so it reaches a `labd` that runs until the owner restarts it.
6. The console's SQLite file is `atc-tower.db` in the data directory. When the database URL is unset, `atc-tower.db` does not exist and `lab-console.db` does, the console uses `lab-console.db`, and its backups keep the name `lab-console-YYYY-MM-DD.db`; a database file is never renamed. Retention deletes old backups of both names. `teardown --purge` removes both files and both links, and `atcd teardown --purge` removes `labd.sock`, `labd.lock` and the old state directory's link.

A test binary never moves, links or dials an old path outside the temporary directory (`compat.MayTouch`), so no test touches the directories of the person who runs it.

### Old tmux socket

`atcd` makes new sessions only on the `codeatc` socket, and it never starts a server on `lab-console`. The server on `lab-console` holds the managed sessions of a `labd` from before the upgrade, so `atcd` treats it as a second console server for as long as it runs ([terminal.md](./terminal.md#tmux-sockets)):

- **Discovery** marks a pane on either socket `tmux_console` true, and a session on either with `@lab_lane` is managed ([session-discovery.md](./session-discovery.md#tmux-sockets)).
- **The terminal part** lists the sessions of both servers, and runs every command on the server that holds the session: stop, type, capture, rename, attach and the upkeep. A session ID of the old server is tagged (`old:$3`), so that an ID never names a session of the other server; a name is looked up on `codeatc` first, then on `lab-console`. A command whose answer says a session is missing (a capture, a key, a rename) falls back to `lab-console` on that answer. The ones whose answer does not (building the attach client, a close, which takes a missing session for done, an option read, which answers empty, and the window size, which `display-message` answers empty) ask both servers with `has-session` first. An attach of a session on `lab-console` uses `-L lab-console`.
- **Names.** The upkeep renames a session on either server to `atc-<handle>` on its own server, as it renames any session whose name is not its handle's, so a `lab-<handle>` session is adopted under the new name. tmux cannot move a session between servers, so it stays on `lab-console` until it ends.
- **The end.** When the last session on `lab-console` ends, its server exits, and `atcd` finds no server there ("no server running", which is not an error). Nothing else is needed.

### Old MCP tool names

`atc mcp` serves each tool under its `atc_*` name and answers a call to its `lab_*` name the same way. The list it answers (`tools/list`) depends on the name it was started as: `atc mcp` lists the `atc_*` names only; `lab mcp`, through the `lab` symlink, also lists each `lab_*` name, with the description `Alias of atc_<name>, kept until v1.0.0.` and the same schema. An agent whose MCP configuration still says `lab mcp` therefore keeps the tool names its session already used, and sees the new ones the brief names. The MCP server's instructions name the `atc_*` tools.

### Old message header

`atcd` writes `[atc message <id> from …]` and `Reply with: atc send --reply <id> "<text>"  (or the atc_send tool with reply_to)` ([messaging.md](./messaging.md#what-the-recipient-sees)). A session started before the upgrade may still hold messages with `[lab message …]`. The brief ([coordinators.md](./coordinators.md)), the session rules and the MCP server's instructions say that a message starts with `[atc message …]` or, from before the rename, `[lab message …]`, and that both mean the same.

### Old service units

`atc-tower setup` and `atcd setup` replace the units the old setup wrote: before they install their own, they stop and remove `lab-console.service` and `labd.service`, or the LaunchAgents with the old label prefix ([Renamed from Lab Console](#renamed-from-lab-console)), when the file starts with `Written by lab-console setup` or `Written by labd setup`, as teardown removes its own. An old unit without that header (one installed by hand) is never touched: setup warns that it is there and may run the old binary, and goes on. `teardown` removes the old units with the header as well. Setup writes `atc-tower`'s and `atcd`'s units with the new names and labels, and the header `Written by atc-tower setup` or `Written by atcd setup`.

### Tests of the compatibility

One test for each rule, each with a throwaway `HOME`, `XDG_*` directories and tmux sockets:

- an old variable is read, with its warning, and the new one wins over it;
- the old directories are moved and linked on first start, left alone when both exist, and the old SQLite file is used;
- a `lab-*` session that one handler launched on a disposable socket is managed by a second handler that has that socket as its old server: renamed to `atc-<handle>` and stopped there, with nothing started on its own server. In production the old server is `lab-console` only when the socket is the default, so a test with a disposable socket never reads the real one;
- a call to each `lab_*` tool reaches the `atc_*` handler, and `lab mcp` lists the aliases while `atc mcp` does not;
- the brief, the session rules and the MCP instructions name both headers;
- setup removes the old units it wrote and keeps a hand-installed one.

## Database migrations

`atc-tower` embeds its SQL migrations, one directory per backend, and applies them at startup, each file in its own transaction, recording the version and checksum in `schema_migrations`. A newer schema than the binary knows, or an applied file that differs from the embedded one, stops the console with an error ([data-model.md](./data-model.md#migrations)).

Tests run against a real database on either backend ([data-model.md](./data-model.md#tests)): SQLite in a temporary directory when `ATC_TEST_DATABASE_URL` is unset, and Postgres when it is set. CI runs every test that uses the store twice: once on SQLite, and once on a PostgreSQL 16 service container (`postgres:16-alpine`, the oldest major version the store supports) through `ATC_TEST_DATABASE_URL` ([Continuous integration](#continuous-integration)). `ATC_TEST_BACKEND=postgres` without a URL starts a disposable cluster with `initdb`.

Backups: on SQLite, the nightly copies in `backups/` of the data directory ([data-model.md](./data-model.md#sqlite-file)). On Postgres they are the owner's, with `pg_dump` or the server's own backups.

## Enrolling a machine

To enroll a machine in a fleet, the owner:

1. Installs the binaries on it ([Releases](#releases)).
2. Creates a join string for the machine in the console's Machines page. It names the machine and expires after one hour.
3. Runs `atcd setup <join-string>` on the machine, which joins the console and installs and starts `atcd`'s service ([`atcd setup`](#atcd-setup)).
4. Confirms that the machine appears in the console with its sessions.

[docs/deployments/fleet-tailscale.md](../deployments/fleet-tailscale.md) walks through a fleet from the console's setup to its last machine.

## Upgrading an existing install to phase A

Phase A of [proposal 0001](../proposals/0001-portable-deployments.md#plan) moves the settings that earlier releases compiled in (a base URL, a time zone, worker caps by host name, a coordinator machine by name, a memory floor) into the environment and the database, and gives projects a tracker and a memory instead of Beads and Engram columns. An existing install is a fleet with Tailscale access, and keeps working if the owner takes these steps in this order. The steps that must happen before the upgrade come first. The release needs no new variable.

**Before upgrading:**

1. Back up the console's database (`pg_dump`). Migration `0011_settings_access.sql` moves two project columns into new ones and drops them, and migrations only go forward ([data-model.md](./data-model.md#migrations)).
2. Keep `ATC_TOWER_OWNER_TOKEN_HASH`, `ATC_TOWER_OWNER_LOGIN`, which the `tailscale` provider requires, and `ATC_TOWER_DATABASE_URL`, without which the console would start on a new SQLite file. Leave `ATC_TOWER_MODE` and `ATC_TOWER_ACCESS` unset. Nothing else needs setting: the console takes its address from each request that `tailscale serve` sends ([The address of each request](#the-address-of-each-request)), and stores the time zone the earlier release counted its days in ([The time zone](#the-time-zone)). `ATC_TOWER_BASE_URL` and `ATC_TOWER_TIME_ZONE` remain optional overrides.

**Upgrading:**

3. Upgrade the console. On its first start it applies migration 0011, stores the time zone and logs it: `ATC_TOWER_TIME_ZONE` when it is set, else `America/New_York` for a database whose daily rollup has counted days, which is the zone those days were counted in (step 4 of [`atc-tower serve`](#atc-tower-serve)).
4. Upgrade `atcd` and `atc` on each machine, at any pace. Until v0.3.0 a console and an `atcd` of either release work together: both write the issue field under its old and its new name, and a launched session gets `LAB_BEADS_ISSUE` beside `ATC_ISSUE` ([worker-protocol.md](./worker-protocol.md#issue-references-across-versions)).

**After upgrading, in the console's Settings page:**

5. Set each machine's worker cap. Earlier releases compiled the caps in by host name and gave 2 to every other machine; now every machine takes the default of 2 until its cap is set.
6. Set the default coordinator machine. Earlier releases started a coordinator on a machine of a compiled-in name when the project named none; now, until the owner sets it, such a start is refused, unless exactly one machine is enrolled.
7. Check the other settings: "New machines run workers" is off and the memory floor is 4 GiB, as before, and the time zone is `America/New_York`, or the zone `ATC_TOWER_TIME_ZONE` named. The display zone can change freely; pre-cutover legacy days keep their original zone.
8. Check each project's tracker and memory. A project with a Beads database now has the `beads` tracker with it, and every existing project has the `engram` memory with its Engram project, or its slug where it named none, which is what its brief said before.
9. If `ATC_TOWER_TIME_ZONE` is set, remove it from the console's environment when convenient. A console that finds it while the zone is stored only logs that it is not needed.
10. Restart running coordinators when convenient, so they get the new brief. Until then their `atc_launch` calls with `beads_issue` keep working.

**What behaves differently for the owner:**

- `atc resume <project>` and `atc hands-off off` no longer work: they answer `403 forbidden` and say to use the console's page. Resume a project, and turn hands-off off, in the console's page. `atc pause`, `atc stop-workers` and `atc hands-off on` work as before. An agent can pass for the owner at `atcd`'s socket, and a kill switch it could undo protects nothing ([coordinators.md](./coordinators.md#kill-switches)).

The checks of this phase: the install runs on it after these steps, the generic [hygiene check](#hygiene-check) passes over `cmd/` and `internal/`, and a project with tracker `none` and memory `none` runs a supervised coordinator cycle (a coordinator starts, a launch waits for approval, the approved worker runs and reports).

## Upgrading to release A2

Release A2 of [proposal 0002](../proposals/0002-schedules-handles-terminals.md) needs no step of the owner's beyond the backup every upgrade starts with. On its first start the console applies four migrations, each in its own transaction, before it serves ([data-model.md](./data-model.md#migrations)):

1. `0012_session_handles.sql` gives every session, live or ended, a handle in the default form (`<project slug, else machine name>-<role>-<n>`) and seeds the counters.
2. `0013_terminals.sql` creates `terminals` and widens the subject kinds of `events`. Checking the new constraint reads every row of `events`, the largest table, once, so this start takes longer than others; nothing waits on it, because the console serves only after its migrations.
3. `0014_session_resume.sql` adds the coordinator's restart setting, the link of a lane resumed from an observed one, the index of the launch rate and the approval kind `relaunch`.
4. `0015_owner_requests.sql` creates `owner_requests` and widens the attachments' types.

Then upgrade `atcd` and `atc` on each machine, at any pace. An A2 `atcd` names its features at session open ([worker-protocol.md](./worker-protocol.md#open-a-session-and-negotiate)); until a machine's `atcd` is upgraded:

- its running managed sessions keep their `atc-<lane>` tmux names, and are renamed to `atc-<handle>` while they run, with any browser still attached, the first time the upgraded `atcd` reads desired state ([terminal.md](./terminal.md#session-naming));
- its New terminal button is off, and a launch with launch options to it is refused (`409 launch_options_unsupported`);
- wrapper lines on every machine keep naming senders by `name:` or `lane:`, until every machine's `atcd` names `handles`;
- `atc ask` and the other request commands answer `404` there.

### What owner requests change

[Owner requests](./owner-requests.md) behave differently in these ways:

- **Attachments refuse more paths.** `atc send --attach` and `atc_send` now refuse, besides `*.key`, `auth.json`, `.credentials.json` and `atcd`'s files, every file inside `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube`, `~/.docker`, `~/.claude`, `~/.codex`, `~/.config`, `~/.local/share/atc-tower`, `~/.local/share/keyrings` and `~/Library/Keychains`, and every `.env*`, `*.pem` and `id_*` file ([messaging.md](./messaging.md#attachment-paths)). A message that attached one of them before is refused with `403 forbidden`, naming the file.
- **Markdown and HTML files** can be attached, and an HTML file runs on the Approvals page and in the inbox in a sandbox ([messaging.md](./messaging.md#html-artifacts)).
- **The Approvals badge** counts the requests that wait on the owner besides the pending approvals.

## Upgrading to release A3

On its first start the console applies `0016_schedules.sql`, which creates `schedules` and `schedule_runs` and adds `messages.schedule_id`; no schedule exists until the owner makes one. `atc schedule` and `atc_schedules` answer `404` from an `atcd` older than A3. The schedules read the console's time zone, which phase A stored ([schedules.md](./schedules.md#timing)).

## Upgrading to phase B

Phase B of proposal 0001 changes the store, not the database server. An install with a `postgres://` `ATC_TOWER_DATABASE_URL` stays on Postgres.

1. **Before upgrading, take a `pg_dump` of the console's database.**
2. Install the release and restart the console. It applies the new Postgres migrations, if the release has any, and logs its schema version. Nothing else changes: no variable, no unit and no setting.
3. To move to SQLite later, stop the console, run `atc-tower db copy --from secrets --to sqlite:///<data dir>/atc-tower.db`, remove `ATC_TOWER_DATABASE_URL` from the console's secrets file, and start it.

## Visible changes on upgrade

Changes a release makes to what the owner sees, with no step to take unless the owner wants the old behaviour back:

- **Release G1: Backlog is what is pending, To do what is next.** The task files reader's state table maps `queued`, `proposed`, `planned`, `not started`, `new` and `pending` to `backlog`, and `next` and `up next` to `todo`; `open` stays `todo`. A task file whose state comes from a checklist with nothing checked, or a ledger row with an empty State cell, is `todo` only when it is ready, else `backlog` (a ledger row with an empty State cell was `unknown`). So items move from To do to Backlog on the Work board, and the project list's summary counts them there ([work.md](./work.md#the-state-table)). Beads is unchanged. A project that wants a word back in To do maps it in its tracker's States (`state_map`), such as `queued` → `todo`.

## Continuous integration

`.github/workflows/ci.yml` runs on each pull request, on each push to `main` (a branch with a pull request is tested by its pull request run, not by a push run, so a push cannot report a `tests` check that skips the stress gate), and by hand on any branch (`gh workflow run ci.yml --ref <branch>`). Its test jobs are independent: one that fails does not stop or hide another, and "Re-run failed jobs" reruns only the jobs that failed. Each Go job runs with the race detector, on `ubuntu-latest`, within 30 minutes.

| Job | What it runs |
|---|---|
| `unit (no database)`, `unit (sqlite)`, `unit (postgres)` | The unit packages |
| `system (no database)`, `system (sqlite)`, `system (postgres)` | The system packages: those whose tests start tmux, the fake agent or sign-in CLIs, `atcd`, the console or the demo |
| `browser (sqlite, shard 1)`, `browser (sqlite, shard 2)`, `browser (postgres, shard 1)`, `browser (postgres, shard 2)` | The browser tests in two disjoint shards per backend, behind the build tag `browser` ([console-api.md](./console-api.md#tests-of-the-ui)) |
| `select` | Produces and validates the complete plan and chunk matrix |
| `stress (<backend>, chunk <n>)` | Pull requests and manual dispatches: changed tests under CPU load, on SQLite and Postgres with Chrome stable, in up to eight chunks per backend, each within 25 minutes |
| `tests` | Nothing: it passes when all required unit, system, browser shard, and stress jobs passed; skipped stress is accepted after successful selection of an empty plan and a passing results check, or on a push to `refs/heads/main` with selection skipped |
| `quarantine (sqlite)`, `quarantine (postgres)` | Only quarantined tests; non-required, outside `tests` |
| `setup-local` | `scripts/ci-setup-local.sh` ([Tests](#tests)) |
| `hygiene` | `make hygiene` ([Hygiene check](#hygiene-check)) |
| `lint` | golangci-lint with `--build-tags browser`, so the browser test files are linted too, and `scripts/test-packages.sh check`. Its `forbidigo` rule refuses `time.Sleep` in test files: a test waits on a condition, through `internal/testwait.Until` (the one helper that pauses between checks), a channel, an injected clock or `testing/synctest`. `.golangci.yml` lists the test files that still sleep, to be emptied, and a file in a `testing/synctest` bubble, where a sleep advances the fake clock |

`scripts/test-packages.sh` puts each package of the module in one group. The system packages are listed in the script; every other package is a unit package. A package whose test binary links `internal/store/storetest` runs on the database `ATC_TEST_DATABASE_URL` names, so it runs in the `sqlite` job of its group and again in the `postgres` one, against a `postgres:16-alpine` service container ([data-model.md](./data-model.md#tests)). Every other package runs once, in the `no database` job. `scripts/test-packages.sh check` lists every package with its group and fails when one is in none or a listed system package does not exist, so a new package is always tested. `make test-group GROUP=<unit|system> DATABASE=<db|none>` and `make test-browser BROWSER_SHARD=<1|2>` run one job's tests locally; `make test-browser` runs both shards together; `make test` still runs the whole suite.

**Test reports.** Each `unit`, `system`, `browser` and `quarantine` job runs `go test -json` through `scripts/testreport` (`make test-group`, `make test-browser` and `make test-quarantine` with `TEST_JSON` set). The log keeps what `go test` alone prints: each package's result, and the output of the tests that failed. The job's summary lists its failed tests and its 10 slowest top-level tests. The JSON stream is uploaded, with `always()` even after failure or cancellation (including a job timeout), as the artifact `go-test-json-<group>-<none|sqlite|postgres>-attempt-<n>`, kept 30 days, for the [CI failure ledger](#ci-failure-ledger). Browser artifacts include `-shard-<1|2>` between the database and `-attempt-<n>`; the ledger recognizes these shard job names and artifacts. A test counts as failed when it reports a failure and none of its subtests does. The tests still running when their package failed (a panic, a timeout; the last action of each is `run` or `cont`, not `pause`) count together as one failure, a hang, since one cause stops them all: it is named for the test the panic lists first under `running tests:` (Go sorts the list by name) among those still running with plain names, for the one test when only one was running and the panic lists none, and `(timeout)` otherwise, and it records every running test with a plain name with the duration the panic gives it, sorted longest first (unknown durations last, ties by name). Invalid names are dropped and only their count is summarized; a hang with no valid listed title uses its single remaining valid name or `(timeout)`. The literal `(timeout)` also covers panics without a named test. A test that reported its own failure beside a hang is a failure of its own. A package that failed with no test failed or running, as a failed build does, counts as one failure, named `(package)`. GitHub documents [`always()`](https://docs.github.com/en/actions/reference/workflows-and-actions/expressions#always) as true even after cancellation, unlike `!cancelled()`. A [job timeout cancels the job](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax#jobsjob_idtimeout-minutes); an upload failure, such as an outage of the artifact service, does not fail the job (`continue-on-error`), so the tests alone decide its result; upload is best-effort within the [cancellation grace period](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-cancellation), not a guarantee after runner loss or forced termination. The ledger accepts `failure` and `timed_out`; cancellations record nothing, including timeouts reported as `cancelled`. The jobs that upload check out the code with `persist-credentials: false`.

Branch protection on `main` requires `tests`, `setup-local`, `hygiene` and `lint`. `tests` stands for the required test jobs, so adding or renaming one needs no change to branch protection. The independent `quarantine` jobs are deliberately excluded.

**Reliable tests.** In-flight kill-switch tests bound query-hook, handshake and completion waits with local deadlines. Cleanup disarms and releases hooks before server and store shutdown, including after failed assertions; asynchronous requests return errors to the test goroutine. A test that waits waits on a condition it can observe, never on a fixed sleep, and a longer sleep or a larger timeout never fixes a flaky test. Before a pull request, `make stress` runs the Go tests the branch added or changed 20 times in a row, with the race detector, on two CPUs that busy loops keep loaded (`scripts/stress.sh`, [CONTRIBUTING.md, "Stress gate"](../../CONTRIBUTING.md#stress-gate)). A test counts as changed when a line of its function changed, or of a helper in its package's test files that it reaches.

### Pull-request stress gate

The `select` job runs `scripts/stress.sh -direct -b origin/<base>` on the pull-request head, not the synthetic merge commit. On `workflow_dispatch`, optional `stress_tests` input adds exact names through the same validated `Stress-Tests` trailer. Selection queries open PRs for the dispatched SHA using the default read token, then uses the matching PR base and body through environment variables. No match uses `origin/main` and an empty body; multiple matches fail closed. It selects tests whose own lines changed; a new test file counts whole. Unlike local helper-aware selection, changing a helper alone selects no tests. Each chunk runs on SQLite and PostgreSQL 16, with Chrome stable, `-race`, and two CPUs beside two busy loops: 20 runs per Go test, 10 per browser test. Quarantined package/test pairs are removed before running, including explicit additions.

**Tests that need another operating system.** A test that can only run on one OS (a macOS path alias, a case-insensitive file system) declares it with `testos.Only(t, "darwin")` from `internal/testos`, which skips with the message `os-only: needs darwin`. The reason is the skip's own message (the log line Go prints just before `--- SKIP`), never an earlier `t.Log` line, and every skipped round of a test must declare the same system; a mix is an ordinary skip. `stresscheck record` marks a test whose every skip carried that message, and `stresscheck verify` then reports it as `not stressed: needs darwin` instead of failing it, when every round skipped on both backends with the same declared system; `scripts/stress.sh` applies the same rule for a local run through `stresscheck osonly LOG`. Any other skip on every backend still fails the gate, so a test cannot hide behind a skip without naming its OS. Nothing stresses such a test on Linux: the macOS CI jobs ([proposal 0013](../proposals/0013-macos-ci.md)) run it once per pull request, and until they exist, or when a change to one needs the 20 loaded runs, a person runs `make stress` on a Mac (the tests X115 added are covered this way).

A description line `Stress-Tests: TestAlpha TestBeta` adds exact top-level names (space- or comma-separated), resolved across tracked test files and added as anchored `-run` patterns. Multiple lines combine. Names must match `Test[A-Z0-9_][A-Za-z0-9_]*`; patterns, shell syntax, unknown names and empty trailers fail. The description is passed through an environment variable, never interpolated into shell code. Reviewers require additions when product code or a helper changes behavior under an otherwise unchanged test.

A first `select` job produces the complete `-list` plan before installing tmux or Chrome. A later `plan` job waits for Go and browser reports and distributes individual repetitions into up to eight chunks, putting each run where its package and tags are already built if it fits the target there, else in the fitting chunk that ends cheapest, using measured durations with defaults of 240 seconds per browser repetition and 10 seconds per other repetition, plus 120 seconds per package and build-tag combination in each chunk. A test may occur in several chunks; each chunk plan adds a fourth tab-separated field with its positive repetition count. Tests with the same package, tags, and count share an anchored pattern. These conservative estimates choose the smallest chunk count that fits 1100 estimated seconds, and in which each chunk's estimate plus the reserves of the runs it holds (below) fits the 1320-second execution budget; an oversized selection fails with the complete list. Actual execution is also bounded to 22 minutes per chunk within a 25-minute job. Estimates are scheduling hints, never permission to sample. Empty selections start no stress runners. At most eight stress runners start, and each starts only for a nonempty chunk.

Both backend results are required. For each selected test, the verifier sums repetitions across chunks independently for each backend, requiring exactly ten browser or twenty Go repetitions on both. Every result row must account for its positive assigned count with passes, skips, or failures. A selected test must pass every round on at least one backend, with no failures on either backend. Duplicate or excess repetitions, missing or partial results, and invalid backend identities fail closed. Tests skipped on both backends fail by name. The required `tests` aggregate checks selection, all stress chunks, and their per-test results. Skipped stress is accepted when selection succeeds with an empty plan and results verification passes. Skipped selection and stress together are accepted only on a push to `refs/heads/main`. The untrusted PR description remains an environment variable and quarantine exclusions apply before chunking. Required checks match by name across events, so no other workflow may report a check named `tests`. Quarantine remains non-required.

### Nightly soak

`.github/workflows/soak.yml` (the workflow `Soak`) runs every night at 03:23 UTC on `main`, and by hand on any branch (`gh workflow run soak.yml --ref <branch>`). It finds the flakes a pull request's one run and its stress gate missed ([proposal 0008, "Flakes"](../proposals/0008-testing-and-ci.md#flakes)): it runs the `system` and `browser` jobs three times each, on both backends, as independent jobs on fresh runners.

| Job | What it runs |
|---|---|
| `system (no database, run <n>)`, `system (sqlite, run <n>)`, `system (postgres, run <n>)` | `make test-group GROUP=system`, as the CI job of the same backend |
| `browser (<sqlite\|postgres>, shard <1\|2>, run <n>)` | `make test-browser BROWSER_SHARD=<1\|2>` in Chrome stable, with `ATC_BROWSER_BUDGET=1` |

`<n>` is 1, 2 or 3: 21 jobs a night, each within 30 minutes, with no `fail-fast`. Each uploads its `go test -json` stream as in [Test reports](#continuous-integration), named with its run: `go-test-json-system-<none|sqlite|postgres>-run-<n>-attempt-<a>` and `go-test-json-browser-<sqlite|postgres>-shard-<1|2>-run-<n>-attempt-<a>`. Quarantined tests are skipped, as in the required jobs; the `quarantine` jobs of every CI run already run them. One soak runs at a time per branch; a second waits rather than cancelling the first, whose failures would then go unrecorded.

`ATC_BROWSER_BUDGET=1` turns on the browser tests' performance budgets, the one exception to their rule against asserting elapsed time ([console-api.md, "Tests of the UI"](./console-api.md#tests-of-the-ui)): a regression fails the soak, never a pull request on a loaded runner. Set it locally to check a change against the budgets.

The soak requires nothing and gates no merge. Its failures reach the [CI failure ledger](#ci-failure-ledger) like CI's, with the event `schedule` (or `workflow_dispatch`), the branch and the commit; on `main`, a soak job whose report shows no failed test opens a job issue, as a CI job's does. The release gate reads only CI runs, but the ledger issue of a soak failure names its commit on `main`, so until it is triaged it blocks releasing that commit and its descendants ([versioning.md](./versioning.md)). The soak runs before the daily release (06:17 UTC) so the ledger has its failures by then. Its acceptance is a week of nightly runs with every failure in the ledger.

### Test quarantine

`scripts/quarantine.txt` contains whitespace-separated `package test issue owner expiry` entries; blank lines and lines starting with `#` are ignored. The package is module-relative (for example `internal/integration/browser`), the test is an exact top-level `Test...` function (including all its subtests), the issue is a positive repository issue number, the owner is a GitHub login, and expiry is `YYYY-MM-DD` in UTC. No patterns, subtest paths or whole packages are allowed. Expiry is inclusive: today through seven days ahead. The initial list is empty; adding an entry requires triage, not an assumption that an intermittent failure is harmless.

`make test-group` and `make test-browser` pass anchored `-skip` expressions only to the named package, never to another package with the same test name. An existing command `-skip` (either flag spelling) is combined with the package quarantine expression using `|`, producing one skip regex. Shard 1 skips the stable name-hash set selected by shard 2; shard 2 runs that set. Each non-quarantined test runs exactly once per backend. An empty list leaves the test command unchanged. `make test-quarantine` runs only the listed tests with anchored `-run`, once on SQLite and again on Postgres for packages that use the store (browser tests on both); no-database packages run only on SQLite. It does not retry. All invocations feed the same JSON report, even when a preceding package failed.

The independent `quarantine` jobs run on every CI run, upload the same reports as required jobs and feed the failure ledger. They are not dependencies of `tests` and do not use `continue-on-error`: their failures must remain visible to the ledger. A quarantine failure does not block merging or release selection: the release gate checks the required job conclusions, including the aggregate `tests`, rather than the whole workflow conclusion.

The stdlib-only Go command `scripts/quarantine` selects and validates tests; it needs no additional runtime. `scripts/test-packages.sh check` validates the list: all five fields, a real enabled top-level test, unique package/test pairs, a valid issue and owner, and the seven-day window. It discovers tests from source without executing test binaries or `TestMain`. CI lint also reads each issue through the GitHub API using only the default read token: it must be an issue (not a pull request), labeled `flake` and not `bug`. Local checks without CI do not access GitHub; reviewers also confirm that the issue and owner explain the quarantine. At expiry, fix the test or delete it with a note in its covered spec; do not silently renew the date instead of triaging.

### CI failure ledger

Every failed attempt of CI is recorded, so that a rerun that turns green never hides a failure ([proposal 0008, "Flakes"](../proposals/0008-testing-and-ci.md#flakes)). `.github/workflows/ci-failures.yml` runs when a run of CI or of the [nightly soak](#nightly-soak) completes with the conclusion `failure` or `timed_out`, on any branch and for any event. Cancelled runs and cancelled jobs record nothing.

Stress failures use the attempt's `stress-results-attempt-<n>-<backend>-<chunk>` JSONL: positive `Fail` counts create the same per-test issues as ordinary jobs, with failed-round counts rather than test output. Dispatch runs qualify; push to main runs no stress. PR runs exclude tests in the newest available `stress-changed-attempt-<n>` at or before this attempt, the direct-change plan published before explicit selections. Missing or malformed provenance skips PR stress records with a summary. Provenance is advisory and produced by PR code: a same-repository PR can hide its own PR-run stress flakes or open at most 20 issues per run. These artifacts remain bounded data, never executable code.

On main, a failed job with no failed test opens or comments on `CI failure: job <job name>`, with the usual labels, deduped by job name while open. Its body describes a job failure and links the job and run, with conclusion and attempt. The aggregate `tests` job only reports its needs and never receives a job issue; the workflow maintains an explicit aggregate list. Infrastructure job names must match `[a-z-]{1,40}` or the recognized test-job patterns. Jobs carried over from an earlier attempt record nothing: a different `run_attempt` or a start before the attempt's `run_started_at` excludes them. A missing current-attempt test artifact also skips the job, since it cannot establish which attempt produced the failure.

- **What it reads.** Fork runs (`head_repository.full_name` differs from this repository, including a missing value) get a summary only, never issues or comments; the workflow stops before reading their jobs or artifacts. For same-repository runs, the jobs of the attempt that completed, through the API; of those that failed or timed out in this attempt, each test job (`unit`, `system`, `browser` or `quarantine`, by its name, with the soak's `, run <1|2|3>` before the closing parenthesis) and its `go-test-json-…-attempt-<n>` artifact (with the soak's `-run-<n>` before `-attempt`), and stress jobs and their result artifacts. A failed job without a failed test is listed in the summary; on main it also receives the job issue described above.
- **What it records.** For each failure, counted as in [Test reports](#continuous-integration) (a hang is one failure however many tests it stopped), one GitHub issue titled `CI failure: <test> in <package>` (`<test>` is `(package)` for a failed build and `(timeout)` for a hang that names no test), labeled `ci-failure` and `untriaged`, or a comment on the open issue with that title. The issue or comment gives the test, its package, for a hang every valid test running when the package failed with its duration, longest first (names the stream does not show running and non-plain names are left out), and for each job of the run it failed in: the job (linked), the database (`none`, `sqlite` or `postgres`), the branch, the event, the commit and the run, with the last 60 lines (at most 6,000 characters) of ordinary test output, or the stress failed-round count. A test that failed in several jobs of one run gets one issue or comment for all of them. A test whose issue is closed gets a new issue: a closed issue is a fixed failure. The workflow creates the labels `ci-failure` and `untriaged` when they are missing. Triage replaces `untriaged` with `bug` or `flake`.
- **Limits.** At most 20 tests per run get an issue or comment; the summary says when more failed. Artifacts larger than 256 MiB are skipped before download, and at most 256 MiB of each remaining artifact is read. Duplicate job IDs are removed and issue/comment bodies stay below 60,000 UTF-8 bytes, omitting whole job sections rather than breaking output fences. An API write error is listed per test in the summary; later tests are still recorded, and the ledger exits nonzero after processing the run. Two failed runs that finish within seconds of each other can open two issues for one test, since the workflow has no concurrency group (a group keeps one pending run and cancels the others, which would lose records); the triager closes one as a duplicate.

**Trust boundary.** A `workflow_run` run uses the workflow as it is on the default branch and gets its token whatever started the run it reads. That run may be a pull request's, from a fork, and ran the pull request's own `ci.yml` and tests, so its job names, artifact names and contents, branch name and test output are untrusted data. Fork runs receive a summary only and cannot create labels, open issues or comment on existing issues. For same-repository runs the workflow therefore:

- checks out no code and runs nothing from the run it reads: it reads the run only through the API, with `gh` and `jq`, which the runner image provides;
- passes values from the event, the API and the artifacts to the shell only through environment variables and files, never through an expression inside a script, and never executes them; an artifact is read with `unzip -p`, so no path inside it is ever written;
- accepts a job name only when it is a recognized test-job name or matches `[a-z-]{1,40}`, a package path, a test name (Go's `Test`, `Fuzz` or `Example` name, then subtest names of printable characters other than a backtick, `<`, `>`, `@`, `\` and `|`), a branch name (letters, digits, `.`, `_`, `/`, `-`) and a commit (40 hexadecimal digits) only when they match, and skips or withholds what does not;
- writes test output into the issue truncated, stripped of control characters, bidi overrides/isolates and terminal escapes, inside a code fence longer than any run of backticks in the output, so the output cannot end the fence or mention anyone;
- has a token that can only read Actions and write issues (`permissions: actions: read, issues: write`).

## Hygiene check

The repository carries nothing of any one owner's deployment ([proposal 0001](../proposals/0001-portable-deployments.md#hygiene-check)). `make hygiene` runs `scripts/hygiene.sh`, which fails and lists each match when a tracked file under the paths it is given matches one of the generic rules. It runs over the whole tree, in CI too, with the private denylist when one is configured ([Private denylist](#private-denylist)). `make hygiene HYGIENE_PATHS='docs web'` checks only the paths given.

- **Home paths:** `/Users/<name>/` and `/home/<name>/`, except the placeholder `user` and `linuxbrew` (the Homebrew prefix `/home/linuxbrew/.linuxbrew`). Tests and fixtures use `/home/user/` and `/Users/user/`.
- **Tailnet names:** a `<name>.ts.net` name other than one below `example.ts.net`. Tests use `console.example.ts.net`.
- **Private repository URLs:** a GitHub URL (`https://github.com/<owner>/<repo>`, `git@github.com:<owner>/<repo>`, `ssh://git@github.com/<owner>/<repo>`) whose owner is the owner of the module path in `go.mod` and whose repository is not the module's own. The rule reads both from `go.mod`, so it names no one. Tests use `example/repo`.

A source file that must name such a shape to look for it (the fixture redactor's check, say) builds the pattern from parts, so the file itself does not match.

### Private denylist

The generic rules name no one. The owner's own terms (names, hostnames, the tailnet, machine names, emails, private repositories and projects) are in a private denylist that is never committed:

- **Where.** The file named by `ATC_HYGIENE_DENYLIST`, or, when that variable is unset, `${XDG_CONFIG_HOME:-~/.config}/codeatc/hygiene-denylist` if it exists. `ATC_HYGIENE_DENYLIST=` (set and empty) runs the generic rules only. A denylist inside the repository is refused, and so is a path that is not a readable file.
- **Format.** One Perl regular expression per line, matched case-insensitively against each line of each tracked text file. Blank lines and lines starting with `#` are ignored. A line starting with `!` is an allow pattern: its matches are removed from a line before the deny patterns run, for a copyright line or a unit such as `250 ms` that shares a word with a machine name. The module path from `go.mod` is always allowed.
- **Output.** A denylist match is reported as `<file>:<line>: denylist: rule <n>`, where `<n>` is the rule's line number in the denylist, never with the text it matched, so a public CI log does not publish the terms.
- **CI.** The `hygiene` job writes the repository secret `ATC_HYGIENE_DENYLIST`, when it is set, to a file in the runner's temporary directory and points the variable at it. Without the secret, CI runs the generic rules only.

`make hygiene` needs `git` and `perl`, which macOS and the common Linux distributions ship. `scripts/hygiene_test.go` runs the script in a throwaway repository.

## Notification master key

Notifications require a protected `ATC_TOWER_DATA_DIR`; when neither this variable nor `HOME` exists, startup requires the owner to configure a data directory. The console sets its directory mode to 0700. On first start, when no encrypted notification records exist, create `notification-keys.json` atomically with mode 0600 in that 0700 directory. Generate a random 32-byte AES key, version 1. The JSON keyring has an active version and version-to-base64-key mapping. Refuse symlinks, permissive modes, malformed keyrings, and missing key versions. If encrypted records exist but the file is missing, corrupt, too permissive, or cannot decrypt existing rows, keep the console running with notifications degraded (`key_unavailable` in Settings). Do not send notifications or write credentials in this mode. Never silently generate replacement keys. VAPID keys are generated only when the owner begins registering the first browser device.

Back up this file separately from SQLite backups or Postgres dumps, using protected offline storage. Database backups alone cannot restore notifications; never bundle the key into the nightly database backup. Restore the matching keyring before starting a restored database. `db copy` needs the keyring copied separately by the owner. Loss of every key backup requires the owner to confirm Reset notifications in Settings (POST `/v1/notifications/reset` with `confirm: true`). This discards encrypted destinations, devices, installation secrets, pending payloads, and rules, then replaces the keyring; delivery metadata remains. Register destinations/devices again. Plaintext cannot be recovered.

The owner-only rotate-key route first atomically persists a new key version alongside all old versions, then re-encrypts destination, device, installation-secret, and prepared-payload records in one database transaction. A crash before commit leaves old versions usable; a crash after commit uses the new version. Keep old key versions while any retained database backup needs them, and back up the updated keyring separately after each rotation. No key is returned by the API or logged. `teardown --purge` deletes the local keyring along with console data; keep the separate key backup if retaining a database dump.

Notification links require an explicitly configured canonical HTTPS `ATC_TOWER_BASE_URL`; request-derived addresses are never used for outbound content. Without it, choose no link. All providers are outbound only; do not expose the console publicly.

## Open questions

- When to stop building for macOS 12 ([Go version](#go-version)).

The stress gate guards against accidental regressions. PR workflows, selection tools, quarantine and result verification come from the PR itself; this is not a boundary against hostile contributions. Reviewers must inspect changes to `.github/workflows/`, `scripts/stress*`, `scripts/changedtests`, and `scripts/quarantine.txt`. Each nonempty chunk runs on both backends; the aggregate requires successful selection and results verification, with empty plans accepted. The plan records its attempt and chunk matrix. Reruns use the latest result at or after that attempt per planned backend/chunk; older results and unplanned chunks are ignored, and missing planned chunks fail.

Selection runs early; a separate `plan` job waits for `select`, `go` and `browser`, and stress waits for planning. Planning first reads elapsed times from the latest successful CI push run on main, using the default Actions read token. For tests main has not measured, it uses this run's unit/system/browser report artifacts. Each source keeps a test's longest duration per database and turns it into an estimate, rounded up to a second. Browser tests plan at 2.5 times their longer backend duration (on SQLite they took about twice their unloaded time under load). Go tests plan at their longest duration (1.0: short Go tests finished well under 1.5 times their CI duration) plus twice their SQLite excess, so that excess plans at 3.0. The SQLite excess is the time a test's SQLite run took beyond its Postgres run and beyond two seconds: in-process work of the pure-Go SQLite engine under the race detector, which slows with the gate's loaded CPUs (a store test that spent 11 of its 14 seconds there took 1.7 to 3.8 times its unit time), while time both databases share is mostly waiting on processes, tmux and timers, which load slows far less (the integration tests take 14 to 21 seconds on either database and keep 1.0). A Go test with no Postgres duration counts all its time beyond two seconds as SQLite excess; one measured only without a database or only on Postgres has none. Each Go run also carries a reserve of 2.2 times its SQLite excess, the worst case seen (the slower runner took 54 seconds a run of a test planned at 34, its SQLite excess at 5.2), and a chunk takes a run only while its estimate plus its runs' reserves stays within the 1320-second budget. Each test plans at the larger of the two sources' estimates and reserves, so a change that slows a test plans with its own, slower duration; a run can only make its own plan more conservative. Missing measurements from both sources retain defaults (240 seconds for browser tests, 10 seconds for Go tests). Artifact bytes and parsed durations are bounded; unknown tests are ignored. A PR's durations steer only its own plan: understating them makes execution hit the runtime deadline and fail closed, while verification still requires every repetition. Chunks target at most 1100 estimated seconds, leaving margin within the unchanged 1320-second execution budget. The four-chunk and complete-selection requirements remain unchanged.

Full reruns replace the planning attempt and matrix, excluding stale results from earlier plans.

### Upgrading session hardening

Rerun `atc-tower setup local` or `atc-tower setup console` for a setup-managed install; do not hand-create the secrets file. Setup refuses a secrets file without its setup ownership marker (`NotOurs`). Setup moves the database URL and existing owner-token digest from its env file into a 0600 `secrets` file beside it, keeps the digest, writes `ATC_TOWER_SECRETS_FILE` into the nonsecret env file, and restarts when either file changes. A repeat preserves both files and the token. Teardown with `--purge` removes setup-owned secrets too.

For a hand-managed install, first create `~/.config/atc-tower/env` with the nonsecret settings: the reference unit’s `EnvironmentFile=` has no `-` prefix and the service fails to start without that file. Replace the old `~/.local/bin/atc-tower-serve` wrapper with the new reference unit and delete the wrapper. Sourcing a shell secrets file such as `~/.config/zsh/secrets.zsh` puts every shell secret into the console’s environment, which macOS shows in `ps eww`. Then move `ATC_TOWER_DATABASE_URL` and `ATC_TOWER_OWNER_TOKEN_HASH` into the console user's secrets file as `KEY='value'` lines, set ownership to that user and mode 0600, remove the variables from the unit environment and from the shell secrets file as well, and restart the console. Otherwise every login shell, including machine terminals and agents’ shell snapshots, still carries `ATC_TOWER_DATABASE_URL` and `ATC_TOWER_OWNER_TOKEN_HASH`. Do not print their values. Restart `atcd` on each machine; run `ATCD_PASS_SSH_AGENT=1 atcd setup` only where session forwarding is needed (hand-editing `~/.config/atcd/service.env` is not persistent across setup), or use HTTPS Git credentials. This hardening prevents accidental exposure; it does not isolate sessions from files of the same OS user. A separate console user remains deferred.

### Disposable test database containers

The optional `scripts/test-postgres.sh` helper starts only tmpfs-backed, automatically removed Postgres containers with the label `org.codeatc.test-postgres=1`. A timer inside each container terminates its database after 24 hours even if the caller exits. Callers still stop their recorded container ID after testing. Cleanup selects only that label, compares Docker's creation timestamp with a one-day cutoff, and reports matching IDs by default; `cleanup --stop` explicitly stops them. It never removes unrelated containers or selects by name. Existing unlabeled debris is reported for manual review rather than claimed by the helper.
