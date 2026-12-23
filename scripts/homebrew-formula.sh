#!/bin/sh
# Renders the Homebrew formula for one release from packaging/homebrew/codeatc.rb: it sets the version and replaces
# each REPLACE_WITH_SHA256_<OS>_<ARCH> with the sha256 that the release's checksums file lists for that archive.
# The release workflow runs it, and so does a person who releases by hand (docs/development/releasing.md).
#
# Usage: scripts/homebrew-formula.sh CHECKSUMS OUTPUT
#
#   CHECKSUMS  The release's checksums.txt.
#   OUTPUT     The formula file to write.

set -eu

fail() {
	printf 'homebrew-formula: %s\n' "$*" >&2
	exit 1
}

[ $# -eq 2 ] || {
	printf 'usage: scripts/homebrew-formula.sh CHECKSUMS OUTPUT\n' >&2
	exit 2
}
checksums=$1
output=$2
template=$(dirname "$0")/../packaging/homebrew/codeatc.rb

[ -f "$checksums" ] || fail "no checksums file at $checksums"
[ -f "$template" ] || fail "no template at $template"

version=
for platform in darwin_arm64 darwin_amd64 linux_arm64 linux_amd64; do
	found=
	while read -r sum name; do
		case $name in
		codeatc_*_"$platform".tar.gz)
			v=${name#codeatc_}
			v=${v%_"$platform".tar.gz}
			[ -z "$version" ] || [ "$v" = "$version" ] || fail "$checksums lists archives of two versions, $version and $v"
			version=$v
			case $sum in *[!0-9a-f]* | "") fail "$name has no sha256 in $checksums" ;; esac
			[ ${#sum} -eq 64 ] || fail "$name has no sha256 in $checksums"
			found=$sum
			;;
		esac
	done <"$checksums"
	[ -n "$found" ] || fail "$checksums lists no archive for $platform"
	case $platform in
	darwin_arm64) sha256_darwin_arm64=$found ;;
	darwin_amd64) sha256_darwin_amd64=$found ;;
	linux_arm64) sha256_linux_arm64=$found ;;
	linux_amd64) sha256_linux_amd64=$found ;;
	esac
done
case $version in
*[!0-9A-Za-z.+-]* | [!0-9]*) fail "not a version: $version" ;;
esac

mkdir -p "$(dirname "$output")"
sed \
	-e "s|^  version \".*\"\$|  version \"$version\"|" \
	-e "s|REPLACE_WITH_SHA256_DARWIN_ARM64|$sha256_darwin_arm64|" \
	-e "s|REPLACE_WITH_SHA256_DARWIN_AMD64|$sha256_darwin_amd64|" \
	-e "s|REPLACE_WITH_SHA256_LINUX_ARM64|$sha256_linux_arm64|" \
	-e "s|REPLACE_WITH_SHA256_LINUX_AMD64|$sha256_linux_amd64|" \
	"$template" >"$output.tmp"
if grep -q 'sha256 "REPLACE_WITH' "$output.tmp" || [ "$(grep -c "^  version \"$version\"\$" "$output.tmp")" -ne 1 ]; then
	rm -f "$output.tmp"
	fail "the template holds a placeholder this script does not fill"
fi
mv -f "$output.tmp" "$output"
printf 'homebrew-formula: wrote %s for %s\n' "$output" "$version"
