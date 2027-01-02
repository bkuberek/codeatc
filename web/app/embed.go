// Package app embeds the console's web UI: the single page that is the home page (index.html), the terminal page,
// the scripts and styles of both (the radar's one stylesheet, radar.css, loads after app.css), the brand's logo and icons (copies of the CodeATC brand's files: favicon.svg, which
// follows the scheme, the wordmark for a light and a dark background, and app-icon.svg, icon-maskable.svg and badge.svg, from
// which scripts/render-icons.sh draws the PNGs), the brand's fonts (Inter, Space Grotesk and JetBrains Mono, the
// Latin subset of each variable font, under the SIL Open Font License 1.1, whose text is beside each font), the web
// app manifest and the service worker. The UI is vanilla JavaScript with no build step and no inline script, style
// or handler, and loads nothing from outside the console. Tests of the pure functions of util.js, place.js, termsize.js, termfiles.js, selection.js, override.js, markdown.js, files.js, requests.js, approvals.js, schedules.js,
// stats.js, health.js, fleet.js, work.js, project-list.js, folders.js, streams.js, roles.js, browse.js, project-page.js, project-overview.js, projects.js, radar.js, conversation.js, broadcast.js, accounts.js, checkouts.js, credits.js, unread.js and boot.js run with `node --test web/app`.
package app

import "embed"

// Files holds the pages, scripts, styles, icons, manifest and service worker.
//
//go:embed boot.js health.js fleet.js
//go:embed approvals.js approvals.css
//go:embed index.html terminal.html app.css radar.css project-list.css project-list.js util.js place.js api.js ui.js live.js launch.js radar.js sessions.js pane.js accounts.js checkouts.js machines.js project-page.js project-overview.js projects.js selection.js override.js markdown.js files.js task-conversation.js requests.js messages.js conversation.js broadcast.js control.js schedules.js stats.js work.js folders.js streams.js roles.js browse.js notifications.js unread.js settings.js credits.js app.js termsize.js termfiles.js termlinks.js termcompose.js terminal.js
//go:embed sw.js manifest.webmanifest favicon.svg app-icon.svg icon-maskable.svg favicon-32.png apple-touch-icon.png icon-192.png icon-512.png icon-maskable-192.png icon-maskable-512.png badge.svg badge-96.png
//go:embed wordmark-on-light.svg wordmark-on-dark.svg inter.woff2 space-grotesk.woff2 jetbrains-mono.woff2 inter-OFL.txt space-grotesk-OFL.txt jetbrains-mono-OFL.txt
var Files embed.FS
