package web

import "embed"

// XTerm holds vendor/xterm/dist, the files of the vendored xterm.js release and its fit and WebGL addons, MIT licensed, which the
// terminal page uses (terminal.md, "Attach relay"). vendor/xterm/dist/README.md says which releases are vendored.
//
//go:embed all:vendor/xterm/dist
var XTerm embed.FS
