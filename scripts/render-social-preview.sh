#!/bin/sh
# render-social-preview.sh draws .github/social-preview.png, the repository's 1280 x 640 social preview, from
# .github/social-preview.svg beside it. The SVG's text is outlined, so the render needs no installed font. GitHub takes
# the PNG only from a person, in the repository's Settings, under "Social preview"; its API cannot set it. Run this
# after changing the SVG, commit the PNG, and upload it there. Like render-icons.sh it needs rsvg-convert (librsvg) or,
# failing that, uv (it runs CairoSVG with uvx); oxipng, when present, makes the file smaller.
set -eu

dir="$(cd "$(dirname "$0")/../.github" && pwd)"
svg="$dir/social-preview.svg"
png="$dir/social-preview.png"

if command -v rsvg-convert >/dev/null; then
	rsvg-convert -w 1280 -h 640 "$svg" -o "$png"
elif command -v uvx >/dev/null; then
	uvx -q cairosvg "$svg" -o "$png" --output-width 1280 --output-height 640
else
	echo "render-social-preview.sh: neither rsvg-convert nor uvx is installed" >&2
	exit 1
fi

if command -v oxipng >/dev/null; then
	oxipng -q -o 4 --strip safe "$png"
fi

# GitHub refuses a social preview of 1 MB or more.
size=$(wc -c <"$png")
if [ "$size" -ge 1000000 ]; then
	echo "render-social-preview.sh: $png is $size bytes; GitHub takes less than 1 MB" >&2
	exit 1
fi
echo "render-social-preview.sh: wrote $png ($size bytes)"
