# D3 Demo mode

Branch `feat/demo`. Specs: demo.md (new), terminal.md ("tmux sockets"), metrics.md ("Resource ring"), deployment.md ("The other commands").

## Scope

`atc-tower demo`: a real console on a throwaway SQLite file and a loopback port, six invented machines each running a real `atcd` in the demo's process, an invented scenario of five projects and about twenty-five sessions, fake agents in real tmux panes that act out a looping story, and 30 days of history. `scripts/demo-record`, which drives the demo with Playwright and writes the website's screenshots, clips, posters and index outside the repository.

## Decisions

- **A subcommand of `atc-tower`.** The demo runs a console, and its machines run in the same process, so one command starts everything with no service to install.
- **Real `atcd`s, scripted discovery.** Each invented machine is a real `atcd` (join, heartbeat, journal, desired state, terminal handler, delivery, Work and file relays) with two parts replaced: session discovery, by a source that reports the sessions its terminal handler launched in the states a director gives them, and the sampler, by invented load and memory. A simulated report feed would have shown the UI without exercising the code behind it.
- **Seams that only the demo sets:** `daemon.Config.Facts` and `daemon.JoinOptions.OS`/`Arch` (an invented host), `daemon.Prober.Names` (the actors stand for the provider CLIs), `terminal.Config.TmuxTmpDir` (the managed tmux server under the demo's directory) and `store.SeedResourceSample` (a day of resource history). Each defaults to what `atcd` and the console did before.
- **Actors are never named `claude` or `codex`.** A real `atcd` on the same host recognizes agents by those names; the actors are `atc-demo-claude` and `atc-demo-codex`, links to `atc-tower`.
- **Git stays local.** Every checkout's origin is a bare repository in the demo's directory, and the machines' env files allow only the file protocol, so no fetch, worktree or clone reaches a network.
- **History through the rollup.** The demo writes minute rows an hour apart for 30 days and runs the console's own daily rollup, so the daily tables and every chart agree with what the console would compute.

## Tests

`go test ./internal/demo/... ./internal/daemon/` (the scenario, the trackers, the refusals, and a full start and stop of the demo against real tmux in a temporary directory); `golangci-lint run ./...`; `make hygiene`.

## Not done

See the end of the branch's last commit for the recorder's results.
