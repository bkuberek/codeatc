#!/usr/bin/env bash
# The Go packages of each CI test job (CONTRIBUTING.md, "CI jobs").
#
#   scripts/test-packages.sh GROUP DATABASE   the packages of one job, one per line
#   scripts/test-packages.sh check            every package with its job; validates group membership and test quarantine
#
# GROUP is unit or system. System packages start real processes: tmux servers, the fake agent CLIs and the fake
# sign-in CLIs, atcd and the console, the demo. They are listed below. Every other package is a unit package.
#
# DATABASE is db or none. A package whose test binary imports internal/store/storetest runs on the database the
# environment names (ATC_TEST_DATABASE_URL), so CI runs it once on SQLite and once on Postgres: it is db. Every other
# package is none, and CI runs it once. The browser tests, behind the build tag browser, are a job of their own.
set -euo pipefail

module=github.com/bkuberek/codeatc

# The system packages, by import path below the module. A package that starts tmux, a fake agent or sign-in CLI, atcd,
# the console or the demo for its tests belongs here.
system=(
	cmd/atc-tower
	cmd/atcd
	internal/console/logins
	internal/console/terminal
	internal/daemon/delivery
	internal/daemon/login
	internal/daemon/login/loginhost
	internal/daemon/login/logintest
	internal/daemon/terminal
	internal/demo
	internal/discovery
	internal/discovery/tmux
	internal/fakeagent
	internal/integration
	internal/processguard
	internal/setup
	internal/setup/setuptest
	internal/tmux
	internal/tmuxtest
)

cd "$(git rev-parse --show-toplevel)"

# Each package of the module, with db or none. go list -test also lists each package's test binary, "<path>.test",
# with every package it links.
classify() {
	local all tests
	all=$(go list ./...)
	tests=$(go list -test -f '{{.ImportPath}}|{{join .Deps ","}}' ./... | awk -F'|' '$1 ~ /\.test$/')
	while read -r pkg; do
		local deps
		deps=$(awk -F'|' -v want="$pkg.test" '$1 == want { print $2 }' <<<"$tests")
		if grep -Eq "(^|,)$module/internal/store/storetest( |,|$)" <<<"$deps"; then
			echo "$pkg db"
		else
			echo "$pkg none"
		fi
	done <<<"$all"
}

group_of() {
	local rel=${1#"$module"/}
	for s in "${system[@]}"; do
		if [ "$rel" = "$s" ]; then
			echo system
			return
		fi
	done
	echo unit
}

case ${1:-} in
unit | system)
	case ${2:-} in db | none) ;; *) echo "usage: $0 unit|system db|none" >&2; exit 2 ;; esac
	classify | while read -r pkg db; do
		if [ "$(group_of "$pkg")" = "$1" ] && [ "$db" = "$2" ]; then
			echo "$pkg"
		fi
	done
	;;
check)
	go run ./scripts/quarantine check
	listed=$(go list ./...)
	status=0
	for s in "${system[@]}"; do
		if ! grep -qx "$module/$s" <<<"$listed"; then
			echo "test-packages: $s is listed as a system package, and the module has no such package" >&2
			status=1
		fi
	done
	printf '%-55s %-7s %s\n' PACKAGE GROUP DATABASE
	count=0
	while read -r pkg db; do
		printf '%-55s %-7s %s\n' "${pkg#"$module"/}" "$(group_of "$pkg")" "$db"
		count=$((count + 1))
	done < <(classify)
	if [ "$count" -ne "$(wc -l <<<"$listed")" ]; then
		echo "test-packages: $count packages classified of $(wc -l <<<"$listed")" >&2
		status=1
	fi
	echo "$count packages, each in exactly one job: unit or system, run once (none) or on SQLite and Postgres (db)"
	exit $status
	;;
*)
	echo "usage: $0 unit|system db|none, or $0 check" >&2
	exit 2
	;;
esac
