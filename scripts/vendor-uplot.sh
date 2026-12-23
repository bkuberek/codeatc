#!/bin/sh
# Vendors the uPlot release into web/vendor/uplot/dist (metrics.md, "Console charts"): the files of one pinned
# release, the license, and a SHA256SUMS file that a test checks. Run it from the repository root on a machine
# with network access. It downloads the npm tarball, verifies it against the registry's published integrity
# hash, and never overwrites files that no longer match SHA256SUMS.
set -eu

VERSION=1.6.32
DEST=web/vendor/uplot/dist
REGISTRY="https://registry.npmjs.org/uplot"

if [ ! -d "$DEST" ]; then
  echo "run this from the repository root: $DEST is not here" >&2
  exit 2
fi

if [ -f "$DEST/SHA256SUMS" ] && ! (cd "$DEST" && shasum -a 256 -c SHA256SUMS >/dev/null 2>&1); then
  echo "the vendored files do not match $DEST/SHA256SUMS; remove them deliberately first" >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

curl -fsSL -o "$tmp/meta.json" "$REGISTRY/$VERSION"
tarball=$(jq -r '.dist.tarball' "$tmp/meta.json")
integrity=$(jq -r '.dist.integrity' "$tmp/meta.json")
curl -fsSL -o "$tmp/pkg.tgz" "$tarball"

# A tampered, truncated, or wrong download must not be vendored.
got="sha512-$(openssl dgst -sha512 -binary "$tmp/pkg.tgz" | base64 | tr -d '\n')"
if [ "$got" != "$integrity" ]; then
  echo "uplot-$VERSION.tgz does not match the registry's integrity hash" >&2
  exit 1
fi

mkdir "$tmp/x"
tar -xzf "$tmp/pkg.tgz" -C "$tmp/x"
grep -qi "MIT" "$tmp/x/package/LICENSE" || { echo "LICENSE is not the MIT license" >&2; exit 1; }

cp "$tmp/x/package/dist/uPlot.iife.min.js" "$tmp/x/package/dist/uPlot.min.css" "$tmp/x/package/LICENSE" "$DEST/"
(cd "$DEST" && shasum -a 256 uPlot.iife.min.js uPlot.min.css LICENSE >SHA256SUMS)
echo "vendored uPlot ${VERSION} into $DEST"
