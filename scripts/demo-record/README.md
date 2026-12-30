# demo-record

Records the CodeATC demo for the website: screenshots, short clips, poster frames and an index ([docs/specs/demo.md](../../docs/specs/demo.md#recorder)). Everything it shows is synthetic: `atc-tower demo` invents every machine, project, session and line of output.

## Run it

```bash
make build                       # bin/atc-tower
cd scripts/demo-record
npm ci                           # playwright-core, pinned in package-lock.json
node record.mjs                  # or: npm run record
```

It starts `bin/atc-tower demo` in a directory of its own (`atc-demo-record` in the temporary directory) on `127.0.0.1:18741`, or uses a demo already running there, and stops what it started when it is done.

| Option | Default | Meaning |
|---|---|---|
| `--out DIR` | `~/development/codeatc-workspace/codeatc-website/public/media/demo` | Where the media go. It must be outside this repository |
| `--bin PATH` | `bin/atc-tower` | The binary that runs the demo |
| `--demo-dir DIR` | `atc-demo-record` in the temporary directory | The demo's directory |
| `--listen ADDR` | `127.0.0.1:18741` | The demo console's address |
| `--browser PATH` | The newest Chromium headless shell in `~/.cache/ms-playwright` | The browser |
| `--only a,b` | every scene | Only the scenes named |
| `--no-clips`, `--no-shots` | | Skip the clips or the screenshots |
| `--schemes light,dark` | both | The colour schemes to record in, emulated in the browser |

`ffmpeg` and `ffprobe` on the `PATH` trim each clip to its length and write it as MP4 (H.264, 30 fps, no audio) and WebM (VP9), read each clip's real length for the index, take each poster from the clip (its first frame, or the scene's chosen moment), and write screenshots and posters as WebP. Without them, the clips stay as Playwright's untrimmed WebM, the stills as PNG, and the poster is a screenshot of the clip's end.

## Output

The layout and the index follow the website's media contract (`docs/media.md` of the website repository):

```text
<scene>-desk.webp, <scene>-desk-2x.webp, <scene>-phone.webp   screenshots: 1440x900, the same at twice the pixels, 390x844
<clip>.mp4, <clip>.webm                                          clips of 10 to 30 seconds
<clip>-poster.webp                                               a frame of each clip
<name>-dark.<ext>                                                the same in the dark scheme (-dark after the name)
index.json                                                       every item
```

`index.json` is `{version: 1, base: "/media/demo/", generated_at, generator, note, items}`. Each item has `id`, `kind` (`clip` or `screenshot`), `title`, `caption`, `src` (relative to `base`), `width`, `height`, `device` (`desk` or `phone`) `size` in bytes, and `scheme` (`light` or `dark`; optional, and an item without it is light); a screenshot also has `scale`, and a clip `duration` (the file's real length, from `ffprobe`), `poster`, `formats` (each `type`, `src`, `size`) and, for the two the home page should show, `featured`. A dark item's `id` is its light twin's with `-dark` at the end. A run with `--only` keeps the other items of an existing index.

## Storyboard

Screenshots, each at the three sizes: runway and its queued launch, project ground stop, Work lanes and stale review head, notification destination, context near compaction, nested helper, a coordinator lighting its team on the radar, the radar's Needs attention with a waiting session's card, radio traffic, the sessions list, the radar command center, the machines, one machine, machine health, a project, its Work columns, its work radar, its file browser, its stats, its roles, the inbox with its unread count on the tab, a project's colour in its settings, the approvals with an owner request and its HTML artifact, usage, schedules, a coordinator's pane, and a session's terminal. The radar on a phone on its side (`radar-side`) is taken at 844×390 only.

Clips, in this order:

| Clip | Seconds | Shows |
|---|---|---|
| `fleet-overview` | 16 | The machines page, then one machine's page |
| `live-sessions` | 20 | The sessions list updating as the agents work |
| `radar` | 26 | The radar command center: the Harbor coordinator lights its team, a waiting session is picked from Needs attention, the bar spotlights the working ones, then three sessions' cards by the keyboard (featured) |
| `coordinator-launch` | 30 | The story restarts; the Harbor coordinator plans and launches two workers (featured) |
| `work-board` | 14 | Harbor's Work page, as columns |
| `work-radar` | 14 | Harbor's Work page as a radar, three items' cards by the keyboard |
| `roles` | 12 | Harbor's roles |
| `file-browser` | 20 | Harbor's Files tab, into a file |
| `stats` | 18 | Harbor's stats panel over 30 days |
| `terminal` | 20 | A working Claude Code session's terminal |
| `approvals` | 16 | The owner approves a supervised launch |
| `inbox-answer` | 22 | The owner answers a worker's question, then the inbox |
| `phone-sessions` | 12 | The sessions list on a phone |
| `phone-radar-side` | 15 | The radar on a phone on its side (844×390), immersive |
| `phone-terminal` | 15 | A Codex session's terminal on a phone |

The approval and the answer change the demo, so they come last; the demo asks again in a later run of its story.
