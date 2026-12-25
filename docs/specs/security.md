# Security

CodeATC gives whoever controls it shell-level power over every enrolled machine: it launches agents that run as the owner's OS user, with the owner's tools and keys. Security therefore depends on keeping the console private, authenticating every daemon, and constraining what agents do through rules and switches. This spec defines the trust model, access control, credentials, and guardrails. It covers requirements R23 to R25.

## Trust model

The owner decided that every session runs as the owner's own OS user, including autonomous ones. The consequences are accepted:

- An agent can do anything the owner can do on its machine: read the owner's files, use the owner's SSH and GitHub credentials, and run any command its permission mode allows.
- Account boundaries don't contain a misbehaving agent. Rules, limits, review, and kill switches do.
- Anyone who controls the console, or a daemon credential, can run commands on that machine as the owner's user.

The design keeps the console and its credentials as hard to reach as an SSH key to every machine.

## Access to the console

The console is private to the owner, in every mode:

- `atc-tower` listens on a loopback address only (`ATC_TOWER_LISTEN`, `127.0.0.1:8741` by default) and refuses any other. Publish it only on an owner-controlled private network through an authenticating proxy; never expose an unauthenticated route or the backend listener.
- Who may use it is decided by an **access provider**, chosen by `ATC_TOWER_ACCESS` ([deployment.md](./deployment.md#atc-tower-serve)). The provider is a small interface in `internal/console` (`access.Provider`): its name, its startup check, and the identity of a request (the owner's login, or a refusal). The console builds one provider at start and every owner route asks it; nothing else in the console knows which provider runs.
- Every provider keeps the parts that do not depend on the network, as [Sign-in and sessions](#sign-in-and-sessions) defines them: the owner token sign-in, compared as a SHA-256 digest in constant time; the 12-hour `HttpOnly`, `SameSite=Strict` session cookie, `Secure` whenever the base URL is `https://`; the Origin check on every state-changing request and WebSocket upgrade; and the sign-in rate limit, a growing delay on wrong tokens that never refuses the right one.

| Provider | Who the caller is | The console refuses to start unless |
|---|---|---|
| `tailscale` | The owner, when the single `Tailscale-User-Login` header equals `ATC_TOWER_OWNER_LOGIN` | `ATC_TOWER_OWNER_LOGIN` is set, and the listen address is loopback |
| `local` | The owner, by the owner token alone; the login is `ATC_TOWER_OWNER_LOGIN`, or the OS user when it is unset. Every request must also pass the Host check | The listen address is loopback, the base URL's host is a loopback host (a loopback address, `localhost`, or a name that ends in `.localhost`), and the base URL's port is the listen address's port |
| `proxy-header` | A single configured identity header equals the owner login, from a configured proxy peer | Loopback listener, explicit loopback proxy IP addresses, a valid identity header name, owner login, and a pinned HTTPS base URL |

### What refuses startup

Each of these stops `atc-tower serve` at its first step with exit status 2 and a message that names the variable and never repeats a secret ([deployment.md](./deployment.md#atc-tower-serve)):

| Check | `tailscale` | `local` |
|---|---|---|
| `ATC_TOWER_OWNER_TOKEN_HASH` missing or not 64 hexadecimal characters | refused | refused |
| `ATC_TOWER_LISTEN` not a loopback address (`127.0.0.0/8`, `::1` or `localhost`) and a port | refused | refused |
| `ATC_TOWER_OWNER_LOGIN` unset | refused | the OS user is taken |
| `ATC_TOWER_BASE_URL` unset | allowed: each request gives the console's address ([deployment.md](./deployment.md#the-address-of-each-request)) | the default is `http://codeatc.localhost:` and the listen port |
| The base URL's host not a loopback host | allowed: `tailscale serve` publishes the console under its tailnet name | refused |
| The base URL's port not the listen port | allowed | refused, except when the listen port is 0 (tests), where the Host check takes the base URL as given |
| `ATC_TOWER_ACCESS` not a supported provider | refused | refused |

A mode only picks defaults, so `local` access in `fleet` mode, or `tailscale` access in `local` mode, starts when its checks pass.

### The `tailscale` provider

`tailscale serve` publishes the console over HTTPS on the tailnet, and the tailnet decides which devices reach it:

- Browser requests need the `Tailscale-User-Login` header that `tailscale serve` adds, and it must match the configured owner login. The `atcd` routes don't rely on that header; they authenticate with the daemon's Bearer credential ([Daemon credentials](#daemon-credentials)). Requests from tagged machines carry no identity headers at all.
- Spike S3 verified this on December 13, 2026. `sudo tailscale serve --bg --https=443 http://127.0.0.1:8741` on a Linux console machine published a loopback echo server, and a macOS machine called it as a tailnet client.
  - **From the owner's untagged device:** the backend received `Tailscale-User-Login` (the owner's login, in email format), `Tailscale-User-Name`, `Tailscale-User-Profile-Pic` (a URL), `Tailscale-Headers-Info`, `X-Forwarded-For` (the client's tailnet IP), `X-Forwarded-Host`, and `X-Forwarded-Proto: https`.
  - **Spoofing:** a client-supplied `Tailscale-User-Login` was replaced, not passed through.
  - **From a tagged machine** (`tag:server`): no `Tailscale-User-*` headers arrived, only `X-Forwarded-For`.
  - **WebSocket:** the upgrade succeeded (`101 Switching Protocols`), and frames arrived one second apart as sent.
  - **Server-sent events:** the stream was not buffered; each event arrived about one second after the last, as sent.
- On top of the tailnet identity, the owner signs in with the owner token: a random 64-hex-character string kept by the owner, in a password manager for example. The console machine never holds the token, only `ATC_TOWER_OWNER_TOKEN_HASH`, its SHA-256 as lowercase hex. The console hashes the presented token with SHA-256 and compares the result with that hash in constant time. A plain hash is enough because the token is high-entropy random, not a password. The session cookie is `Secure`, `HttpOnly`, `SameSite=Strict`, and lasts 12 hours. The one exception is `/ui/brand/`: the web app manifest and the logo's icons need the tailnet identity but no session, because a browser fetches a manifest without credentials and an installer fetches its icons on its own. They hold no data.
- Every state-changing request and WebSocket upgrade checks the `Origin` header against the console's exact HTTPS origin.
- A Tailscale ACL limits who can reach the console machine on port 443 to the owner's devices and the tagged machines.

The console's address is the `tailscale serve` name of the console machine (for example `https://console.example.ts.net`), which proxies to `127.0.0.1:8741`: `ATC_TOWER_BASE_URL` when it is set, else the `Host` and `X-Forwarded-Proto` that `tailscale serve` sends with each request ([deployment.md](./deployment.md#the-address-of-each-request)). No tailnet name is a default in the code.

### The `local` provider

The console and one `atcd` run on one machine, and the owner's browser on that machine is the only client. No network front vouches for anyone, so the owner token is the only credential:

- **Identity.** No header is read for identity. Every request that passes the Host check is the owner's as far as identity goes; the session cookie, from the owner token, is what lets it in. The owner's login, which events, join tokens and owner sessions record, is `ATC_TOWER_OWNER_LOGIN`, or the OS user when it is unset.
- **The Host check.** Every request, on every route (the owner's, the daemon's, `/healthz` and `/ui/brand/` too), must carry exactly one `Host` that equals the base URL's host and port, compared in lowercase, with the scheme's default port filled in when either side leaves it out. With the default base URL that is `codeatc.localhost:8741`, and `127.0.0.1:8741` and `localhost:8741` are refused. A refusal is `403 forbidden` with the message `open the console at <base URL>`, before anything else of the request is read. The check stops DNS rebinding: a web page on another site that makes its own name resolve to `127.0.0.1` reaches the listener, but with its own name in `Host`. The tailnet identity header ruled this out before. The WebSocket routes, which skip the WebSocket library's own origin check (`internal/console/terminal/attach.go`), rely on it and on the Origin check.
- **A host name of its own.** Cookies are not scoped by port: a `lab_session` cookie set for `127.0.0.1` or `localhost` is sent with every request the browser makes to that host, on any port, so a development server an agent runs on `127.0.0.1:3000` receives it and may log it. The default base URL is therefore `http://codeatc.localhost:<listen port>`, a name nothing else on the machine serves, and the cookie goes to that name only. A name that ends in `.localhost` is loopback by definition (RFC 6761): Chrome and Firefox resolve it to loopback themselves, as does systemd-resolved; `atcd` dials it at `127.0.0.1` without a resolver ([worker-protocol.md](./worker-protocol.md#join-tokens-and-the-join-string)). Unverified: Safari on macOS; where a browser does not resolve it, the owner adds `127.0.0.1 codeatc.localhost` to `/etc/hosts`. An owner may set the base URL to `http://127.0.0.1:<port>` or `http://localhost:<port>` instead; the console starts and logs a warning that the session cookie then reaches every server on that host.
- **`/ui/brand/`** (the web app manifest and the icons) needs the Host check and no session, as it needs the tailnet identity and no session under `tailscale`.

### The `proxy-header` provider

`ATC_TOWER_PROXY_TRUSTED_ADDRESSES` is a nonempty comma-separated list of literal loopback IP addresses, without ports, zones, CIDRs, host names, or empty entries. IPv4-mapped IPv6 addresses normalize to IPv4. There is no implicit trusted address. The listener remains loopback, so the authenticating proxy runs on the console machine; a remote proxy must use a local authenticated relay.

`ATC_TOWER_PROXY_IDENTITY_HEADER` must be an HTTP token beginning with `X-` (case-insensitive), excluding `X-Forwarded-*` and `X-Real-IP`. This keeps identity separate from routing, Origin, cookies, and Bearer credentials. The proxy must remove client-supplied copies and set exactly one value from its authenticated identity. Empty, duplicate, comma-joined, and non-owner values are refused with `403 forbidden`; comparison trims whitespace and ignores case, and records use the configured owner spelling.

Every route first checks the actual TCP peer (`RemoteAddr`) against the configured addresses. A missing, malformed, or untrusted peer is refused before headers, credentials, or bodies are used, including health and daemon routes. `Forwarded`, `X-Forwarded-For`, and `X-Real-IP` never establish trust. Browser routes then require identity, followed by the existing Origin and owner-session checks. Daemon routes keep their scoped Bearer credentials and need no identity header; the proxy must allow these routes through without an interactive login. The header never creates an owner session.

`ATC_TOWER_OWNER_LOGIN` must be nonempty and contain no comma (a comma would be indistinguishable from a joined header). It and an explicit HTTPS `ATC_TOWER_BASE_URL` are required. Origin and Secure cookies use that pinned URL, regardless of forwarding headers. Missing or invalid settings fail startup with variable names and no echoed values. The trusted IP authenticates a connection source, not a process: another process on the console machine able to connect from that IP can forge the header. The existing same-user trust model and owner token still apply. See the [fleet proxy example](../deployments/fleet-proxy-header.md).

### Threat model of each provider

All providers trust one person, the owner, and the machines that person enrolls.

- **`tailscale` (a fleet).** The tailnet decides which devices reach the console, `tailscale serve` vouches for the login, and the owner token proves it is the owner. `atcd` holds a per-machine credential that can report and relay only for its own machine.
- **`proxy-header` (a fleet).** The private network limits reachability, the configured proxy peer and its authenticated header vouch for the owner login, and the owner token creates the browser session. A same-machine process can imitate a trusted source IP; proxy trust does not isolate processes. Daemons retain scoped credentials.
- **`local`.** The agents run on the same machine as the console and share its loopback, so a Claude Code or Codex session that was tricked by what it read can send requests to the console. Therefore:
  - The owner token exists in plain text only once, when it is made: `setup` prints it on its standard output and writes it nowhere ([deployment.md](./deployment.md#setup-and-teardown)); the console's env file holds its SHA-256 only.
  - Nothing the agents can call creates an owner session or hands out the token or a cookie: not `atc`, not the MCP tools, not `atcd`'s local socket, and not a daemon route. A test calls every route of the local socket and every daemon route of the console and checks that none answers with a `lab_session` cookie or creates an `owner_sessions` row.
  - An agent can still read the owner's cookie by other ways. Any server it runs on a host the browser sends the cookie to receives the cookie with each request, which is why the default base URL is a host name of the console's own ([The `local` provider](#the-local-provider)). And an agent runs as the owner's user, so it can read the browser's cookie store on disk, which no setting of the console prevents ([Trust model](#trust-model)).
  - `atcd` takes a caller on its local socket with a controlling terminal and no session among its ancestors for the owner (`internal/daemon/localsock/procs.go`, [Local socket](#local-socket)), and an agent can fake that: it starts a process outside its own tree and gives it a terminal (a new tmux server, `script`, `setsid` with a pseudo-terminal). So an owner-only action that persists is not reachable through that path: none of phase A's settings (`PATCH /v1/settings`, a machine's worker cap, a project's tracker, memory and brief template) has an `atc` command or an MCP tool, and each needs the owner's session in the browser. The kill switches follow it too: through `atc` that caller may only stop things (pause a project, stop its workers, turn hands-off on), and resuming a project or turning hands-off off needs the browser ([coordinators.md](./coordinators.md#kill-switches)), because a kill switch an agent could undo protects nothing. Proposal 0002's schedules follow it, by the owner's decision: a schedule is created, edited, paused, resumed, run and deleted only through the owner's browser routes, and `atc schedule` and the MCP tools only read ([schedules.md](./schedules.md#why-browser-only)). A schedule's actions never lift a switch either: none resumes a project or turns hands-off off, and a switch that is on skips the run. Owner requests follow it too: the owner answers a request only on the browser's Approvals page, and every socket route of requests refuses the owner at a terminal, because an answer is the owner's decision, which an agent that passes for the owner would otherwise make for itself ([owner-requests.md](./owner-requests.md#checks)).
  - The sessions reach the console only as their machine, through `atcd`'s credential, with the same limits as in a fleet.
  - Other OS accounts on a shared machine reach loopback too, so `local` access is for a machine with one user, and the docs say so.
  - The console's files (its data directory, and in phase B its SQLite database and backups) are mode 0600 in a 0700 directory. The agents run as the same user and could read them, so the database holds the token's digest only, never the token, and only authenticated-encrypted notification credentials under a separately protected master key.

The console sends nothing to its authors in either mode. It connects to its database, owner-configured notification destinations, and, through `atcd`, the collector the owner configures for telemetry.

### Sign-in and sessions

The console implements the rules above as follows. The owner API and the sign-in routes are in [console-api.md](./console-api.md).

- **Identity.** The access provider gives the identity of each request ([Access to the console](#access-to-the-console)). The rest of this bullet is the `tailscale` provider's: `ATC_TOWER_OWNER_LOGIN` is the owner's Tailscale login name, and `atc-tower serve` refuses to start without it. The `Tailscale-User-Login` header must be present exactly once and equal it, compared case-insensitively after trimming whitespace. A request with two values is refused: `tailscale serve` replaces what a client sends, so a second value did not come from it. Everything the console stores about the owner (the actor of an event, the creator of a join token, the login of a session) uses the configured spelling, whatever case the header had. A request that fails this gate is answered `403 forbidden` before anything else of it is read, on every browser route, the sign-in page included. The `local` provider's gate is the Host check, with the same answer.
- **The listener.** The console listens on a loopback address only and refuses any other in its configuration, with every provider. Any process on the console machine can still reach it and, under `tailscale`, send an identity header of its own, which is the trust model above: such a process runs as the owner's user and holds more than the console gives. The owner token is what the header alone cannot give.
- **Sign-in rate limit.** A growing delay per failed sign-in, and no lockout, so nothing can keep the owner out. `POST /v1/session` checks every token at once, and the right one signs in at once, whatever came before. A wrong one is answered `401 bad_credential` only after the source's delay: 1 second after its first failure, doubling with each further failure to at most 30 seconds. While 16 wrong attempts of a source wait, a further wrong token is answered `429 too_many_attempts` at once, with `Retry-After` set to the delay, and is logged only as a count once a minute. Failures older than 15 minutes are forgotten. The source is the request's peer address, which is loopback under both providers (`tailscale serve` connects from `127.0.0.1`), so in practice the console keeps one count; that is safe because the count never holds back the right token. The counts live in memory, and a console restart clears them. A 64-hexadecimal-character token cannot be guessed in any number of tries; the delay keeps a misbehaving client from filling the log or spinning, and under `local` access an agent that floods the sign-in slows only wrong tokens.
- **Sign-in.** `POST /v1/session` takes the owner token (JSON `{"token": "..."}`, or the form of the sign-in page), hashes it with SHA-256 and compares the digest with `ATC_TOWER_OWNER_TOKEN_HASH` in constant time. A mismatch answers `401 bad_credential` and sets nothing. A match creates a session with a new random token of 32 bytes (43 base64url characters), stores only its SHA-256 digest with the login, and sets the cookie `lab_session` with that token: `HttpOnly`, `SameSite=Strict`, `Path=/`, `Max-Age` of 12 hours, and `Secure` whenever the console's address (`ATC_TOWER_BASE_URL`) is `https://`, which it always is in production. A development console on `http://127.0.0.1` gets no `Secure`, because a browser would not send the cookie back. The session ends 12 hours after sign-in, whatever its use. The console stamps `last_seen_at` at most once a minute (a request in between only reads the session) and keeps no other state, except a cache of the sessions it checked in the last 30 seconds (`OwnerCacheFor`), so a page that polls does not read the store on every request. Signing out drops the session from the cache at once. A due `last_seen_at` refresh waits in the store's write queue and rechecks expiry and the current stamp after acquiring the writer; ordinary checks within the minute remain reads.
- **Each request.** A route that needs the session checks the cookie's token against the stored digest, that the session has not ended, and that its login is the one the access provider gives this request (under `tailscale`, the identity header's), in that order after the identity and the origin. A refusal is `401 session_required`. A cookie copied to another tailnet user's browser opens nothing, because the identity header differs, and one copied from a signed-out session opens nothing, because the session is deleted.
- **Origin.** A request that changes state (any method but `GET`, `HEAD` and `OPTIONS`) or upgrades to a WebSocket must carry exactly one `Origin` header equal to the console's origin: the scheme and host of `ATC_TOWER_BASE_URL`, or, when it is unset, of the address the request was sent to ([deployment.md](./deployment.md#the-address-of-each-request)), compared in lowercase with the default port left out, so `https://console.example.ts.net` and `https://console.example.ts.net:443` are one origin and `http://`, another port, a path, credentials and `null` are not. A request with no `Origin` is refused, because a browser sends one with every `POST` and every upgrade. The sign-in and sign-out routes are checked like any other. The refusal is `403 forbidden`.
- **Sign-out.** `DELETE /v1/session` (and the sign-out button of the home page) deletes the session and clears the cookie.
- **The daemon routes** are outside all of this: they authenticate with the Bearer credential alone ([worker-protocol.md](./worker-protocol.md#common-rules)).
- **What is never logged:** the owner token, a session token, a credential, a join token, a request header, a query string or a body. The log line of a request holds its route pattern, its status and its duration; the sign-in lines hold the owner's login.
- **Pages.** The pages of the console itself (the sign-in page and the home page) are served with `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; font-src 'self'; manifest-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'` (the images and fonts are the brand's mark, wordmark and Inter, from `/ui/brand/`), and every answer carries `Cache-Control: no-store`, `X-Content-Type-Options: nosniff` and `Referrer-Policy: same-origin`. No referrer leaves the console either way; the policy is not `no-referrer` because under it a browser sends `Origin: null` with the `POST` of a form, which the Origin check refuses, so the sign-in and sign-out forms could not work. The web UI's pages have a policy of their own ([console-api.md](./console-api.md#web-ui)): scripts and styles from the console only and no inline script, and for the terminal page alone inline styles, which xterm.js needs. The UI's manifest, icons and service worker need the owner's session like every other file; the service worker keeps only the UI's static files and never the API, the event streams, the attachments or a page.

Sign-in concurrency tests control completion of the delay and observe all admitted waits before checking the waiting limit and a valid sign-in. They do not infer readiness or correctness from elapsed wall time.

### Deferred options

The owner decided on December 13, 2026 to keep the console tailnet-only through `tailscale serve`. Two alternatives were considered and deferred:

- **A custom domain** (for example `console.example.com`). Serve can't do this, because it only gets certificates for `*.ts.net` names. It would need Caddy on the console machine bound to the tailnet IP, a Let's Encrypt certificate through a Cloudflare DNS-01 challenge, and caller identity from the tailscaled WhoIs local API instead of the `Tailscale-User-Login` header.
- **Cloudflare Tunnel plus Access**, rejected for now for four reasons:
  - It gives a public hostname to a service that is equivalent to a shell.
  - TLS ends at Cloudflare, so Cloudflare would see terminal traffic in plaintext.
  - `atcd` needs the tailnet anyway.
  - Long-lived WebSockets get dropped.

  A possible later hybrid puts the UI behind Cloudflare Access as well, with the console verifying the `Cf-Access-Jwt-Assertion` JWT, while `atcd` stays on the tailnet.

## Daemon credentials

Each machine's `atcd` holds its own credential:

- The owner creates a join string in the console for one machine. It holds the console URL and a one-time token that expires after 1 hour.
- `atcd join <join-string>` exchanges it for a long-lived credential, stored in `~/.local/state/atcd/credential` with mode 0600.
- The console stores only a hash of each credential. The owner revokes a machine from the console. Its daemon is disconnected and every later request fails.
- A credential is bound to a machine ID. A daemon can't report sessions for, or receive work for, another machine.

## Local socket

`atcd` serves `atc` and `atc mcp` on `~/.local/state/atcd/atcd.sock`, mode 0600 in a 0700 directory. Its routes are `GET /v1/status`, `GET /v1/whoami`, `POST /v1/send` (which takes the files to attach by path, [Attachments](#attachments)), `GET /v1/sessions`, `GET` and `POST /v1/waiting` (the messages that wait for the calling session, [messaging.md](./messaging.md#waiting-messages)), the coordinator routes `GET /v1/hosts`, `POST /v1/launch`, `POST /v1/relaunch`, `POST /v1/stop`, `POST /v1/command`, `POST /v1/screen`, `POST /v1/answer`, `GET /v1/project` and `POST /v1/switch` ([worker-protocol.md](./worker-protocol.md#coordination)), the read-only `GET /v1/schedules[/{schedule}]` ([schedules.md](./schedules.md#reading-from-a-shell-or-an-agent)), and the owner requests' `POST /v1/requests` and `POST /v1/requests/{request_id}/answer`, `/escalate` and `/cancel` ([owner-requests.md](./owner-requests.md#tools-and-commands)), which the console refuses for the owner at a terminal: requests are asked by sessions and answered by the owner in the browser. Status, whoami, sessions and hosts act as no one, and waiting answers only a session about itself; the others act as the caller, and are refused for a caller that is neither a session nor the owner at a terminal. The console decides what that caller may do: a coordinator launches and stops only in its own project, and relaunches only the workers it launched, and only the owner flips a kill switch, and through the socket only toward stopping: pause, stop workers, hands-off on. No socket route changes a schedule: that takes the owner's browser session. Only processes of the user `atcd` runs as can connect. `atcd` identifies the calling process from the socket's peer credentials, so an agent can't claim to be another session ([messaging](./messaging.md#sending)).

The checks, in the order `atcd` makes them:

1. **The files.** `atcd` refuses to bind in a directory that other users can enter (it makes the state directory 0700 first), removes only a stale socket of its own, and never a file that is no socket.
2. **The peer's user.** At accept, `atcd` reads the peer credentials (`LOCAL_PEERPID` and `LOCAL_PEERCRED` on macOS, `SO_PEERCRED` on Linux) and closes at once, before reading a byte, a connection whose user ID is not its own or whose credentials cannot be read.
3. **The caller.** For each request, `atcd` walks up the process tree from the peer (at most 64 ancestors) and looks for the first process that session discovery reports as a session: the same PID, and a start time within 2 seconds of the row's, so that a process that reuses a session's PID is not taken for it. A caller that descends from a session is that session, whatever it asks to be. A caller with no such ancestor is the owner only when it has a controlling terminal (an interactive shell, whether local or over `ssh -t`), and is refused otherwise, as is a `ssh host atc send ...` with no terminal. A session that the console has not given a lane yet is a session with no lane, never the owner.

These rules are an identity for messages, not a boundary against a hostile agent, which the [trust model](#trust-model) rules out: an agent that starts a process outside its own tree and gives it a terminal (a new tmux server, say) can speak as the owner, as it could do anything else the owner can.

A Unix socket path is at most 103 bytes on macOS, so `atcd` refuses a state directory that makes a longer one.

## Machine terminals

The owner opens shells on enrolled machines from the console ([terminal.md](./terminal.md#machine-terminals)). This grants no power the console did not have: it already launches Claude Code with `bypassPermissions` and Codex with `--dangerously-bypass-approvals-and-sandbox`, with any prompt and in any directory, as the owner's user, so whoever holds an owner session can already run any command on any machine. A terminal removes the detour through an agent. The rules that keep it the owner's:

- **Owner routes only.** Opening, attaching, typing into, reading and closing a terminal are owner routes, with the identity, the session cookie, and the Origin check on every `POST` and on the WebSocket upgrade (and the Host check in local mode). No route of a daemon, no `atc` command and no MCP tool names a terminal, so a coordinator's `atc_command`, `atc_screen` and `atc_answer`, which take lanes only, cannot reach one, and no message is ever delivered to one.
- **Audit.** Opening and closing are events with the owner as actor. Keystrokes and output are not recorded, as for attaching to a session ([Secrets in data](#secrets-in-data)).
- **Bounded.** At most 4 terminals per machine; one no browser has attached for 24 hours is closed.
- **Local mode.** The console and the one `atcd` share the machine, so a terminal is a shell on it as the user the agents already run as; nothing an agent can reach creates an owner session ([proposal 0001](../proposals/0001-portable-deployments.md#threat-model)), so no agent opens one.
- **`atc` inside a terminal** acts as the owner at a shell, as over SSH: the [local socket](#local-socket)'s rules, unchanged.

## Provider credentials

Claude Code and Codex logins stay on each machine. The console never reads, copies, or receives `~/.claude` credentials, `~/.codex/auth.json`, or the Keychain. Discovery reads session metadata, never credential files. It skips the `.key` files in `~/.claude/sessions/`.

## Secrets in data

No secrets go into messages, logs, events, or metrics:

- Message bodies, prompts, and terminal output never enter telemetry. Prompt logging in both CLIs stays off, and the `atcd` receiver redacts what remains before anything leaves the machine ([metrics](./metrics.md#redaction)).
- Terminal output passes through the console only while a viewer is attached and isn't stored.
- Message bodies are stored in the console's database, because agents need history. Their files are not: they live 7 days in the console's data directory ([Attachments](#attachments)), and the console does not redact them. Agent instructions forbid putting secrets in messages, and the console redacts strings that match common token formats before storing a body. It replaces each match with `[redacted:<kind>]`, and tells the sender that it did. The formats are the keys and tokens of Anthropic (`sk-ant-…`), OpenAI (`sk-…`), GitHub (`ghp_…` and its kin, `github_pat_…`), GitLab (`glpat-…`), Slack (`xox…`), AWS access keys (`AKIA…`), Google API keys (`AIza…`) and Stripe (`sk_live_…`); JSON web tokens; PEM private key blocks; this console's join strings and 64-character hexadecimal secrets (the owner token); a Bearer header's token; and the value of an assignment whose name holds `key`, `secret`, `token`, `password`, `credential` or `private_key` (12 characters or more, and not only digits). A machine credential has no shape of its own (43 base64url characters look like a long word), so only its use in a join string or a Bearer header is caught. The telemetry of messages (events, logs, metrics) never holds a body: `message.changed` leaves out `body` and `reply`, and `atcd` never logs one.
- Configuration secrets are `ATC_TOWER_DATABASE_URL` and `ATC_TOWER_OWNER_TOKEN_HASH`, in the console's environment file (mode 0600), which `atc-tower setup` or the owner's own configuration management writes. No runtime setting is a secret, and `GET /v1/settings` shows no bootstrap secret.

## Attachments

The files of messages ([messaging.md](./messaging.md#attachments)) carry what a person or an agent chose to send, so the rules for bodies hold for them, and these besides:

- **What `atcd` never sends.** `atcd` resolves a path that `atc send --attach`, `atc_send` or `atc_ask`'s `files` names (symbolic links included) and refuses it, before anything leaves the machine, by one check ([messaging.md](./messaging.md#attachment-paths)): when it or its target is inside a directory a launch's `add_dirs` may never name (`~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.kube`, `~/.docker`, `~/.claude`, `~/.codex`, `~/.config`, `~/.local/state/atcd` but the files of messages it delivered, for a send, `~/.local/share/atc-tower`, `~/.local/share/keyrings`, `~/Library/Keychains`), or has a secret-looking name (`.env` and `.env.*`, `*.key`, `*.pem`, `auth.json`, which covers `~/.codex/auth.json`, `.credentials.json`, Claude Code's credentials on Linux, and `id_*`). It opens the real path without following a link and checks that the file it opened is the one it checked. It sends only a regular file the caller can read, of 1 byte to 10 MiB, whose content sniffs as an allowed type. A refusal is `forbidden` for a credential and `invalid` or `too_large` otherwise, and names the file and why. These are rules against a mistake, not a boundary against an agent, which the [trust model](#trust-model) rules out.
- **The console trusts no type a client names.** It sniffs every file's first 512 bytes and keeps the image, plain text, markdown, HTML and PDF types only; a name ending in `.md` or `.html` refines only a sniffed `text/plain`, so a page or a script never gets in as an image. It keeps a file name as a plain name and never uses it as a path: a file's path is its ID.
- **Storage.** The bytes live in the console's data directory, `$ATC_TOWER_DATA_DIR/attachments/<id>` (mode 0600, the directory 0700), and on the recipient's machine in `~/.local/state/atcd/attachments/<message id>/<file name>`, or `~/.local/state/atcd/uploads/<delivery id>/<file name>` for the owner's file delivery from the terminal page ([terminal.md](./terminal.md#files-from-the-browser)) (0600, the directories 0700). Neither is in the database, in an event or in a log. The console deletes a file 7 days after its upload and `atcd` its copy 7 days after the fetch.
- **Who reads a file.** The owner, through the owner's routes. A machine reads only the files of messages to its own sessions and of file deliveries to its own sessions and terminals (`404` for any other), checks each against the SHA-256 the message names, and delivers no message whose files it could not fetch. A send attaches only uploads of its own sender, and only the owner makes a file delivery: it types into a pane, so it takes the control of an attach, with the confirmation of an observed session, and no daemon route, `atc` command or MCP tool makes one. `atcd` types the paths literally (`send-keys -l`) and never presses Enter. Its events carry the count and size of the files, never a name, path or content.
- **Serving.** The console serves a file with its sniffed type, `X-Content-Type-Options: nosniff`, `Content-Disposition: inline` for an image and `attachment` for anything else, and `Content-Security-Policy: default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; sandbox; frame-ancestors 'none'`, so a file opened in a tab runs nothing. The one exception is an HTML artifact, which the UI runs, and only through `GET /v1/attachments/{id}/artifact`: under `Content-Security-Policy: sandbox allow-scripts` without `allow-same-origin`, in an `<iframe sandbox="allow-scripts">`, with no fetch, connection, form or frame allowed, so it runs with an opaque origin and cannot read the owner's cookie or storage, reach the API or move the console's page ([messaging.md](./messaging.md#html-artifacts)); a browser test proves it ([console-api.md](./console-api.md#tests-of-the-ui)). The bytes of an ID never change, so the browser may keep them for a day (`Cache-Control: private, max-age=86400, immutable`) rather than load every photo of the inbox again at each refresh; that is the one answer of the console that is not `no-store`.

## The file browser

The owner's Files view (release F2, [files.md](./files.md#security)) reads, never writes, and only inside a project's roots: `atcd` takes the root from its own registry, never a directory from the console, resolves every link, keeps the real path inside the root, and applies the check of attachment paths above to the given and the real path, so `.env` files, keys, `~/.codex/auth.json` and `~/.claude/sessions/*.key` are refused by name and by place. Files open with `O_NOFOLLOW` and an inode check, at most 10 MiB, and HTML runs only in the artifact sandbox. Only the owner's browser reaches it: no `atc` command, MCP tool or machine route, so no agent gains another machine's files. Nothing is stored or logged per read.

## Local telemetry receiver

Each `atcd` accepts OpenTelemetry from the CLIs on its machine, and the listener is part of the attack surface. These rules limit it:

- The receiver binds `127.0.0.1:7319` only, never another interface, and serves only `POST /v1/metrics` and `POST /v1/logs`.
- It has no credential, because every process that can reach loopback already runs as the owner's user, and such a process can already write to the machine's local socket and files. The trust model above accepts this.
- It limits bodies to 4 MiB and keeps only the numbers and labels that rollups need. Rollups carry no text from the CLIs, so a process that posts forged telemetry can only distort charts.
- Redaction drops prompt and response text, tool arguments and outputs, emails, and account IDs on receipt, before aggregation and before any forwarding ([metrics](./metrics.md#redaction)).
- Forwarding to an external collector is off by default. When the owner sets it, `atcd` sends only redacted records, labeled only when `ATCD_OTLP_FORWARD_LABELS=1` is also set.
- The console exposes no OTLP endpoint. The only telemetry path to the console is the authenticated event upload.

## Guardrails for agents

These guardrails replace account isolation:

| Guardrail | Enforced by |
|---|---|
| Workers use worktrees and branches, open pull requests, never push to `main` | Coordinator brief and project instructions; GitHub branch protection where it exists |
| Peer messages are requests, not owner instructions | Message wrapping and agent instructions ([messaging](./messaging.md#what-the-recipient-sees)) |
| No changes to limits, credentials, or infrastructure by agents | Coordinator brief; the console API refuses limit changes from daemon credentials |
| Spending caps | Subscription ceiling, concurrency, and launch-rate limits ([coordinators](./coordinators.md#limits)) |
| Message loops | Rate guards ([messaging](./messaging.md#guards)) |
| A coordinator types into a worker's pane (`atc_command`, `atc_answer`), and `atc_answer` can answer a permission prompt | Only the managed workers that coordinators launched for the caller's own project, never the coordinator itself, an observed session, the owner's or another project's; refused at `manual`, while paused and under hands-off; a command queued with `when_idle` is held by the same three and expires within 24 hours at most; `atc_answer` only while the worker waits on input; the event keeps the key and the size of the text, never the text ([coordinators](./coordinators.md#how-the-console-applies-this)) |
| No way around the permission mode from a launch | A launch carries no free-form CLI argument: only the typed `add_dirs` (scoped to the project's checkouts and worktrees for a coordinator, and never `/`, the home directory or a place that holds credentials) and an allowlist of Codex settings that touch no sandbox, approval, permission, provider, MCP, shell or environment ([terminal](./terminal.md#launch-options)) |
| Resuming a conversation | A coordinator resumes only the workers it launched itself (`atc_relaunch`), under its autonomy level, the switches and every limit; the owner at a shell cannot relaunch through `atc`; continuing an observed session (Resume here) is an owner route of the browser only, so an agent that passes for the owner at the local socket cannot take over a conversation the owner had by hand; and no two processes resume one conversation, which the console and `atcd` both check ([terminal](./terminal.md#resuming-a-conversation)) |
| Asking the owner | Only a session with a lane asks (`atc_ask`), at most 3 open and 10 an hour per lane; a coordinator answers or escalates only the requests of its own workers; the owner answers only in the browser, never through `atc`; the detail is rendered as markdown built from text nodes, with links to `https:` and `http:` only; files pass the attachment path check and are snapshots ([owner-requests](./owner-requests.md)) |
| Running what an agent built | An HTML attachment runs only in a sandbox with an opaque origin, no network and no forms, by header and by frame ([messaging](./messaging.md#html-artifacts)) |
| Launching on a machine that cannot carry it (no capacity, memory, the worker cap) | The machine's safeties; only the owner's browser launches over them, after a dialog names each one, and `atc`, `atc_launch`, approvals, schedules and the console's own restarts never can, because an agent can reach those or the owner is not there to choose ([terminal](./terminal.md#owner-override)) |
| Project roles (release A7) | Roles are defined, edited, deleted, started, adopted and released only through the owner's browser routes; a coordinator launches only on-demand roles with `coordinator_may_start`, within the limits and approvals, and acts only on the role sessions it launched; a role session launches nothing; a message never starts a session; only a folder's manager role writes a managed `write` folder ([roles](./roles.md#who-may-do-what)) |
| Project folders (release A6) | A folder path is never a place `add_dirs` refuses nor inside the worktree root, checked on save and by `atcd` after resolving links; the console never clones or pulls one; Codex gets `--add-dir` only for a folder the session may write, writable roots of its own config narrowed off its read folders, and a read-only sandbox in one it may not, while Claude Code is told in its brief or prompt; at most one project writes a directory on a machine, nested paths included; Check reads `.git` as files, runs no `git`, and drops the credentials of a remote URL; folders change only through the owner's browser routes ([folders](./folders.md)) |
| Stopping everything | Kill switches ([coordinators](./coordinators.md#kill-switches)) |
| Reading the project's tracker (release A5) | `atcd` reads Beads and task files on the tracker machine only while the owner looks: `bd --readonly` with fixed argument vectors, no shell and no write; task files only below the checkout, through the attachment path check, `O_NOFOLLOW` and the inode check, within file and byte limits. The console stores no item and no tracker credential. Tracker settings and Test connection are browser routes; `atc_progress` changes only the caller's own session's report, and never the tracker ([work](./work.md#security)) |
| Work that starts by itself at set times | Schedules change only through the owner's browser routes, which need the owner token's session; `atc schedule`, `atc_schedules`, `atcd`'s socket and the daemon routes only read them, and without their prompts. So an agent that passes for the owner at the local socket cannot leave work behind that runs as the owner. A scheduled run obeys hands-off, a project's pause and its limits ([schedules](./schedules.md#gates)) |

## Audit

Every owner action, launch, stop, message, approval, limit refusal, and kill switch is an event in the append-only `events` table ([data model](./data-model.md)). Events keep their actor: the owner, a coordinator lane, a worker lane, or a daemon.

## Notification credentials

Recoverable notification secrets are the exception to digest-only authentication storage: AES-256-GCM ciphertext in the database, fresh nonces, and record/provider/key-version associated data. Versioned 32-byte keys live in `notification-keys.json` (0600) inside the 0700 console data directory, separately backed up. Never derive keys from owner credentials. Missing, corrupt, or insecure key files fail closed; never replace a lost key when encrypted records exist. Rotation and restoration follow [deployment.md](./deployment.md#notification-master-key). Same-OS-user access can read both key and database and remains outside this protection. Only owner browser routes manage destinations; no secret is revealed after saving. Outbound validation, explicit private-host permission, metadata refusal, and sanitized errors follow [notifications.md](./notifications.md#storage-and-outbound-security).

## Open questions

- Whether to require a second factor (a passkey) for the owner login in addition to the tailnet identity.

## Subscription fingerprints

Subscription detection uses HMAC-SHA-256 with an independent random 32-byte per-console secret, generated by the operating system CSPRNG and persisted with the protected console database. Authenticated desired state distributes it to enrolled daemons; it never appears in logs, events, browser APIs, agent tools, or telemetry forwarding. Daemons keep the secret in memory and never persist raw account metadata. The exact domain-separated input and metadata allowlist are in [metrics.md](./metrics.md#subscription-detection-and-assignment). Different consoles produce unrelated digests. Provider separation prevents cross-provider matches. Plans are allowlisted lowercase identifiers, never arbitrary provider strings. Missing or malformed metadata produces no key, never an unkeyed hash or a shared unknown identity. Secret loss requires restoring the console backup; silently replacing an existing secret is forbidden. The receiver continues deleting every identity attribute before aggregation and forwarding. Manual subscription changes require the owner browser and origin checks. Same-user access to the console database or an enrolled daemon remains within the trust model.
