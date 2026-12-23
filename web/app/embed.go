// Package app embeds the console's web UI: the single page that is the home page (index.html), the terminal page,
// the scripts and styles of both, the logo and icons (favicon.svg and icon-maskable.svg are their sources, and
// scripts/render-icons.sh draws the PNGs), the web app manifest and the service worker. The UI is vanilla JavaScript
// with no build step and no inline script, style or handler, and loads nothing from outside the console. Tests of the
// pure functions of util.js, termsize.js, selection.js, override.js, markdown.js, files.js, requests.js, schedules.js,
// stats.js, work.js, folders.js, roles.js and browse.js run with `node --test web/app`.
package app

import "embed"

// Files holds the pages, scripts, styles, icons, manifest and service worker.
//
//go:embed index.html terminal.html app.css util.js api.js ui.js live.js launch.js sessions.js pane.js machines.js projects.js selection.js override.js markdown.js files.js requests.js messages.js control.js schedules.js stats.js work.js folders.js roles.js browse.js settings.js app.js termsize.js terminal.js
//go:embed sw.js manifest.webmanifest favicon.svg icon-maskable.svg favicon-32.png apple-touch-icon.png icon-192.png icon-512.png icon-maskable-192.png icon-maskable-512.png
var Files embed.FS
