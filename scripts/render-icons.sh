#!/bin/sh
# render-icons.sh draws the PNG icons of the web UI from the brand's SVGs in web/app: app-icon.svg (the mark on Night,
# rounded) for the 32 px favicon, the 180 px apple-touch-icon (square and opaque: iOS rounds it and would fill
# transparency with black) and the manifest's 192 and 512 px icons, and icon-maskable.svg (full bleed, the mark in the
# safe zone) for the maskable ones. favicon.svg, which follows the browser's scheme, needs no PNG of its own: the
# 32 px PNG is the fallback of browsers without SVG favicons, and the Night tile reads on a light and a dark tab bar.
# badge.svg (the mark as a white silhouette, no background) gives the 96 px notification badge, badge-96.png.
# Run it after changing an SVG and commit the PNGs it writes. It needs rsvg-convert (librsvg) or, failing that, uv
# (it runs CairoSVG with uvx); oxipng, when present, makes the files smaller.
set -eu

dir="$(cd "$(dirname "$0")/../web/app" && pwd)"
icon="$dir/app-icon.svg"
maskable="$dir/icon-maskable.svg"
badge="$dir/badge.svg"
tile='#070B14' # Night, the icon's background, which fills the corners of the apple-touch-icon

if command -v rsvg-convert >/dev/null; then
	render() { # render <svg> <size> <out> [background]
		if [ -n "${4:-}" ]; then
			rsvg-convert -w "$2" -h "$2" --background-color="$4" "$1" -o "$dir/$3"
		else
			rsvg-convert -w "$2" -h "$2" "$1" -o "$dir/$3"
		fi
	}
elif command -v uvx >/dev/null; then
	render() {
		if [ -n "${4:-}" ]; then
			uvx -q cairosvg "$1" -o "$dir/$3" --output-width "$2" --output-height "$2" --background "$4"
		else
			uvx -q cairosvg "$1" -o "$dir/$3" --output-width "$2" --output-height "$2"
		fi
	}
else
	echo "render-icons.sh: neither rsvg-convert nor uvx is installed" >&2
	exit 1
fi

render "$icon" 32 favicon-32.png
render "$icon" 180 apple-touch-icon.png "$tile"
render "$icon" 192 icon-192.png
render "$icon" 512 icon-512.png
render "$maskable" 192 icon-maskable-192.png
render "$maskable" 512 icon-maskable-512.png
# The notification badge: the mark as a white silhouette on transparent, which Android reads for its alpha only.
render "$badge" 96 badge-96.png

if command -v oxipng >/dev/null; then
	oxipng -q -o 4 --strip safe "$dir"/favicon-32.png "$dir"/apple-touch-icon.png "$dir"/icon-*.png "$dir"/badge-96.png
fi
echo "render-icons.sh: wrote the icons in $dir"
