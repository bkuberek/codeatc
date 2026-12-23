// Package usage embeds the usage views of the console: a page, the script that draws them into any element
// (LabUsage.mount), the chart component and its styles. The console's UI mounts the same component in its own
// pages (metrics.md, "Console charts"). Tests of the script's pure functions run with `node --test web/usage`.
package usage

import "embed"

// Files holds the page and its scripts and styles.
//
//go:embed usage.html usage.css usage.js charts.js data.js page.js
var Files embed.FS
