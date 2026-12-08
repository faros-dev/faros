#!/usr/bin/env bash
# Installs a cluster agent into the dev kind cluster, registered against the
# dev instance the same way a user would: create the runner through the API,
# then install the chart with its token. Used by the Tiltfile (resource
# "cluster-agent", started by hand).
#
# Review pods have no model login of their own. Before sending a review to
# this agent, add a model credential in the UI, or create a Secret with
# ANTHROPIC_API_KEY in the agent's namespace and pass its name as
# FAROS_DEV_AGENT_ENV_SECRET.
set -euo pipefail

SERVER="${FAROS_SERVER:-http://localhost:8080}"
DEV_USER="${FAROS_DEV_USER:-dev}"
RUNNER_NAME="${FAROS_DEV_AGENT:-tilt-agent}"
NAMESPACE="${FAROS_DEV_AGENT_NAMESPACE:-faros-agent}"
ENV_SECRET="${FAROS_DEV_AGENT_ENV_SECRET:-}"
CLUSTER="${KIND_CLUSTER:-faros}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
JAR="$ROOT/.tilt-dev/agent-cookies"
export KUBECONFIG="${KUBECONFIG:-$ROOT/.tilt-dev/kubeconfig}"

cd "$ROOT"
mkdir -p .tilt-dev

echo "== building images"
make image IMAGE=faros:dev-agent >/dev/null
make image-runner RUNNER_IMAGE=faros-runner:dev-agent >/dev/null
kind load docker-image faros:dev-agent faros-runner:dev-agent --name "$CLUSTER"

api() { # method path [json]
  curl -sf -b "$JAR" -H 'X-Faros-CSRF: 1' -X "$1" ${3:+-d "$3"} "$SERVER/api/v1$2"
}

set_args=()
# A registered agent keeps its credential in a Secret; only a first install
# needs a token.
if ! kubectl -n "$NAMESPACE" get secret faros-agent-credential >/dev/null 2>&1; then
  echo "== creating runner $RUNNER_NAME"
  curl -sf -c "$JAR" -o /dev/null "$SERVER/auth/dev/login?login=$DEV_USER"
  existing="$(api GET "/orgs/$DEV_USER/runners" | jq -r --arg n "$RUNNER_NAME" '.runners[] | select(.name==$n) | .id')"
  if [ -n "$existing" ]; then
    api DELETE "/orgs/$DEV_USER/runners/$existing" >/dev/null
  fi
  token="$(api POST "/orgs/$DEV_USER/runners" "{\"name\":\"$RUNNER_NAME\",\"labels\":[\"cluster\"],\"maxParallel\":2}" | jq -r .registrationToken)"
  set_args+=(--set "registrationToken=$token")
fi
if [ -n "$ENV_SECRET" ]; then
  set_args+=(--set "runner.envFromSecret=$ENV_SECRET")
fi

echo "== installing the agent chart"
# The agent reaches the server through its in-cluster Service.
helm upgrade --install faros-agent deploy/agent-chart \
  --namespace "$NAMESPACE" --create-namespace \
  --set server=http://faros.default.svc:8080 \
  --set image.repository=faros --set image.tag=dev-agent \
  --set runner.image.repository=faros-runner --set runner.image.tag=dev-agent \
  ${set_args[@]+"${set_args[@]}"} >/dev/null
kubectl -n "$NAMESPACE" rollout restart deploy/faros-agent >/dev/null
kubectl -n "$NAMESPACE" rollout status deploy/faros-agent --timeout=180s
echo "== agent is up. It takes reviews whose rule asks for the runner label \"cluster\"."
