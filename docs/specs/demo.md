# Demo

`atc-tower demo` runs a complete, synthetic CodeATC for a product demo: a real console with six invented machines, five projects and about twenty-five sessions of Claude Code and Codex that act out a scripted story. It is for screenshots, screen recordings and trying the web UI without enrolling a machine. It never touches the person's own console, `atcd`, tmux servers, agents or configuration, and it removes everything it wrote when it stops.

`scripts/demo-record` drives a running demo through a storyboard and writes the website's media ([Recorder](#recorder)).

## Command

```bash
atc-tower demo [--listen 127.0.0.1:18741] [--dir DIR] [--seed 1] [--zone UTC] [--keep] [--verbose]
```

| Flag | Default | Meaning |
|---|---|---|
| `--listen` | `127.0.0.1:18741` | The console's loopback address. The port is 18000 or above, so the demo never takes a console's port (8741 by default) |
| `--dir` | `atc-demo` in the temporary directory | The demo's directory. It must be new, empty, or a directory an earlier demo left (it holds the file `.atc-demo`), which the demo empties. A directory inside the home directory is refused unless it is under the temporary directory |
| `--seed` | `1` | The seed of the invented history. The same seed makes the same history |
| `--zone` | `UTC` | The console's `time_zone` setting |
| `--keep` | off | Leave the directory when the demo stops |
| `--verbose` | off | Log what the console, the machines and the director do |

When it is ready, the demo prints the console's address (`http://codeatc.localhost:18741`), the owner token and its directory, and writes the same as JSON to `demo.json` in its directory (mode `0600`), with the path of the director's socket and the time it started. The owner token is made for each run and opens only this console. Ctrl-C stops the demo: it stops every `atcd`, ends the tmux servers and with them every fake agent, closes the console, and removes the directory unless `--keep` was given.

The demo is a subcommand of `atc-tower` because it runs a console; its machines run in the same process, so a demo is one command with no service to install.

## How it runs

Everything is real but discovery, the machines' measures and the agents:

| Part | In the demo |
|---|---|
| Console | `atc-tower`'s console, in the demo's process, with every module of `atc-tower serve`, in local mode on a SQLite file in the demo's directory, with local access and the owner login `owner` |
| Machines | Six `atcd`s, one per invented machine, in the demo's process: each joins with a join token as `atcd join` does, and runs `daemon.Run` with its own state directory, local socket, journal, home directory and managed tmux server |
| Terminal, delivery, work, files | `atcd`'s own handlers: launches, stops and worktrees in real tmux, message delivery by typing into panes and by `codex queue`, the Work relay, the file browser |
| Discovery | A scripted source ([Discovery](#discovery)) |
| Measures | An invented sampler ([Machines](#machines)) |
| Agents | Actors ([Agent actors](#agent-actors)) in real tmux panes, directed by the demo's director ([Director](#director)) |

Real `atcd`s were chosen over a simulated report feed because the demo then exercises the code it shows: heartbeats, the journal and uploads, desired state, launches into tmux, the attach relay and the Pane view, delivery and admission, `atc_progress`, owner requests and their files, the Work relay and the file browser all run as they do on a real machine. Only what would read the host (its process table, the providers' files and its load) is replaced.

### Isolation

Before it starts anything, the demo points its own process at its directory, so that every default path of the console and of `atcd` lands there:

- `HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR`, `TMPDIR` and `TMUX_TMPDIR` name directories under it;
- every variable whose name starts with `ATC_`, `ATCD_`, `LAB_` or `LABD_`, and `TMUX`, `TMUX_PANE` and `CODEX_HOME`, is removed;
- `PATH` is the demo's `bin` directory, then the directories of `tmux` and `git`, then `/usr/bin` and `/bin`.

Each machine's managed tmux server is `<dir>/tmux/tmux-<uid>/atc-demo-<machine>`: `atcd`'s terminal handler takes a `TMUX_TMPDIR` of its own (`terminal.Config.TmuxTmpDir`), which only the demo sets ([terminal.md](./terminal.md#tmux-sockets)). Nothing in the demo talks to the person's tmux servers, `atcd`, console or ports.

Git never leaves the directory. Each repository's `origin` is a bare repository under `<dir>/remotes`, and a second remote, `upstream`, names the repository's URL and is never fetched, so every checkout reads `ready` on the project page's checkouts matrix; and every machine's `~/.config/atcd/env` sets `GIT_ALLOW_PROTOCOL=file`, `GIT_SSH_COMMAND=false` and no global or system Git configuration, so a fetch, a worktree or a clone that a launch makes reads only local files.

The fake agents are never named `claude` or `codex`, which session discovery recognizes ([session-discovery.md](./session-discovery.md#process-identification)): a real `atcd` on the same host does not take them for agents.

### Machines

| Machine | System | Cores | Memory | Worker cap |
|---|---|---|---|---|
| orion | Linux amd64, Ubuntu 24.04 | 16 | 64 GiB | 6 |
| vega | Linux arm64, Debian 13 | 12 | 32 GiB | 6 |
| lyra | macOS 15.5 arm64 | 24 | 128 GiB | 8 |
| atlas | Linux amd64, Fedora 43 | 32 | 128 GiB | 8 |
| nova | macOS 15.4.1 arm64 | 12 | 36 GiB | 5 |
| kepler | Linux amd64, Ubuntu 22.04 | 8 | 16 GiB | 2 |

orion holds the console and is the default coordinator machine. Every machine's atcd reports the console's own version, so no machine shows "update available" on the Machines page. A machine registers with its invented system and architecture (`daemon.JoinOptions.OS` and `Arch`), and its manifest names its invented host name, system and version (`daemon.Config.Facts`); both default to the host's and only the demo sets them. Each machine's home is `<dir>/<machine>`, its checkouts are under `~/src` and its folders under `~/notes`.

The sampler invents each machine's load, CPU use and memory from its usual share, a wave over the time of day, a quicker wave, and the number of its sessions that work, and its swap, pressures, disks and uptime from the table below. CPU use stays at or below 85% and memory in use at or below 84% on every machine, so no machine is busy for health and no memory level reads `warn`. Nothing of the host is measured.

| Machine | Swap used | Pressure, `some avg60` | Disks, free | Uptime at the start | [Health](./metrics.md#machine-health) |
|---|---|---|---|---|---|
| orion | 0.2 of 8 GiB | cpu 1 to 4%, memory under 0.5%, io 0.5 to 2% | Home, 58% | 41 days | `ok` |
| vega | 2.4 of 4 GiB | As orion's | Home, 58% | 17 days | `warning`: swap |
| lyra | 0.8 of 2 GiB | None (macOS); memory level `normal` | Home, 58% | 9 days | `ok` |
| atlas | 0.1 of 16 GiB | As orion's | Home, 58%; and `~/src`, 63% of 7,452 GiB, with the role `projects` | 63 days | `ok` |
| nova | 3 of 4 GiB | None (macOS); memory level `normal` | Home, 58% | 6 days | `ok` |
| kepler | 0.6 of 2 GiB | As orion's | Home, 4% (18.6 of 465 GiB) | 23 days | `critical`: disk |

vega's memory in use stays between 81% and 83%, so with its swap 60% used its health is a warning (swap counts on Linux while memory available is below 20%), and its 5.4 GiB or more available keep its capacity. nova's swap, three quarters used, shows and is not evaluated, as on any Mac. kepler's home disk is 96% full, which is critical, while its 18.6 GiB free keep it above `atcd`'s 10 GiB floor, so it still takes workers. A home volume holds the worktrees and the checkouts, so its roles are `home`, `worktrees` and `projects`; atlas keeps its checkouts on a disk of their own. Each machine's uptime grows from its row's days as the demo runs.

### Discovery

Each machine's discovery is a scripted `daemon.SessionSource` that is also the terminal handler's `Discovery`. It knows the sessions the machine's terminal handler launched (`NoteLaunch`), and reports each as a managed row on the machine's tmux server, with the pane's target, the project, title, model, branch and working directory, and the state its director gives it. Every half second it emits `session.updated` for a row that changed, and `session.ended` (`exited`) for a session whose process is gone. A working session's token counters grow at a provider's rate; the source emits `usage.minute` for each minute that closed and `usage.session` at most every 30 seconds while the counters change, so the Usage page and the stats panels move. Its snapshot is always complete. The nested helper fixture is an observed row in a separate pane of the same disposable tmux server.

### Agent actors

An actor is the fake agent of a session: one executable, a link to `atc-tower` itself, that plays the part its name says:

| Name | Plays |
|---|---|
| `atc-demo-claude` | Claude Code: answers `--version` and `auth status`, keeps a transcript under `~/.claude/projects` with a `user` record for each message it takes |
| `atc-demo-codex` | Codex: answers `--version` and `login status`, holds a thread-writer lock and a rollout under `~/.codex` as the terminal tests' fake CLI does, and `codex queue --thread --message` hands the message to the thread's actor, which records a `UserMessage` item |
| `atc-demo-bd` | `bd`: answers the Work reader's read-only `list`, `ready` and `show` queries from the checkout's `.beads/demo-issues.json` |
| `atc-demo-shell` | The shell of a machine terminal: a prompt with the invented machine's name |

The machines' probers find the actors for the provider CLIs (`daemon.Prober.Names`), the delivery finds `atc-demo-codex` for `codex`, and the Work reader finds `atc-demo-bd` for `bd`. A pane shows an invented interface: a banner, prompts, answers, tool calls with their output, diffs, a spinner while it works, and an input box while it is idle. What the pane shows and what the actor does come from the director, over the director's socket; what is typed into a pane, a message from `atcd` among it, goes back to the director. An actor calls `atcd`'s local socket from its own process, so `atcd` takes the call as the session's, as it takes `atc`'s.

### Director

The director runs every session's script. It learns a lane's part from the answer to its launch (or, for a launch it did not make, from the console's session view), starts the part's script once the session's row is in its machine's snapshot, and serves the actors on `<dir>/director.sock`:

| Route | Does |
|---|---|
| `POST /actor/next` | The actor's next steps; waits up to 20 seconds for some |
| `POST /actor/result` | What a call of `atcd`'s socket returned |
| `POST /actor/input` | What was typed into a pane |
| `POST /actor/queue` | A message `codex queue` delivered |
| `POST /story/restart` | Ends the story's run and starts the next at once |
| `GET /story` | The run's number, when it started, and its sessions |

### Scenario

Everything in the scenario is invented: the machines, the five projects (Harbor, Lumen, Tidewater, Quill and Meridian, each with a colour, repositories at `example/<name>`, and a tracker of Beads-shaped issues, task files (including a table ledger), or none), their folders and roles, the items, the prompts, and every line a pane shows.

On the Projects list ([console-api.md, "The Projects list"](./console-api.md#the-projects-list)) the story gives every kind of card: Lumen's launch approval waits for the owner (the amber chip, border and Needs you), Quill is paused with a held launch, Meridian is manual with no tracker, Harbor and Tidewater work under their coordinators, and the 30 days of usage give each card a week of spend by provider.

Harbor has three [streams](./work.md#streams), each a label scope with its paths and a worker cap: Payments (label `payments`, `services/api/payments/`, 2 workers), Orders (label `api`, `services/api/orders/`, 2) and Web (label `web`, `harbor-web/`, 1); and its [budget guard](./coordinators.md#budget-guard) is on with a daily cap of $500, above a day of the invented history, so the cap holds no launch. The project page's Overview shows both ([console-api.md, "The project page"](./console-api.md#web-ui)).

The demo makes them as the owner would: the projects, repositories, checkouts, folders, roles, worker caps and settings in the store before any session starts, the schedules through `POST /v1/schedules`, the coordinators through `POST /v1/projects/{project}/coordinator`, and the other sessions through `POST /v1/launches` with `override`. Then the sessions' scripts produce the rest through the product itself: messages and threads, `atc_progress` notes, an owner request with an HTML artifact that its coordinator escalates, a supervised coordinator's launch that waits for the owner's approval, a permission prompt that waits for input, and sessions that end.

### Live story

The Harbor coordinator plays a story in runs of about 150 seconds, with a pause of 20 seconds between runs:

1. It reads the ready work, checks the fleet and launches two workers in worktrees, both in the Orders stream: Claude Code on vega for `hb-118` and Codex on atlas for `hb-119`.
2. Each worker reads, edits and tests, reports with `atc_progress` and its steps (0 of 4 when it picks the item up, 2 of 4 with the change written, 3 of 4 with the pull request open), opens a pull request, and messages the coordinator.
3. The coordinator asks for a reviewer of the other provider (`role: reviewer`, `for_lane`), which reviews and messages its verdict.
4. The coordinator merges and closes the item.
5. At the end of the run every session of the run exits.

Meanwhile the Lumen coordinator's launch waits for the owner's approval and asks again in a run after the owner decided; a Tidewater worker asks the owner which retention window to use, with an HTML table attached, and acts on the answer; a Lumen worker waits on a permission prompt; and other workers, planners and the owner's own sessions work, idle, finish or are stopped. Most workers report steps, which differ by session and grow a step a round, short of done until they finish, so the [sessions radar](./console-api.md#the-radar) shows them at different distances; the coordinators, planners and the owner's sessions report none and are placed by their state. Two busy workers message the owner once, each with an invented screenshot (`internal/demo/pictures.go`) written into its checkout and attached: the Lumen worker on `LUM-024` asks about the date picker's keys, the owner replies through the owner API (`POST /v1/messages`), and the worker answers that reply with a second version of its screenshot in the same thread, and the Quill worker on `Q-7` reports why the search index build stalls. With the console's notices of sessions that end, they fill the [Inbox](./messaging.md#owner-inbox): conversations with files, ones that wait, and the notices' digest.

### Fleet feature fixtures

The initial fleet also demonstrates features added since v0.10 without waiting
for the owner to approve a launch:

- kepler has a worker cap of two, occupied by the retention and search workers;
  the autonomous Quill coordinator queues a launch there with a 30-minute TTL.
- Quill is paused after its sessions and coordinator-requested queued launch are created. Its Work
  tracker is a table ledger with Search and Publishing lanes. Q-8 records an
  approved branch head; that local branch then advances, so Work reports the
  recorded head as stale without editing the ledger.
- The Harbor payments worker starts at 92 percent context fill, bounded below
  100 percent as usage grows.
- An observed nested Codex helper has the Harbor inventory worker as its
  parent. Scripted discovery reports it separately from the managed parent.
- A disabled webhook destination named Demo alerts is configured through the
  owner API with an invented HTTPS endpoint. It displays notification settings
  without making external requests.

The payments worker also sends periodic notices to the planner, keeping radio
traffic visible without interrupting the coordinator's review sequence.

Radio traffic and the reviewer team link use the live Harbor story's real
message delivery and `for_lane` launch. Recorder scenes wait for these facts,
then capture radio, a coordinator lighting its team, Needs attention, runway,
ground stop, context, nesting, Work lanes and stale head, launch queue, and
notifications in both themes. The Lumen worker's permission prompt is the
session that waits for input in the radar's Needs attention, beside the inbox's
questions and the Lumen launch that waits for approval.

### History

The history step's standalone writes (provider windows and `RawExec` machine-history updates) wait in the same SQLite writer admission queue as the console's background transactions, rather than timing out on SQLite's busy wait. Bulk history seeding, daily rollup and provider-window recording run sequentially; history seeding remains atomic.

So that the charts have a past, the demo writes 30 days of usage before the sessions start: a `usage_minute` row an hour apart for each machine, provider, model and project the machine holds a checkout of, shaped by the time of day, the weekday and a slow growth, from a generator seeded with `--seed`. It writes the rows, some twenty-four thousand, twenty to a statement (`store.SeedUsageMinutes`, which only the demo calls): one `AddUsageMinute` upsert a row took a minute on the pure-Go SQLite under the race detector. It then runs the daily rollup, which writes `usage_daily` and `usage_daily_project` from those rows as it does every night, so every chart and stats panel reads what the console itself made. It also records each machine's provider windows, sets each machine's `created_at` to the day it "joined", and fills each machine's resource ring with a day of the sampler's measures, a minute apart, CPU use, swap and pressures included (`store.SeedResourceSample`, which only the demo calls; [metrics.md](./metrics.md#resource-ring)).

Every time is relative to the demo's start, so the dates look current in any recording.

## Recorder

`scripts/demo-record/record.mjs` is a Node script with `playwright-core`. It starts `atc-tower demo` (or uses one that runs), signs in with the token from `demo.json`, restarts the story, and drives the web UI through a storyboard. It writes:

Everything is recorded in each scheme it is given (`--schemes`, both `light` and `dark` by default), with the browser's `prefers-color-scheme` emulated, so the website can show the one that matches its visitor. It writes:

- screenshots at 1440×900, at 1440×900 with a device scale factor of 2, and at 390×844; a scene that names the phone on its side is taken at 844×390 instead (`radar-side`), where the radar's frame is immersive ([console-api.md, "The radar"](./console-api.md#the-radar)), under the phone's file suffix;
- clips of 10 to 30 seconds, as WebM from Playwright's recorder and as MP4 when `ffmpeg` is on the `PATH`. A clip of a part of a page (Harbor's Work board, roles, files and stats) brings the page there before it starts filming, so no two clips open on the same frame, and a scene that ends early holds its last view until the clip has its length;
- a poster frame for each clip, taken from the encoded clip: its first frame, or a chosen moment where the first frame says little (`coordinator-launch` at 24 s, `work-board` at 4 s, `file-browser` at 15 s, `stats` at 7 s). Screenshots and posters are WebP when `ffmpeg` is there; without it the poster is a screenshot of the clip's last moment;
- `index.json` in the website's media contract (`version: 1`, `base`, and `items` with `id`, `kind`, `title`, `caption`, `src`, `poster`, `width`, `height`, `duration`, `device`, `featured`, `size`, and `scheme`). A clip's `duration` is its encoded file's length in seconds, to a tenth, as `ffprobe` reads it, not the storyboard's planned length. `scheme` (`light` or `dark`) is optional and new: an item without it is light, as every item was before. A light item keeps its old `id` and file names; its dark twin has the same `id` and file names with `-dark` at the end of the name (`live-sessions-dark.mp4`, `sessions-desk-dark.webp`, `live-sessions-dark-poster.webp`), so a reader that knows nothing of schemes sees the light set as before and the dark items as more items.

The output goes to `~/development/codeatc-workspace/codeatc-website/public/media/demo` by default, or to `--out`; the repository never holds the media, except the Sessions page's poster in each scheme, copied to `docs/assets/demo-sessions-light.webp` and `demo-sessions-dark.webp` for the README. The browser is the Chromium headless shell under `~/.cache/ms-playwright`, or `--browser`. [scripts/demo-record/README.md](../../scripts/demo-record/README.md) lists the storyboard and the options.

## Tests

- The scenario is consistent: every machine, project, item and script it names exists, and every item ID is a tracker's.
- The trackers parse: the Beads actor answers `bd`'s queries from the issues, every task file has a status and a title, and the Quill ledger is read through the product's Work reader against real Git refs to verify its lanes and stale head.
- The running demo exposes a reviewer link, an observed parent link, context near compaction, a queued launch, the paused project, and a disabled notification destination. `GET /v1/machines` answers vega's health `warning`, kepler's `critical` and the other machines' `ok`, and vega and kepler keep their capacity. Observed helpers accept the console's lane assignment before reporting usage; context fill stays below 100 percent.
- The demo refuses a port below 18000, an address that is not loopback, and a directory that holds someone else's files.
- The demo starts, with six machines connected and the scenario's sessions running in tmux servers inside its directory, with its usage history; and it stops with no directory, no tmux server and no listener left, and nothing written into the home directory it was started with. The demo reports each step of its start (`Options.Progress`), and a demo that is not ready within three minutes fails the test with the steps it took, how long each took, and the one it was still waiting for; a machine that does not connect is named.

## Open questions

- Recordings show paths under the temporary directory (`/tmp/atc-demo/orion/src/harbor-api`), because the demo cannot make `/home/<user>` paths without privileges.

The supervised Lumen launch requests `queue: true` and `ttl: "30m"`: its approval retains that choice, and approving while the machine has no room shows the queued launch on its project and machine pages. The live story still starts healthy launches immediately.

### Project summary reads

The demo exposes `GET /v1/projects?with=summary` from its real seeded sessions, owner requests, launch queue and retained usage. Opening the browser also starts the default-on scheduled work summary reads, using the demo machines' tracker readers; the Projects list no longer needs an initial manual refresh to obtain work summaries. Settings offers **Refresh work summaries automatically**, and disabling it leaves the explicit refresh available.

## Task conversations

The demo links a worker’s conversation to its work item, alongside the item’s decisions and attached files, so its Work sheet demonstrates Conversation and task chips open the sheet.
