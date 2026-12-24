---
status: landed
---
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
- **The recorder uses `playwright-core` with the cached Chromium headless shell** (`executablePath`), pinned in `scripts/demo-record/package-lock.json`; its `node_modules` stays out of git. Clips are recorded per scene in a fresh browser context with the owner's session, trimmed to the scene by `ffmpeg`, and written as H.264 MP4 and VP9 WebM; stills as WebP. The layout and `index.json` follow the website's media contract (`docs/media.md` of the website repository), and the media go into the website's working tree, never into this repository.
- **The story restarts on demand** (`POST /story/restart` on the director's socket) and starts its next run at once, so the coordinator clip starts at the run's first step every time.
- **History through the rollup.** The demo writes minute rows an hour apart for 30 days and runs the console's own daily rollup, so the daily tables and every chart agree with what the console would compute.

## Tests

`go test ./internal/demo/... ./internal/daemon/` (the scenario, the trackers, the actors, the refusals, and a full start and stop of the demo against real tmux in a temporary directory); `golangci-lint run ./...`; `make hygiene` with the private denylist. The recorder ran for real: 12 clips (10 at 1440x900, 2 at 390x844, 12 to 30 seconds, under 1.5 MB each) and 42 screenshots, each frame checked by eye.

## Not done

- Sessions show paths under the temporary directory (`/tmp/atc-demo-record/orion/src/harbor-api`): making `/home/<user>` paths would need privileges.
- The stats panels' launch failures and approvals by state fill only as the story runs; the demo writes no past sessions.
