#!/usr/bin/env bash
# Registers and runs a runner against the local dev instance, the same way a
# user would: create it through the API, then start it with the token.
# Used by the Tiltfile. Requires the server to run with the development login.
set -euo pipefail

SERVER="${REAGENT_SERVER:-http://localhost:8080}"
DEV_USER="${REAGENT_DEV_USER:-dev}"
RUNNER_NAME="${REAGENT_DEV_RUNNER:-tilt-runner}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
STATE_DIR="$ROOT/.tilt-dev/runner"
JAR="$ROOT/.tilt-dev/cookies"

mkdir -p "$ROOT/.tilt-dev"
cd "$ROOT"
# The tree may be mid-edit when Tilt starts this; keep trying instead of
# leaving the resource failed.
until go build -o bin/reagent ./cmd/reagent; do
  echo "build failed; retrying in 5s"
  sleep 5
done

echo "waiting for $SERVER"
until curl -sf "$SERVER/readyz" >/dev/null; do sleep 1; done

api() { # method path [json]
  curl -sf -b "$JAR" -H 'X-Reagent-CSRF: 1' -X "$1" ${3:+-d "$3"} "$SERVER/api/v1$2"
}

register() {
  curl -sf -c "$JAR" -o /dev/null "$SERVER/auth/dev/login?login=$DEV_USER"
  # A runner of this name may be left over from an earlier state directory.
  existing="$(api GET "/orgs/$DEV_USER/runners" | jq -r --arg n "$RUNNER_NAME" '.runners[] | select(.name==$n) | .id')"
  if [ -n "$existing" ]; then
    api DELETE "/orgs/$DEV_USER/runners/$existing" >/dev/null
  fi
  api POST "/orgs/$DEV_USER/runners" "{\"name\":\"$RUNNER_NAME\",\"labels\":[\"dev\"]}" | jq -r .registrationToken
}

while true; do
  token=""
  if [ ! -f "$STATE_DIR/runner.json" ]; then
    # The server restarts on every code change; a failed attempt is retried.
    until token="$(register)" && [ -n "$token" ] && [ "$token" != null ]; do
      echo "could not create the dev runner; retrying in 2s"
      sleep 2
    done
  fi
  # Exits non-zero when the server rejects the stored credential, which
  # happens after the dev database is recreated. Register again in that case.
  if bin/reagent runner start --server "$SERVER" --state-dir "$STATE_DIR" ${token:+--token "$token"}; then
    exit 0
  fi
  echo "runner exited; registering again"
  rm -rf "${STATE_DIR:?}"
  sleep 2
done
