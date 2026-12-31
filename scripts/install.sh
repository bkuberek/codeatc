#!/bin/sh
# Installs CodeATC's binaries (atc-tower, atcd, atc, and the lab link to atc) from a GitHub release.
# Served at https://codeatc.com/install.sh, so that the usual way to run it is
#
#     curl -fsSL https://codeatc.com/install.sh | sh
#     curl -fsSL https://codeatc.com/install.sh | sh -s -- --version 0.3.0 --prefix /usr/local/bin
#
# It never uses sudo. It downloads the release archive and checksums.txt, checks the archive's sha256, and only then
# writes to the install directory. The specification is packaging/README.md.
#
# Options (each also has a variable; a flag wins over its variable):
#   --version VERSION   the release to install, with or without a leading v (CODEATC_VERSION; default: the latest)
#   --prefix DIR        the install directory (CODEATC_INSTALL_DIR; default: ~/.local/bin)
#   --dry-run           print every action without downloading or writing anything
#   -h, --help          print this help
#
# Variables for tests and mirrors:
#   CODEATC_DOWNLOAD_URL  the directory or URL that holds codeatc_<version>_<os>_<arch>.tar.gz and checksums.txt
#                         (default: the GitHub release of the version). An https:// URL, a file:// URL, or an
#                         absolute directory.
#   CODEATC_API_URL       where the latest release is looked up (default: the GitHub releases API of the repository)
#   CODEATC_OS, CODEATC_ARCH  the platform to install for (default: from uname)
set -eu

repo="github.com/bkuberek/codeatc"
bins="atc-tower atcd atc"

say() { printf '%s\n' "$*"; }
warn() { printf 'install.sh: warning: %s\n' "$*" >&2; }
die() {
	printf 'install.sh: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<'USAGE'
Usage: install.sh [--version VERSION] [--prefix DIR] [--dry-run]

Installs atc-tower, atcd and atc, and the lab link to atc, from a CodeATC release.

  --version VERSION   the release to install (CODEATC_VERSION; default: the latest)
  --prefix DIR        the install directory (CODEATC_INSTALL_DIR; default: ~/.local/bin)
  --dry-run           print every action without downloading or writing anything
  -h, --help          print this help
USAGE
}

# detect_platform sets os and arch, from CODEATC_OS and CODEATC_ARCH or from uname.
detect_platform() {
	os=${CODEATC_OS:-$(uname -s)}
	arch=${CODEATC_ARCH:-$(uname -m)}
	case $os in
	Darwin | darwin) os=darwin ;;
	Linux | linux) os=linux ;;
	*) die "unsupported operating system: $os (releases exist for macOS and Linux)" ;;
	esac
	case $arch in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) die "unsupported architecture: $arch (releases exist for amd64 and arm64)" ;;
	esac
}

# fetch copies the file at url to dest. Remote URLs must be https.
fetch() {
	case $1 in
	file://*) cp "${1#file://}" "$2" || return 1 ;;
	/*) cp "$1" "$2" || return 1 ;;
	https://*)
		if command -v curl >/dev/null 2>&1; then
			curl -fsSL --retry 3 -o "$2" "$1" || return 1
		elif command -v wget >/dev/null 2>&1; then
			wget -q -O "$2" "$1" || return 1
		else
			die "neither curl nor wget is installed"
		fi
		;;
	*) die "refusing to download from $1: only https://, file:// and absolute paths are accepted" ;;
	esac
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{ print $1 }'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{ print $1 }'
	else
		die "neither sha256sum nor shasum is installed, so the download cannot be verified"
	fi
}

# resolve_latest sets version to the tag of the latest release, without its v.
resolve_latest() {
	api=${CODEATC_API_URL:-https://api.github.com/repos/${repo#github.com/}/releases/latest}
	fetch "$api" "$tmp/latest.json" || die "could not look up the latest release at $api; pass --version"
	version=$(sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$tmp/latest.json" | head -n 1)
	version=${version#v}
	[ -n "$version" ] || die "the latest release at $api names no tag; pass --version"
}

cleanup() {
	if [ -n "${tmp:-}" ]; then
		rm -rf "$tmp"
	fi
}

main() {
	version=${CODEATC_VERSION:-}
	prefix=${CODEATC_INSTALL_DIR:-}
	dry_run=0
	tmp=

	while [ "$#" -gt 0 ]; do
		case $1 in
		--version)
			[ "$#" -ge 2 ] || die "--version needs a value"
			version=$2
			shift 2
			;;
		--version=*)
			version=${1#--version=}
			shift
			;;
		--prefix)
			[ "$#" -ge 2 ] || die "--prefix needs a value"
			prefix=$2
			shift 2
			;;
		--prefix=*)
			prefix=${1#--prefix=}
			shift
			;;
		--dry-run)
			dry_run=1
			shift
			;;
		-h | --help)
			usage
			return 0
			;;
		*)
			usage >&2
			die "unknown option: $1"
			;;
		esac
	done

	if [ -z "$prefix" ]; then
		[ -n "${HOME:-}" ] || die "HOME is not set; pass --prefix"
		prefix=$HOME/.local/bin
	fi
	case $prefix in
	/*) ;;
	*) die "the install directory must be an absolute path: $prefix" ;;
	esac
	version=${version#v}
	if [ -n "$version" ]; then
		case $version in
		*[!0-9A-Za-z.+-]* | [!0-9]*) die "not a version: $version (for example 0.3.0)" ;;
		esac
	fi

	detect_platform

	trap cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM

	if [ "$dry_run" -eq 0 ]; then
		for tool in tar awk sed; do
			command -v "$tool" >/dev/null 2>&1 || die "$tool is not installed"
		done
		tmp=$(mktemp -d "${TMPDIR:-/tmp}/codeatc-install.XXXXXX") || die "could not create a temporary directory"
	fi

	if [ -z "$version" ]; then
		if [ "$dry_run" -eq 1 ]; then
			say "would look up the latest release at ${CODEATC_API_URL:-https://api.github.com/repos/${repo#github.com/}/releases/latest}"
			version="<latest>"
		else
			resolve_latest
		fi
	fi

	archive=codeatc_${version}_${os}_${arch}.tar.gz
	base=${CODEATC_DOWNLOAD_URL:-https://$repo/releases/download/v$version}
	base=${base%/}

	say "CodeATC $version for $os/$arch, into $prefix"

	if [ "$dry_run" -eq 1 ]; then
		say "would download $base/$archive"
		say "would download $base/checksums.txt"
		say "would verify the sha256 of $archive against checksums.txt"
		say "would extract $bins from $archive"
		say "would create $prefix if it is missing"
		for b in $bins; do
			say "would install $prefix/$b"
		done
		say "would link $prefix/lab to atc"
		say "dry run: nothing was downloaded or written"
		return 0
	fi

	say "downloading $archive"
	fetch "$base/$archive" "$tmp/$archive" || die "could not download $base/$archive"
	fetch "$base/checksums.txt" "$tmp/checksums.txt" || die "could not download $base/checksums.txt"

	want=$(awk -v f="$archive" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/checksums.txt")
	[ -n "$want" ] || die "checksums.txt has no entry for $archive"
	got=$(sha256_of "$tmp/$archive")
	if [ "$got" != "$want" ]; then
		die "checksum mismatch for $archive: expected $want, got $got; nothing was installed"
	fi
	say "checksum ok"

	mkdir "$tmp/extract"
	# shellcheck disable=SC2086 # $bins is a list of names without spaces.
	tar -xzf "$tmp/$archive" -C "$tmp/extract" $bins || die "could not extract $bins from $archive"
	for b in $bins; do
		[ -f "$tmp/extract/$b" ] || die "$archive holds no file $b"
	done

	mkdir -p "$prefix" || die "could not create $prefix; pass --prefix with a directory you own (this script never uses sudo)"
	[ -w "$prefix" ] || die "$prefix is not writable; pass --prefix with a directory you own (this script never uses sudo)"

	# Check every destination before replacing any installed binary. -d follows links.
	for b in $bins; do
		[ ! -d "$prefix/$b" ] || die "$prefix/$b is a directory; nothing was installed"
	done

	for b in $bins; do
		# A new file renamed into place: a running binary is replaced, not overwritten.
		new=$prefix/.$b.new.$$
		if ! cp "$tmp/extract/$b" "$new" || ! chmod 0755 "$new" || ! mv -f "$new" "$prefix/$b"; then
			rm -f "$new"
			die "could not install $prefix/$b"
		fi
		say "installed $prefix/$b"
	done

	if [ -e "$prefix/lab" ] && [ ! -h "$prefix/lab" ]; then
		warn "$prefix/lab is a file, not a link, and was left alone; remove it to get the link to atc"
	else
		ln -sfn atc "$prefix/lab" || die "could not link $prefix/lab"
		say "linked $prefix/lab to atc"
	fi

	next_steps
}

next_steps() {
	say ""
	say "CodeATC $version is installed in $prefix."
	case ":${PATH:-}:" in
	*":$prefix:"*) ;;
	*) say "Add it to your PATH first: export PATH=\"$prefix:\$PATH\"" ;;
	esac
	if ! command -v tmux >/dev/null 2>&1; then
		say "tmux is not installed, and CodeATC needs it: install it with your package manager."
	fi
	say "Next: atc-tower setup local"
	say "This installs the console and the machine daemon as user services and prints the address and owner token."
}

main "$@"
