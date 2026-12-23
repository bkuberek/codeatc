# Security policy

## Reporting a vulnerability

Report a vulnerability privately, through GitHub's private vulnerability reporting: open the repository's **Security** tab and choose **Report a vulnerability**, or go to <https://github.com/bkuberek/codeatc/security/advisories/new>.

Do not open a public issue, pull request or discussion for a vulnerability.

Include what you can of the following:

- the version (`atc --version`, `atcd --version`, `atc-tower --version`) and the operating system;
- the mode (local or fleet) and the access provider (`local` or `tailscale`);
- what an attacker needs (a browser on another site, an agent session on the machine, another OS account, a position on the network) and what they gain;
- the steps to reproduce it.

Remove secrets from anything you send: owner tokens, session cookies, machine credentials, join strings, and provider credentials.

## Supported versions

Security fixes go into the latest minor release line only. An older line gets no fixes: upgrade to the latest release.

## Threat model in brief

CodeATC gives whoever controls it shell-level power over every enrolled machine, because it launches agents that run as the owner's user with the owner's tools and keys. The full model is in [security.md](docs/specs/security.md), and the reasoning behind it in [proposal 0001, "Threat model"](docs/proposals/0001-portable-deployments.md#threat-model). In brief:

- **One trusted person.** CodeATC trusts the owner and the machines the owner enrolls. Agents run as the owner's user, so account boundaries do not contain a misbehaving agent; rules, limits, review and kill switches do.
- **The console listens on loopback only** and is never exposed to the internet. Under the `tailscale` access provider, the tailnet decides which devices reach it, `tailscale serve` vouches for the login, and the owner token proves it is the owner. Under the `local` provider, the owner token is the only credential, and every request must carry the console's own host name, which stops DNS rebinding.
- **Agents are not the owner.** In local mode, agents share the console's loopback, and a session tricked by what it read can send requests to the console. Nothing an agent can call (`atc`, the MCP tools, `atcd`'s local socket, the daemon routes) creates an owner session or reveals the owner token. Settings, schedules, answers to owner requests, machine terminals, the file browser and lifting a kill switch need the owner's browser session.
- **Daemons have their own credentials.** Each machine's `atcd` holds a credential that reports and relays only for its own machine, and the owner can revoke it from the console.
- **Secrets are not stored in the clear.** The owner token is printed once by setup, and only its SHA-256 digest is stored. Provider logins never leave their machine. Message bodies are scanned for common token formats before they are stored, and telemetry carries no prompt or response text.
- **Local mode is for a machine with one user.** Every account on a machine can reach loopback.

### Out of scope

These follow from the model above and are not vulnerabilities in themselves:

- An agent, or any process of the owner's user, doing what the owner's user can do on its machine: reading the owner's files, including the browser's cookie store, or starting a process that passes for the owner at `atcd`'s local socket.
- Another OS account on a machine that runs local mode reaching the console's sign-in page.
- Anything that requires the owner token, a machine credential, or control of the owner's tailnet.

A way around one of the boundaries in the threat model is in scope: for example, an agent obtaining an owner session, a daemon acting for another machine, or a request from another web site changing state in the console.
