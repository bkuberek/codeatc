#!/bin/sh
# render-icons.sh draws the PNG icons of the web UI from its SVG logo (web/app/favicon.svg and icon-maskable.svg):
# the 32 px favicon, the 180 px apple-touch-icon (square and opaque: iOS rounds it and would fill transparency with
# black), and the manifest's 192 and 512 px icons, plain and maskable. Run it after changing either SVG and commit the
# PNGs it writes. It needs rsvg-convert (librsvg); oxipng, when present, makes the files smaller.
set -eu

dir="$(cd "$(dirname "$0")/../web/app" && pwd)"
logo="$dir/favicon.svg"
maskable="$dir/icon-maskable.svg"
tile='#2443c9' # the logo's background, which fills the corners of the apple-touch-icon

command -v rsvg-convert >/dev/null || { echo "render-icons.sh: rsvg-convert is not installed" >&2; exit 1; }

render() { # render <svg> <size> <out> [background]
	if [ -n "${4:-}" ]; then
		rsvg-convert -w "$2" -h "$2" --background-color="$4" "$1" -o "$dir/$3"
	else
		rsvg-convert -w "$2" -h "$2" "$1" -o "$dir/$3"
	fi
}

render "$logo" 32 favicon-32.png
render "$logo" 180 apple-touch-icon.png "$tile"
render "$logo" 192 icon-192.png
render "$logo" 512 icon-512.png
render "$maskable" 192 icon-maskable-192.png
render "$maskable" 512 icon-maskable-512.png

if command -v oxipng >/dev/null; then
	oxipng -q -o 4 --strip safe "$dir"/favicon-32.png "$dir"/apple-touch-icon.png "$dir"/icon-*.png
fi
echo "render-icons.sh: wrote the icons in $dir"
