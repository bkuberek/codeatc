#!/usr/bin/env bash
# The stress gate (CONTRIBUTING.md, "Stress gate"): runs the Go tests a branch added or changed many times in a row,
# with the race detector, on a few CPUs that busy loops keep loaded, so a test that depends on timing fails here and
# not on a loaded CI runner.
#
#   scripts/stress.sh                          the tests changed since the merge base with origin/main
#   scripts/stress.sh -b origin/release/v1.2   the same against another base
#   scripts/stress.sh -run '^TestX$' ./pkg     the tests named, in one package (several pairs may follow)
#
# Options and their environment variables:
#   -n COUNT    STRESS_COUNT    runs of each test, in a row (default 20)
#   -c CPUS     STRESS_CPUS     the CPUs, as taskset reads them (default: the first two this shell may use)
#   -b BASE     STRESS_BASE     the ref the branch is compared with (default origin/main)
#   -t TIMEOUT  STRESS_TIMEOUT  the limit of one package's runs together (default 2h)
#   -direct     STRESS_DIRECT=1 only the tests whose own lines changed, not those that reach a changed helper
#   -ci         STRESS_CI=1     CI selection, 10 browser runs and a 22-minute execution budget
#   STRESS_PLAN_FILE             preselected plan, optional fourth field: runs (cannot combine with -run)
#   STRESS_RESULTS               output JSONL result file
#   STRESS_BACKEND               sqlite or postgres result identity
#   STRESS_DEADLINE              execution deadline in Unix seconds
#   -list                      print the selected plan without building or running tests
#   -tags TAGS                  build tags of the packages named with the -run pairs after it
#
# The tests get the environment as it is: set ATC_TEST_DATABASE_URL for Postgres, and ATC_BROWSER_TESTS=1 with
# ATC_BROWSER_PATH for browser tests. Without taskset (macOS) the tests and the loaders share every CPU.
set -euo pipefail

count=${STRESS_COUNT:-20}
cpus=${STRESS_CPUS:-}
base=${STRESS_BASE:-origin/main}
timeout=${STRESS_TIMEOUT:-2h}
tags=-
direct=${STRESS_DIRECT:-}
ci=${STRESS_CI:-}
list=
explicit=()

usage() {
	sed -n '2,/^set -euo/p' "$0" | sed '$d; s/^# \{0,1\}//' >&2
	exit 2
}

while [ $# -gt 0 ]; do
	case $1 in
	-n) count=$2; shift 2 ;;
	-c) cpus=$2; shift 2 ;;
	-b) base=$2; shift 2 ;;
	-t) timeout=$2; shift 2 ;;
	-tags) tags=$2; shift 2 ;;
	-direct) direct=1; shift ;;
	-ci) ci=1; shift ;;
	-list) list=1; shift ;;
	-run)
		[ $# -ge 3 ] || usage
		explicit+=("$3"$'\t'"$tags"$'\t'"$2")
		shift 3
		;;
	-h | --help) usage ;;
	*) usage ;;
	esac
done

case $count in '' | *[!0-9]* | 0) echo "stress: the count must be a positive number" >&2; exit 2 ;; esac

cd "$(git rev-parse --show-toplevel)"

if [ -n "${STRESS_PLAN_FILE:-}" ]; then
	[ ${#explicit[@]} -eq 0 ] || { echo "stress: STRESS_PLAN_FILE cannot combine with -run" >&2; exit 2; }
	plan=$(cat "$STRESS_PLAN_FILE")
elif [ ${#explicit[@]} -gt 0 ]; then
	plan=$(printf '%s\n' "${explicit[@]}")
else
	plan=$(go run ./scripts/changedtests -base "$base" ${direct:+-direct} ${ci:+-ci})
fi
if [ -n "$list" ]; then
	printf '%s\n' "$plan"
	exit 0
fi
if [ -z "$plan" ]; then
	echo "stress: no Go test was added or changed since $(git merge-base "$base" HEAD | cut -c1-12) ($base)"
	exit 0
fi

echo "stress: complete selection (package, tags, -run):"
printf '%s\n' "$plan"
deadline=0
if [ -n "$ci" ]; then
	deadline=${STRESS_DEADLINE:-$(($(date +%s) + ${STRESS_BUDGET_SECONDS:-1320}))}
fi
budget_exceeded() {
	echo "stress: FAILED: selection exceeds the execution budget; complete selection:" >&2
	printf '%s\n' "$plan" >&2
	exit 1
}
# GNU timeout also bounds compilation; the job has a separate hard 25-minute cap.
bounded() {
	if [ "$deadline" -eq 0 ]; then "$@"; return; fi
	local remaining
	remaining=$((deadline - $(date +%s)))
	[ "$remaining" -gt 0 ] || budget_exceeded
	timeout --signal=TERM --kill-after=5 "$remaining" "$@"
}

pin=()
if command -v taskset >/dev/null 2>&1; then
	if [ -z "$cpus" ]; then
		# The first two CPUs of this shell's affinity list, or the one it has.
		cpus=$(taskset -pc $$ | sed 's/.*: //' | tr ',' '\n' | while IFS=- read -r from to; do
			seq "$from" "${to:-$from}"
		done | head -n 2 | paste -sd, -)
	fi
	pin=(taskset -c "$cpus")
	loaders=$(echo "$cpus" | tr ',' '\n' | awk -F- '{ n += (NF == 2 ? $2 - $1 + 1 : 1) } END { print n }')
else
	echo "stress: taskset is not installed: the tests run on every CPU, with two loaders" >&2
	loaders=2
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/atc-stress.XXXXXX")
loader_pids=()
stop_loaders() {
	if [ ${#loader_pids[@]} -gt 0 ]; then
		kill "${loader_pids[@]}" 2>/dev/null || true
		wait "${loader_pids[@]}" 2>/dev/null || true
	fi
	loader_pids=()
}
# shellcheck disable=SC2329 # cleanup runs from the EXIT trap.
cleanup() {
	stop_loaders
	if [ -n "${keep:-}" ]; then
		echo "stress: the logs of the failed runs are in $work"
	else
		rm -rf "$work"
	fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo "stress: $count runs of each test, with -race, on CPUs ${cpus:-all} beside $loaders busy loops"
failed=0
n=0
if [ -n "${STRESS_RESULTS:-}" ]; then
	bounded go build -o "$work/stresscheck" ./scripts/stresscheck
fi
while IFS=$'\t' read -r dir pkgtags pattern assigned_runs; do
	[ -n "$dir" ] || continue
	n=$((n + 1))
	tagflag=()
	if [ "$pkgtags" != "-" ]; then
		tagflag=(-tags "$pkgtags")
	fi
	binary="$work/$n.test"
	echo "stress: $dir $pattern${tagflag[*]+ (${tagflag[*]})}"
	# The binary is built before the loaders start: only the runs are under load.
	bounded go test -race ${tagflag[@]+"${tagflag[@]}"} -c -o "$binary" "$dir" || {
		[ "$deadline" -eq 0 ] || [ "$(date +%s)" -lt "$deadline" ] || budget_exceeded
		exit 1
	}
	for _ in $(seq "$loaders"); do
		${pin[@]+"${pin[@]}"} sh -c 'while :; do :; done' &
		loader_pids+=($!)
	done
	runs=$count
	if [ -n "$ci" ] && [[ ",$pkgtags," == *,browser,* ]]; then runs=10; fi
	if [ -n "$assigned_runs" ]; then
		case $assigned_runs in '' | *[!0-9]* | 0) echo "stress: invalid assigned run count" >&2; exit 2 ;; esac
		[ "$assigned_runs" -le "$runs" ] || { echo "stress: assigned runs exceed repetition count" >&2; exit 2; }
		runs=$assigned_runs
	fi
	echo "stress: running $runs times"
	log="$work/$n.log"
	started=$(date +%s)
	if (cd "$dir" && bounded ${pin[@]+"${pin[@]}"} "$binary" -test.run "$pattern" -test.count "$runs" -test.timeout "$timeout" -test.v) >"$log" 2>&1; then
		passed=$(grep -c -- '^--- PASS' "$log" || true)
		skipped=$(grep -c -- '^--- SKIP' "$log" || true)
		if [ "$skipped" -gt 0 ]; then
			echo "stress: warning: $skipped test runs were skipped:"
			grep -E -- '^--- SKIP' "$log" | sed 's/ (.*//' | sort | uniq -c || true
			# Go prints a test's skip reason before its --- SKIP line.
			grep -E -B 1 -m 1 -- '^--- SKIP' "$log" | head -n 1 || true
		fi
		# Every run skipped for a declared OS reason (internal/testos): nothing to stress on this machine.
		osonly=$(grep -c -- '^ *[^ ]*: os-only: needs ' "$log" || true)
		if [ "$passed" -eq 0 ] && [ "$skipped" -gt 0 ] && [ "$osonly" -eq "$skipped" ]; then
			echo "stress: not stressed: $(grep -o -m 1 -- 'os-only: needs [a-z0-9,]*' "$log" | sed 's/^os-only: //') for $pattern"
		elif [ "$passed" -eq 0 ] && [ -z "${STRESS_RESULTS:-}" ]; then
			# A gate that ran nothing proves nothing: a pattern that matches no test, or tests that all skip.
			failed=1
			keep=1
			echo "stress: FAILED: no test ran and passed for $pattern"
		else
			echo "stress: passed, $passed test runs in $(($(date +%s) - started)) s"
		fi
	else
		failed=1
		keep=1
		echo "stress: FAILED after $(($(date +%s) - started)) s; the failed runs:"
		grep -E -- '^\s*--- FAIL' "$log" | sed 's/ (.*//' | sort | uniq -c || true
		# Go prints a test's output before its --- FAIL line; a panic or a race report ends the binary.
		grep -E -B 15 -m 3 -- '^\s*--- FAIL|^panic:|WARNING: DATA RACE' "$log" || tail -n 40 "$log"
	fi
	if [ -n "${STRESS_RESULTS:-}" ]; then
		"$work/stresscheck" record "$log" "$dir" "$pkgtags" "$pattern" "$runs" "$STRESS_RESULTS" "$STRESS_BACKEND"
	fi
	stop_loaders
	[ "$deadline" -eq 0 ] || [ "$(date +%s)" -lt "$deadline" ] || budget_exceeded
done <<<"$plan"

exit $failed
