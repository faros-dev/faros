#!/usr/bin/env bash
# Runs a command with REAGENT_TEST_DATABASE_URL pointing at a throwaway
# Postgres, then removes it:
#
#   hack/with-postgres.sh go test ./pkg/store/...
#
# If REAGENT_TEST_DATABASE_URL is already set, the command runs against that.
# Otherwise a server is started from the local Postgres binaries when they
# are installed (as in the CI image), or in Docker.
set -euo pipefail

if [[ -n "${REAGENT_TEST_DATABASE_URL:-}" ]]; then
  exec "$@"
fi

# Debian keeps the server binaries off PATH.
for dir in /usr/lib/postgresql/*/bin; do
  [[ -x "$dir/postgres" ]] && PATH="$dir:$PATH"
done

if command -v postgres >/dev/null && command -v initdb >/dev/null && command -v pg_ctl >/dev/null; then
  # A short directory: the Unix socket path has a length limit.
  work="$(mktemp -d /tmp/reagent-pg.XXXXXX)"
  cleanup() {
    pg_ctl -D "$work/data" -m immediate stop >/dev/null 2>&1 || true
    rm -rf "${work:?}"
  }
  trap cleanup EXIT
  initdb -D "$work/data" -U reagent -A trust --no-sync >/dev/null
  # No TCP listener: only this user can reach the socket.
  pg_ctl -D "$work/data" -l "$work/log" -w -o "-c listen_addresses='' -c unix_socket_directories='$work' -c fsync=off" start >/dev/null
  export REAGENT_TEST_DATABASE_URL="postgres://reagent@/postgres?host=$work"
  "$@"
  exit $?
fi

if command -v docker >/dev/null; then
  name="reagent-test-pg-$$"
  cleanup() { docker rm -f "$name" >/dev/null 2>&1 || true; }
  trap cleanup EXIT
  docker run -d --name "$name" -e POSTGRES_USER=reagent -e POSTGRES_PASSWORD=reagent \
    -p 127.0.0.1::5432 postgres:17-alpine -c fsync=off >/dev/null
  port="$(docker port "$name" 5432/tcp | head -1 | sed 's/.*://')"
  export REAGENT_TEST_DATABASE_URL="postgres://reagent:reagent@127.0.0.1:${port}/postgres?sslmode=disable"
  for _ in $(seq 1 60); do
    docker exec "$name" pg_isready -U reagent -h 127.0.0.1 >/dev/null 2>&1 && break
    sleep 0.5
  done
  "$@"
  exit $?
fi

echo "with-postgres.sh: need Postgres server binaries or Docker, or set REAGENT_TEST_DATABASE_URL" >&2
exit 1
