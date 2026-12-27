#!/usr/bin/env bash
# The CI check of `atc-tower setup local` against a real systemd user manager (docs/specs/deployment.md, "Setup and
# teardown", Tests). It builds the binaries and the fake agent CLI, runs setup on a loopback port, signs in with the
# printed token, checks that the machine reports, that only loopback listens and that a second console on the same
# SQLite file is refused, reruns setup, restarts both services and checks that a tmux session atcd started survives,
# and tears everything down with --purge.
#
# It installs real user units for the user that runs it, so it runs only on a throwaway machine: a CI runner or a
# container. It needs a running systemd user manager (lingering on) with XDG_RUNTIME_DIR set, Go, tmux, curl, jq,
# ss, and passwordless sudo for ss (the daemons are non-dumpable). The owner token never reaches the log: setup's
# output is shown with it masked.
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
port=${ATC_CI_PORT:-18741}
otlp=${ATC_CI_OTLP_PORT:-18319}
machine=ci-local
host="codeatc.localhost:$port"
base="http://$host"
work=$(mktemp -d)
bin="$work/bin"
tools="$work/tools"
jar="$work/cookies"

step() { printf '\n== %s\n' "$*"; }
fail() {
	echo "ci-setup-local: FAIL: $*" >&2
	exit 1
}
mask() { sed -E 's/[0-9a-f]{64}/<owner token>/g'; }

# On a failure, the services' logs say why.
on_exit() {
	status=$?
	if [ "$status" -ne 0 ]; then
		echo "--- journal of atc-tower and atcd" >&2
		journalctl --user -u atc-tower.service -u atcd.service --no-pager -n 200 2>&1 | mask >&2 || true
	fi
	rm -rf "$work"
}
trap on_exit EXIT

# api METHOD PATH [BODY]: a request to the console as the browser on this machine makes it, with the session cookie.
api() {
	local method=$1 path=$2
	shift 2
	curl -sS --fail-with-body --max-time 10 --resolve "$host:127.0.0.1" -b "$jar" -c "$jar" \
		-X "$method" -H "Origin: $base" -H 'Content-Type: application/json' "$@" "$base$path"
}

main_pid() { systemctl --user show -p MainPID --value "$1"; }

step "the user manager"
[ -n "${XDG_RUNTIME_DIR:-}" ] || fail "XDG_RUNTIME_DIR is not set"
for _ in $(seq 1 60); do
	state=$(systemctl --user is-system-running 2>/dev/null || true)
	case "$state" in running | degraded) break ;; esac
	sleep 1
done
echo "systemd user manager: ${state:-unreachable}"
case "${state:-}" in running | degraded) ;; *) fail "no systemd user manager answers" ;; esac
if [ -e "$HOME/.config/atc-tower/env" ] || [ -e "$HOME/.local/state/atcd/identity.json" ]; then
	fail "this machine has a console or an atcd already: run this check on a throwaway machine"
fi

step "build"
mkdir -p "$bin" "$tools"
cd "$repo"
for cmd in atc-tower atcd atc; do
	CGO_ENABLED=0 go build -o "$bin/$cmd" "./cmd/$cmd"
done
# The fake agent CLI stands in for Claude Code and Codex. It runs under its own file name, with the provider's as
# its argv[0], so that session discovery never takes it for a real session (internal/fakeagent).
CGO_ENABLED=0 go build -o "$bin/atc-fake-agent" ./internal/daemon/terminal/testdata/fakecli
for name in claude codex; do
	printf '#!/bin/bash\nexport FAKEAGENT_DIR="%s"\nexec -a %s "%s" "$@"\n' "$tools" "$name" "$bin/atc-fake-agent" >"$tools/$name"
	chmod 755 "$tools/$name"
done
export PATH="$tools:$PATH"
export ATCD_OTLP_ADDR="127.0.0.1:$otlp"
unset ATCD_JOIN ATCD_STATE_DIR TMUX_TMPDIR

step "setup local"
out=$("$bin/atc-tower" setup local --listen "127.0.0.1:$port" --machine "$machine")
printf '%s\n' "$out" | mask
token=$(printf '%s\n' "$out" | sed -nE 's/^ +([0-9a-f]{64})$/\1/p')
[ "${#token}" -eq 64 ] || fail "setup printed no owner token"
grep -q "$token" "$HOME/.config/atc-tower/env" && fail "the env file holds the owner token"
systemctl --user is-active --quiet atc-tower.service || fail "the console does not run"
systemctl --user is-active --quiet atcd.service || fail "atcd does not run"

step "sign in"
printf '{"token":"%s"}' "$token" | api POST /v1/session --data-binary @- -o /dev/null
grep -q lab_session "$jar" || fail "sign-in set no session cookie"

step "the machine reports"
machine_id=
for _ in $(seq 1 120); do
	machine_id=$(api GET /v1/machines |
		jq -r --arg name "$machine" '.machines[] | select(.name == $name and .reported_at != null) | .id') || true
	[ -n "$machine_id" ] && break
	sleep 0.5
done
[ -n "$machine_id" ] || fail "the machine $machine did not report"
echo "machine $machine ($machine_id) reports"

step "only loopback listens"
console_pid=$(main_pid atc-tower.service)
labd_pid=$(main_pid atcd.service)
# The daemons are non-dumpable (S3): their /proc entries, which ss -p reads to name a socket's process, are root's.
listening=$(sudo -n ss -Hltnp | grep -E "pid=($console_pid|$labd_pid)," || true)
printf '%s\n' "$listening"
[ -n "$listening" ] || fail "ss shows no socket of the console or atcd"
# grep -q reads a here-string, not a pipe: under pipefail, a grep that quits at its first match can fail the printf
# that feeds it, and the check with it.
grep -q ":$port " <<<"$listening" || fail "the console does not listen on $port"
grep -q ":$otlp " <<<"$listening" || fail "atcd's receiver does not listen on $otlp"
if printf '%s\n' "$listening" | awk '{ print $4 }' | grep -vE '^(127\.[0-9.]+|\[::1\]):[0-9]+$'; then
	fail "the console or atcd listens off loopback"
fi

step "a second console on the same file is refused"
set +e
(
	set -a
	# shellcheck source=/dev/null
	. "$HOME/.config/atc-tower/env"
	set +a
	ATC_TOWER_LISTEN="127.0.0.1:$((port + 1))" exec timeout 30 "$bin/atc-tower" serve
) >"$work/second.log" 2>&1
status=$?
set -e
cat "$work/second.log"
[ "$status" -eq 1 ] || fail "a second console exited $status, not 1"
grep -q 'atc-tower.db.lock' "$work/second.log" || fail "a second console did not name the lock"

step "a second setup writes nothing and restarts nothing"
files=("$HOME/.config/atc-tower/env" "$HOME/.config/atcd/service.env"
	"$HOME/.config/systemd/user/atc-tower.service" "$HOME/.config/systemd/user/atcd.service")
stamps=$(stat -c '%n %Y.%y' "${files[@]}")
out=$("$bin/atc-tower" setup local --listen "127.0.0.1:$port" --machine "$machine")
printf '%s\n' "$out" | mask
grep -qE '[0-9a-f]{64}' <<<"$out" && fail "a second setup printed a token"
grep -q 'the console runs' <<<"$out" || fail "a second setup does not say the console runs"
grep -q 'atcd runs' <<<"$out" || fail "a second setup does not say atcd runs"
[ "$(stat -c '%n %Y.%y' "${files[@]}")" = "$stamps" ] || fail "a second setup wrote a file"
[ "$(main_pid atc-tower.service)" = "$console_pid" ] || fail "a second setup restarted the console"
[ "$(main_pid atcd.service)" = "$labd_pid" ] || fail "a second setup restarted atcd"

step "a restart of both services kills no session"
api POST "/v1/machines/$machine_id/terminals" -o /dev/null
session='' pane=''
for _ in $(seq 1 120); do
	read -r session pane < <(tmux -L codeatc list-panes -a -F '#{session_name} #{pane_pid}' 2>/dev/null | grep '^term-' | head -n 1) || true
	[ -n "${pane:-}" ] && break
	sleep 0.5
done
[ -n "${pane:-}" ] || fail "atcd opened no terminal session"
server=$(tmux -L codeatc display-message -p '#{pid}')
echo "session $session, pane process $pane, tmux server $server"
# The check means something only when the tmux server is in atcd's control group, where a stop would reach it.
grep -q 'atcd.service' "/proc/$server/cgroup" || fail "the tmux server is not in atcd's control group: $(cat "/proc/$server/cgroup")"
systemctl --user restart atc-tower.service atcd.service
for _ in $(seq 1 60); do
	systemctl --user is-active --quiet atc-tower.service && systemctl --user is-active --quiet atcd.service && break
	sleep 0.5
done
[ "$(main_pid atcd.service)" != "$labd_pid" ] || fail "atcd was not restarted"
sleep 2
kill -0 "$pane" 2>/dev/null || fail "the restart killed the session's process"
tmux -L codeatc has-session -t "=$session" || fail "the restart ended the tmux session"
echo "the session and its process survived"

step "teardown --purge"
"$bin/atc-tower" teardown --purge
for unit in atc-tower.service atcd.service; do
	systemctl --user is-active --quiet "$unit" && fail "$unit still runs"
	[ -e "$HOME/.config/systemd/user/$unit" ] && fail "$unit is still installed"
	if [ -n "$(systemctl --user list-unit-files "$unit" --no-legend 2>/dev/null)" ]; then
		fail "systemd still knows $unit"
	fi
done
left=$(find "$HOME/.config/atc-tower" "$HOME/.config/atcd" "$HOME/.local/share/atc-tower" \
	"$HOME/.local/state/atcd" "$HOME/.config/systemd/user" -mindepth 0 \( -type f -o -type l -o -type s \) 2>/dev/null || true)
[ -z "$left" ] || fail "teardown --purge left: $left"
for dir in "$HOME/.config/atc-tower" "$HOME/.config/atcd" "$HOME/.local/share/atc-tower" "$HOME/.local/state/atcd"; do
	[ -e "$dir" ] && fail "$dir is still there"
done
# Teardown stops no agent session, by design; this check ends the one it started.
tmux -L codeatc kill-server 2>/dev/null || true

step "passed"
