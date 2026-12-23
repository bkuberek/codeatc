// Package web holds the files of the console's browser UI that the binary embeds. Each feature's pages have a package
// of their own below it (web/usage); this file embeds the vendored uPlot release, MIT licensed, which the charts use
// (metrics.md, "Console charts"). The UI loads nothing from a CDN. vendor/uplot/dist/README.md says which release is
// vendored and how to refresh it.
package web

import "embed"

// UPlot holds vendor/uplot/dist, the files of the vendored uPlot release.
//
//go:embed all:vendor/uplot/dist
var UPlot embed.FS
