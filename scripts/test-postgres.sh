#!/bin/sh
# Own containers by label and ID, never by a process or container name pattern.
set -eu
label=org.codeatc.test-postgres
case ${1:-} in
start)
  docker run -d --rm --label "$label=1" \
    --tmpfs /var/lib/postgresql/data -p 127.0.0.1::5432 \
    -e POSTGRES_PASSWORD=test --entrypoint sh postgres:16-alpine -c '
      docker-entrypoint.sh postgres -c fsync=off &
      server=$!
      (sleep 86400; kill -TERM "$server") &
      timer=$!
      trap '\''kill -TERM "$server" "$timer" 2>/dev/null || true'\'' TERM INT EXIT
      wait "$server"
    '
  ;;
cleanup)
  docker ps -q --filter "label=$label=1" | while IFS= read -r id; do
    [ -n "$id" ] || continue
    created=$(docker inspect --format '{{.Created}}' "$id")
    # jq parses Docker's RFC3339 creation time without platform-specific date flags.
    if jq -en --arg created "$created" \
      '($created | sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601) < (now - 86400)' >/dev/null; then
      printf '%s\n' "$id"
      if [ "${2:-}" = --stop ]; then docker stop "$id"; fi
    fi
  done
  ;;
*) echo 'usage: test-postgres.sh start | cleanup [--stop]' >&2; exit 2 ;;
esac
