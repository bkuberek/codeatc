<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/banner-light.svg">
    <img alt="CodeATC: air traffic control for coding agents. A radar scope shows a Claude Code session working and a Codex session holding." src="docs/assets/banner-light.svg" width="100%">
  </picture>
</h1>

<p align="center">
  <a href="https://github.com/bkuberek/codeatc/actions/workflows/ci.yml?query=branch%3Amain"><img alt="CI status on main" src="https://img.shields.io/github/actions/workflow/status/bkuberek/codeatc/ci.yml?branch=main&label=CI&logo=githubactions&logoColor=white&labelColor=1A2640"></a>
  <a href="https://github.com/bkuberek/codeatc/releases"><img alt="Latest release" src="https://img.shields.io/github/v/release/bkuberek/codeatc?sort=semver&display_name=tag&color=4DE3C1&labelColor=1A2640"></a>
  <a href="LICENSE"><img alt="Licence: Apache-2.0" src="https://img.shields.io/github/license/bkuberek/codeatc?color=8D9BB8&labelColor=1A2640"></a>
  <a href="go.mod"><img alt="Go version from go.mod" src="https://img.shields.io/github/go-mod/go-version/bkuberek/codeatc?logo=go&logoColor=white&color=7AA2FF&labelColor=1A2640"></a>
  <a href="#install"><img alt="Homebrew: brew install bkuberek/tap/codeatc" src="https://img.shields.io/badge/brew-bkuberek%2Ftap%2Fcodeatc-FFB547?logo=homebrew&logoColor=white&labelColor=1A2640"></a>
  <a href="https://codeatc.com"><img alt="Website: codeatc.com" src="https://img.shields.io/badge/website-codeatc.com-4DE3C1?labelColor=1A2640"></a>
</p>

<p align="center"><strong>See, launch and steer every Claude Code and Codex session on all your machines, from one web page.</strong></p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/demo-sessions-dark.webp">
    <img alt="The console's Sessions page: sessions on several machines, each with its state, project, provider and context use." src="docs/assets/demo-sessions-light.webp" width="720">
  </picture>
  <br>
  <sub>The Sessions page, from <code>atc-tower demo</code>.</sub>
</p>

CodeATC is air traffic control for AI coding agents. It watches and runs Claude Code and Codex CLI sessions in tmux, on one machine or across several, from one web page that also works on a phone.

With CodeATC you can:

- see every Claude Code and Codex session on every enrolled machine, including sessions you started by hand, with its state (working, waiting for input, idle), project, branch, tokens and estimated cost;
- launch a session on any enrolled machine, in a checkout or a new Git worktree, and attach to its terminal from the browser;
- let sessions message each other by name, role or project, across machines and providers, and wake an idle recipient;
- give a project a coordinator agent that launches and instructs workers, at an autonomy level and within limits you set, with kill switches to stop it;
- watch token use and both providers' subscription windows per session, project and machine.

The [product requirements](docs/PRD.md) list everything CodeATC does and does not do.

## How it works

CodeATC has three binaries:

| Binary | Role |
|---|---|
| `atc-tower` | The console: the web UI and API, the registry of machines, sessions, projects and messages, and the coordinator limits |
| `atcd` | The machine daemon, one per machine: it discovers sessions, launches and attaches to them in tmux, delivers messages, and receives the agents' telemetry on loopback |
| `atc` | The CLI for you and your agents; `atc mcp` serves the same operations as MCP tools |

Each `atcd` connects out to the console, so the console never needs SSH access to a machine. The console listens on loopback only.

A project can show GitHub Issues or Projects v2 in its Work view. Its tracker machine reads GitHub once a minute while someone looks, using its logged-in `gh` or a private read-only credential file. The console stores no token and calls no GitHub API. See [GitHub tracking](docs/specs/work.md#github) for setup.

## Modes

| Mode | What runs | How you reach the console | Guide |
|---|---|---|---|
| Local | `atc-tower` and one `atcd` on one machine | The browser on that machine, with the owner token | [local.md](docs/deployments/local.md) |
| Fleet | One `atc-tower`, and an `atcd` on each machine | Your devices over a Tailscale network, through `tailscale serve`, with the owner token | [fleet-tailscale.md](docs/deployments/fleet-tailscale.md) |

Both modes keep the console's data in a SQLite file by default, with no database server to run. Postgres is supported too; the suite runs on version 16.

Local mode is for a machine with one user account: every account on a machine can reach loopback.

## Requirements

- macOS or Linux. Windows is not supported.
- tmux.
- Claude Code (`claude`), Codex (`codex`), or both, signed in with your own account.
- On Linux, a systemd user session. To keep the services running after you log out, turn on lingering with `loginctl enable-linger`.

No environment variable is required. Setup writes the owner token's digest, the one setting the console cannot do without, and every other setting has a default. The console's time zone, which sets where a day of usage starts and when schedules fire, is the machine's zone unless you pass `--time-zone`; [local.md, "Time zone"](docs/deployments/local.md#time-zone) says how to see and change it.

## Install

Install the three binaries into one directory on your `PATH`. Use one of these methods:

- **Homebrew** (macOS and Linux):

  ```bash
  brew trust bkuberek/tap
  brew install bkuberek/tap/codeatc
  ```

  Homebrew installs from a third-party tap only after you trust it, so run `brew trust bkuberek/tap` once first. This installs `atc-tower`, `atcd` and `atc`, plus the `lab` link to `atc`. Upgrade with `brew upgrade codeatc`.

- **Install script** (macOS and Linux), into `~/.local/bin`, without `sudo`, after it checks the archive's checksum:

  ```bash
  curl -fsSL https://codeatc.com/install.sh | sh
  ```

  `sh -s -- --version <v> --prefix <dir> --dry-run` picks a release and a directory, and shows what it would do.

- **Release archive.** Each release on the [releases page](https://github.com/bkuberek/codeatc/releases) has a `codeatc_<version>_<os>_<arch>.tar.gz` archive for `darwin` and `linux`, on `amd64` and `arm64`, and a `checksums.txt`. Check the archive against `checksums.txt`, then unpack `atc-tower`, `atcd` and `atc` into a directory on your `PATH`.
- **`go install`.** With Go 1.26.12 or later:

  ```bash
  go install github.com/bkuberek/codeatc/cmd/atc-tower@latest
  go install github.com/bkuberek/codeatc/cmd/atcd@latest
  go install github.com/bkuberek/codeatc/cmd/atc@latest
  ```

  Binaries built this way report their version as `dev`.

- **From source.** Clone the repository and run `make build`. The binaries are in `bin/`.

## Quick start: local mode

Run setup once, as yourself, not as root:

```bash
atc-tower setup local
```

Setup checks for tmux and the agent CLIs, creates the SQLite database, installs and starts `atc-tower` and `atcd` as user services (systemd on Linux, launchd on macOS), and enrolls this machine. It prints the owner token once, and the address to sign in at:

```text
Sign in at http://codeatc.localhost:8741
```

1. Copy the owner token into your password manager. Setup stores only its SHA-256 digest and cannot show it again; `atc-tower setup local --new-token` makes a new one.
2. Open `http://codeatc.localhost:8741` and paste the token. If your browser cannot open that name, add `127.0.0.1 codeatc.localhost` to `/etc/hosts`.
3. Your machine appears on the Machines page within a few seconds, with the agent sessions it finds.

Running setup again repairs an install and changes nothing that works. To remove the services, run `atc-tower teardown`; add `--purge` to remove the data too. Your tmux sessions keep running either way.

[docs/deployments/local.md](docs/deployments/local.md) covers every flag, the files setup writes, logs, backups and restore.

## Agent support

CodeATC reads files that Claude Code and Codex do not document: the session registry, transcripts, rollouts, and Claude Code's messaging socket. Any release of either CLI can change them.

These versions are tested: the test fixtures were captured from them ([session-discovery.md, "Test fixtures"](docs/specs/session-discovery.md#test-fixtures)).

| Tool | macOS | Linux |
|---|---|---|
| Claude Code | 2.1.332, 2.1.353 | 2.1.346, 2.1.353 |
| Codex | 0.177.3, 0.180.0 | 0.172.0, 0.180.0 |
| tmux | 3.8 | 3.6 |

The tmux versions are those the terminal behavior was checked on.

- **Untested versions** work on a best-effort basis. The machine carries the `untested_version` warning, and records that discovery could not parse are counted in the console's fleet view.
- **A new version** gets support through new fixtures. [CONTRIBUTING.md](CONTRIBUTING.md#fixtures-for-a-new-agent-version) describes how to capture and submit them.

## Renamed from Lab Console

CodeATC was called Lab Console before v0.3.0. An existing install upgrades in place, with no variable to set first: the console keeps the time zone its days were counted in (`America/New_York`) and takes its address from each request. Until v1.0.0 the old names keep working (the `lab` command, as a link to `atc`; the `LAB_CONSOLE_*`, `LABD_*` and `LAB_*` variables, with a warning; the `lab_*` MCP tools; the old directories, tmux socket and services), so no agent session restarts. v1.0.0 removes them. [deployment.md, "Renamed from Lab Console"](docs/specs/deployment.md#renamed-from-lab-console) lists every name.

## Documentation

- [docs/README.md](docs/README.md): a map of the documentation.
- [Product requirements](docs/PRD.md) and [specifications](docs/specs/README.md), which are the source of truth for behavior.
- [Plan](docs/plan.md): phases, release checks and risks.

## Contributing and security

Read [CONTRIBUTING.md](CONTRIBUTING.md) before you open a pull request. Report vulnerabilities as [SECURITY.md](SECURITY.md) describes, not in public issues.

## License

CodeATC is licensed under the [Apache License, Version 2.0](LICENSE). See [NOTICE](NOTICE) for attributions.
